package delivery

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"readyrec/internal/studio/core"
)

// Each authenticated release generation has a separate ordered partition. A
// single partition preserves per-subject order without exposing subject values
// in the input log. JSON envelopes are reduced to policy-approved references.
type consumer struct {
	ID         string           `json:"consumer_id"`
	Release    string           `json:"release_id"`
	Generation int              `json:"generation"`
	Client     string           `json:"client"`
	Proof      string           `json:"proof"`
	Digest     string           `json:"digest"`
	Settings   consumerSettings `json:"settings"`
	Revision   int              `json:"revision"`
	Paused     bool             `json:"paused"`
	Fault      string           `json:"fault,omitempty"`
	Offset     int64            `json:"last_seq"`
	Checkpoint int64            `json:"committed_seq"`
	Delivered  int64            `json:"delivered"`
	Late       int64            `json:"late"`
	Isolated   int64            `json:"isolated"`
	Watermark  *time.Time       `json:"watermark,omitempty"`
	Updated    time.Time        `json:"updated_at"`
}
type consumerSettings struct {
	Limit    int64 `json:"max_backlog"`
	Lateness int   `json:"lateness_seconds"`
}
type queuedInput struct {
	Seq       int64     `json:"seq"`
	Request   string    `json:"request_id"`
	Signature string    `json:"input_digest"`
	Subject   string    `json:"subject_hash,omitempty"`
	EventTime time.Time `json:"event_time"`
	Accepted  time.Time `json:"accepted_at"`
	TopK      int       `json:"top_k"`
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"`
}
type inputReceipt struct {
	Seq       int64       `json:"seq"`
	Request   string      `json:"request_id,omitempty"`
	State     string      `json:"state"`
	Reason    string      `json:"reason,omitempty"`
	Duplicate bool        `json:"duplicate,omitempty"`
	EventTime time.Time   `json:"event_time"`
	Accepted  time.Time   `json:"accepted_at"`
	Result    *prediction `json:"result,omitempty"`
}

func (c consumer) public() any {
	return map[string]any{"consumer_id": c.ID, "release_id": c.Release, "generation": c.Generation, "settings": c.Settings, "revision": c.Revision, "paused": c.Paused, "fault": c.Fault, "last_seq": c.Offset, "committed_seq": c.Checkpoint, "backlog": c.Offset - c.Checkpoint, "delivered": c.Delivered, "late": c.Late, "isolated": c.Isolated, "watermark": c.Watermark, "updated_at": c.Updated}
}
func (in queuedInput) receipt() inputReceipt {
	rc := inputReceipt{Seq: in.Seq, State: in.State, Reason: in.Reason, EventTime: in.EventTime, Accepted: in.Accepted}
	if in.State == "committed" {
		rc.Request = in.Request
	}
	return rc
}
func consumerID(x release, caller string) string {
	return "ec_" + digest([]any{x.ID, x.Generation, caller})
}
func queueKind(x release, caller string) string { return "input_" + consumerID(x, caller) }
func (s *state) activeConsumer(c consumer) (release, error) {
	x, err := s.find(c.Release)
	if err != nil {
		return release{}, err
	}
	if x.Generation != c.Generation || !x.Online || x.State != "active" || x.Digest != c.Digest || c.ID != consumerID(x, c.Client) {
		return release{}, unavailable()
	}
	var key keyRecord
	if s.store.Get(s.ctx, s.project, "endpoint_key", x.ID, &key) != nil || c.Proof != hash([]byte(key.Hash)) {
		return release{}, unavailable()
	}
	return x, s.check(x)
}
func (s *state) queue(r *http.Request) (consumer, release, error) {
	x, err := s.find(r.PathValue("id"))
	if err != nil {
		return consumer{}, release{}, err
	}
	var c consumer
	caller := client(r)
	id := consumerID(x, caller)
	if err = s.store.Get(s.ctx, s.project, "event_consumer", id, &c); errors.Is(err, sql.ErrNoRows) {
		keyHash := hash([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
		c = consumer{ID: id, Release: x.ID, Generation: x.Generation, Client: caller,
			Digest: x.Digest, Proof: hash([]byte(keyHash)), Settings: consumerSettings{Limit: 1000, Lateness: 300}}
	} else if err != nil {
		return c, x, err
	}
	if c.Client != caller || c.ID != id {
		return c, x, unavailable()
	}
	x, err = s.activeConsumer(c)
	return c, x, err
}

func (a *service) registerConsumer(m *http.ServeMux) {
	local := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ip, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil || !net.ParseIP(ip).IsLoopback() {
				core.Error(w, 403, "LOCAL_ONLY", "只允许本机事件输入")
				return
			}
			fn(w, r)
		}
	}
	const prefix = "/v3/endpoints/{endpoint}"
	for _, route := range []struct {
		method, path string
		handler      operation
	}{
		{"GET", "/consumer", configureConsumer}, {"PUT", "/consumer", configureConsumer},
		{"POST", "/inputs", submitInputs}, {"GET", "/inputs/replay", replayInputs}, {"POST", "/inputs/{seq}/retry", retryInput},
	} {
		m.HandleFunc(route.method+" "+prefix+route.path, local(a.handle(true, route.handler)))
	}
	m.HandleFunc("POST "+prefix+"/inputs/stream", local(a.inputStream))
	a.recoverConsumers()
}
func configureConsumer(s *state, w http.ResponseWriter, r *http.Request) error {
	c, _, err := s.queue(r)
	if err != nil {
		return err
	}
	if r.Method == "PUT" {
		var body struct {
			Action   string            `json:"action"`
			Expected *int              `json:"expected_revision"`
			Settings *consumerSettings `json:"settings"`
		}
		if !core.Read(w, r, &body) {
			return nil
		}
		if body.Expected == nil || *body.Expected != c.Revision {
			return conflict("消费配置有变，请重新核对")
		}
		switch body.Action {
		case "pause":
			c.Paused = true
		case "resume":
			c.Paused = false
			c.Fault = ""
		case "configure":
			if body.Settings == nil || body.Settings.Limit < 1 || body.Settings.Limit > 10000 || body.Settings.Limit < c.Offset-c.Checkpoint || body.Settings.Lateness < 0 || body.Settings.Lateness > 86400 {
				return bad("积压上限须在 1 至 10000 且不低于当前积压，允许迟到 0 至 86400 秒")
			}
			if c.Offset > c.Checkpoint {
				return conflict("请先排空积压，避免改变已受理事件的处理规则")
			}
			c.Settings = *body.Settings
		default:
			return bad("请选择配置、暂停或恢复消费")
		}
		c.Revision++
		c.Updated = time.Now().UTC()
		if err = s.store.Put(s.ctx, s.project, "event_consumer", c.ID, c); err != nil {
			return err
		}
		if !c.Paused && c.Checkpoint < c.Offset {
			s.kick(s.project, c.ID)
		}
	}
	core.JSON(w, 200, c.public())
	return nil
}

// No bearer, raw event ID, subject, or invalid payload is retained, including
// malformed lines. The hashed envelope still lets us reject key collisions.
func parseInput(raw []byte, x release, caller string, now time.Time) queuedInput {
	in := queuedInput{State: "accepted", Accepted: now}
	var q inputEvent
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	malformed := dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF
	in.Signature = hash(raw)
	in.Request = "invalid_" + digest([]string{x.ID, caller, in.Signature})
	if malformed || q.Schema != 1 || strings.TrimSpace(q.EventID) == "" || len(q.EventID) > 120 || strings.TrimSpace(q.Subject) == "" || len(q.Subject) > 512 || q.Scene != x.Scene || q.TopK < 1 || q.TopK > x.TopK || q.EventTime.IsZero() || q.EventTime.After(now.Add(time.Minute)) || q.EventTime.Before(now.Add(-24*time.Hour)) {
		in.Reason = "invalid_envelope"
		return in
	}
	in.TopK = q.TopK
	in.Signature = digest(q)
	in.Request = "req_" + digest([]string{x.ID, caller, "event:" + q.EventID})
	in.EventTime = q.EventTime.UTC()
	in.Subject = hash([]byte(q.Subject))
	return in
}
func submitInputs(s *state, w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Events []json.RawMessage `json:"events"`
	}
	if !core.Read(w, r, &body) {
		return nil
	}
	receipts, c, err := s.acceptInputs(r, body.Events)
	if err != nil {
		if c.Offset-c.Checkpoint >= c.Settings.Limit && c.Settings.Limit > 0 {
			w.Header().Set("Retry-After", "1")
		}
		return err
	}
	core.JSON(w, 202, map[string]any{"items": receipts, "consumer": c.public()})
	return nil
}
func (s *state) acceptInputs(r *http.Request, events []json.RawMessage) ([]inputReceipt, consumer, error) {
	c, x, err := s.queue(r)
	if err != nil {
		return nil, c, err
	}
	if len(events) == 0 || len(events) > 100 {
		return nil, c, bad("每批事件 1 至 100 条")
	}
	now := time.Now().UTC()
	kind := queueKind(x, c.Client)
	staged := map[string]queuedInput{}
	receipts := make([]inputReceipt, 0, len(events))
	for _, raw := range events {
		in := parseInput(raw, x, c.Client, now)
		prev, duplicate := staged[in.Request]
		if !duplicate {
			err = s.store.Get(s.ctx, s.project, kind, in.Request, &prev)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, c, err
			}
			duplicate = err == nil
		}
		if duplicate {
			if prev.Signature != in.Signature {
				return nil, c, conflict("事件编号与先前内容不一致，整批未写入")
			}
			rc := prev.receipt()
			rc.Duplicate = true
			receipts = append(receipts, rc)
			continue
		}
		if in.Reason == "" {
			var original decision
			err = s.store.Get(s.ctx, s.project, "decision", in.Request, &original)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, c, err
			}
			if err == nil {
				if original.Input != in.Signature || original.Generation != x.Generation {
					return nil, c, conflict("同步接口已使用此事件号，内容或代次不一致")
				}
				receipts = append(receipts, inputReceipt{Request: original.ID, State: "committed", Duplicate: true, EventTime: in.EventTime, Accepted: original.Issued})
				continue
			}
		}
		if c.Offset-c.Checkpoint >= c.Settings.Limit {
			return nil, c, &failure{429, "BACKLOG_LIMIT", "积压将超出上限，整批未写入，请待消费后重试"}
		}
		c.Offset++
		in.Seq = c.Offset
		staged[in.Request] = in
		receipts = append(receipts, in.receipt())
	}
	if len(staged) > 0 {
		c.Updated = now
		if err = s.persistQueue(c, staged, nil, true); err != nil {
			return nil, c, err
		}
	}
	if !c.Paused && c.Offset > c.Checkpoint {
		s.kick(s.project, c.ID)
	}
	return receipts, c, nil
}

// Enqueue writes and consumed outputs are separate transactions. Publishing a
// decision, advancing its checkpoint and updating the input status are atomic.
func (s *state) persistQueue(c consumer, inputs map[string]queuedInput, d *decision, insert bool) error {
	tx, err := s.store.DB.BeginTx(s.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if d != nil {
		if err = appendDecision(s.ctx, tx, s.project, *d); err != nil {
			return err
		}
	}
	for _, in := range inputs {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		if insert {
			_, err = tx.ExecContext(s.ctx, "INSERT INTO resources(project,kind,id,body,created_us,updated_us) VALUES(?,?,?,?,?,?)", s.project, "input_"+c.ID, in.Request, b, in.Seq, c.Updated.UnixMicro())
		} else {
			var result sql.Result
			result, err = tx.ExecContext(s.ctx, "UPDATE resources SET body=?,updated_us=? WHERE project=? AND kind=? AND id=? AND created_us=?", b, c.Updated.UnixMicro(), s.project, "input_"+c.ID, in.Request, in.Seq)
			if err == nil {
				if n, _ := result.RowsAffected(); n != 1 {
					return conflict("事件位置已变更")
				}
			}
		}
		if err != nil {
			return err
		}
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(s.ctx, `INSERT INTO resources(project,kind,id,body,created_us,updated_us) VALUES(?,'event_consumer',?,?,?,?)
 ON CONFLICT(project,kind,id) DO UPDATE SET body=excluded.body,updated_us=excluded.updated_us`, s.project, c.ID, b, c.Updated.UnixMicro(), c.Updated.UnixMicro())
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if d != nil {
		close(s.wake)
		s.wake = make(chan struct{})
	}
	return nil
}
func (s *state) at(c consumer, offset int64) (queuedInput, error) {
	var raw []byte
	var in queuedInput
	if err := s.store.DB.QueryRowContext(s.ctx, "SELECT body FROM resources WHERE project=? AND kind=? AND created_us=?", s.project, "input_"+c.ID, offset).Scan(&raw); err != nil {
		return in, err
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, err
	}
	if in.Seq != offset {
		return in, conflict("消费检查点不一致")
	}
	return in, nil
}
func (s *state) consume(c consumer, seq int64, retry bool) error {
	start := time.Now().UTC()
	x, err := s.activeConsumer(c)
	if err != nil {
		return err
	}
	in, err := s.at(c, seq)
	if err != nil {
		return err
	}
	if retry {
		if in.State != "late" || seq > c.Checkpoint {
			return conflict("该事件当前不在待补算队列")
		}
		if start.Sub(in.Accepted) > 24*time.Hour {
			return &failure{410, "EXPIRED", "补算期限已过"}
		}
		c.Late--
	} else {
		if seq != c.Checkpoint+1 || in.State != "accepted" {
			return conflict("消费位置与事件状态不一致")
		}
		c.Checkpoint = seq
	}
	var d *decision
	switch {
	case start.Sub(in.Accepted) > 24*time.Hour:
		in.State = "expired"
		in.Reason = "retention_expired"
		c.Isolated++
	case in.Reason == "invalid_envelope":
		in.State = "isolated"
		c.Isolated++
	case !retry && c.Watermark != nil && in.EventTime.Before(c.Watermark.Add(-time.Duration(c.Settings.Lateness)*time.Second)):
		in.State = "late"
		in.Reason = "behind_watermark"
		c.Late++
	default:
		data, err := s.loadData(x, false)
		if err != nil {
			return err
		}
		var items []entry
		var found bool
		for key, values := range data {
			if hash([]byte(key)) == in.Subject {
				items = values
				found = true
				break
			}
		}
		if !found {
			in.State = "isolated"
			in.Reason = "unknown_subject"
			c.Isolated++
		} else {
			if c.Watermark == nil || in.EventTime.After(*c.Watermark) {
				c.Watermark = &in.EventTime
			}
			in.State = "committed"
			in.Reason = ""
			d = &decision{ID: in.Request, Release: x.ID, Generation: x.Generation, SubjectHash: in.Subject, Input: in.Signature, TopK: in.TopK, Size: min(len(items), in.TopK), Issued: in.Accepted, LatencyUS: time.Since(start).Microseconds(), Client: c.Client}
			c.Delivered++
		}
	}
	if !x.Until.After(time.Now()) {
		return unavailable()
	}
	c.Updated = time.Now().UTC()
	return s.persistQueue(c, map[string]queuedInput{in.Request: in}, d, false)
}
func retryInput(s *state, w http.ResponseWriter, r *http.Request) error {
	c, _, err := s.queue(r)
	if err != nil {
		return err
	}
	var req struct {
		Revision *int `json:"expected_revision"`
	}
	if !core.Read(w, r, &req) {
		return nil
	}
	seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	if err != nil || seq < 1 {
		return bad("无效位置")
	}
	if c.Paused || req.Revision == nil || *req.Revision != c.Revision {
		return conflict("请检查消费状态及最新配置")
	}
	if err = s.consume(c, seq, true); err != nil {
		return err
	}
	core.JSON(w, 200, map[string]int64{"seq": seq})
	return nil
}
func replayInputs(s *state, w http.ResponseWriter, r *http.Request) error {
	c, _, err := s.queue(r)
	if err != nil {
		return err
	}
	var after int64
	if raw := r.URL.Query().Get("after_seq"); raw != "" {
		after, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || after < 0 || after > c.Checkpoint {
			return bad("游标超出已提交范围")
		}
	} else {
		after = max(0, c.Checkpoint-10)
	}
	out := []inputReceipt{}
	for after < c.Checkpoint && len(out) < 10 {
		in, err := s.at(c, after+1)
		if err != nil {
			return err
		}
		rc := in.receipt()
		if time.Since(in.Accepted) > 24*time.Hour {
			rc.State = "expired"
			rc.Request = ""
			rc.Reason = ""
		} else if in.State == "committed" {
			result, err := s.replay(r, in.Request)
			if err != nil {
				return err
			}
			rc.Result = &result
		}
		out = append(out, rc)
		after++
	}
	core.JSON(w, 200, map[string]any{"consumer": c.public(), "items": out, "next_seq": after})
	return nil
}

// Input streaming is line-delimited JSON over the loopback connection. The
// response acknowledges persistence of each line, not completion of inference.
func (a *service) inputStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := authenticate(r, a.store); !ok {
		core.Error(w, 401, "INVALID_CREDENTIAL", "服务密钥无效")
		return
	}
	if strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]) != "application/x-ndjson" {
		core.Error(w, 415, "NDJSON_REQUIRED", "每行提交一个 JSON 事件")
		return
	}
	select {
	case a.streams <- struct{}{}:
		defer func() { <-a.streams }()
	default:
		core.Error(w, 429, "STREAM_LIMIT", "连接已满")
		return
	}
	ctl := http.NewResponseController(w)
	if r.ProtoMajor == 1 && ctl.EnableFullDuplex() != nil {
		core.Error(w, 503, "DUPLEX_UNAVAILABLE", "请改用批量入口")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	scan := bufio.NewScanner(r.Body)
	scan.Buffer(make([]byte, 4096), 64<<10)
	enc := json.NewEncoder(w)
	for {
		_ = ctl.SetReadDeadline(time.Now().Add(time.Minute))
		if !scan.Scan() {
			break
		}
		if len(bytes.TrimSpace(scan.Bytes())) == 0 {
			continue
		}
		rc, err := a.acceptLine(r, scan.Bytes())
		_ = ctl.SetWriteDeadline(time.Now().Add(4 * time.Second))
		if err != nil {
			var e *failure
			code := "STORAGE_ERROR"
			if errors.As(err, &e) {
				code = e.code
			}
			_ = enc.Encode(map[string]string{"error": code})
			return
		}
		if enc.Encode(rc) != nil || ctl.Flush() != nil {
			return
		}
	}
	if scan.Err() != nil {
		_ = enc.Encode(map[string]string{"error": "INPUT_INTERRUPTED"})
	}
}
func (a *service) acceptLine(r *http.Request, b []byte) (inputReceipt, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	project, ok := authenticate(r, a.store)
	if !ok {
		return inputReceipt{}, &failure{401, "INVALID_CREDENTIAL", "密钥已轮换"}
	}
	s, err := a.load(r.Context(), project)
	if err != nil {
		return inputReceipt{}, err
	}
	rows, _, err := s.acceptInputs(r, []json.RawMessage{b})
	if err != nil {
		return inputReceipt{}, err
	}
	return rows[0], nil
}

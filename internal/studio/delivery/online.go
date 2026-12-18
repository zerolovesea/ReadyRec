package delivery

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"readyrec/internal/studio/core"
)

type keyRecord struct {
	Hash    string    `json:"hash"`
	Updated time.Time `json:"updated_at"`
}

var endpointPart = regexp.MustCompile("^[A-Za-z0-9_-]{1,90}$")

func authenticate(r *http.Request, store *core.Store) (string, bool) {
	p, id, ok := strings.Cut(r.PathValue("endpoint"), "~")
	token, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !endpointPart.MatchString(p) || !endpointPart.MatchString(id) || !isBearer || len(token) != 43 {
		return "", false
	}
	var record keyRecord
	if store.Get(r.Context(), p, "endpoint_key", id, &record) != nil || subtle.ConstantTimeCompare([]byte(record.Hash), []byte(hash([]byte(token)))) != 1 {
		return "", false
	}
	r.SetPathValue("id", id)
	return p, true
}
func credential(s *state, w http.ResponseWriter, r *http.Request) error {
	x, err := s.find(r.PathValue("id"))
	if err != nil {
		return err
	}
	if !x.Online || x.State != "active" {
		return unavailable()
	}
	if err = s.check(x); err != nil {
		return err
	}
	var body confirmation
	if !core.Read(w, r, &body) {
		return nil
	}
	if body.Digest != x.Digest || body.Generation != x.Generation {
		return conflict("请核对版本和代次后再轮换服务密钥")
	}
	if body.Action == "disable" {
		if err = s.store.Delete(s.ctx, s.project, "endpoint_key", x.ID); err != nil {
			return err
		}
		core.JSON(w, 200, map[string]string{"state": "disabled"})
		return nil
	}
	if body.Action != "rotate" {
		return bad("仅可轮换或停用凭据")
	}
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return err
	}
	raw := base64.RawURLEncoding.EncodeToString(b)
	if err = s.store.Put(s.ctx, s.project, "endpoint_key", x.ID, keyRecord{hash([]byte(raw)), time.Now().UTC()}); err != nil {
		return err
	}
	core.JSON(w, 200, map[string]string{"endpoint": "/v3/endpoints/" + s.project + "~" + x.ID, "token": raw})
	return nil
}

type decision struct {
	ID          string    `json:"request_id"`
	Release     string    `json:"release_id"`
	Generation  int       `json:"generation"`
	SubjectHash string    `json:"subject_hash"`
	Input       string    `json:"input_digest"`
	TopK        int       `json:"top_k"`
	Size        int       `json:"size"`
	Issued      time.Time `json:"issued_at"`
	LatencyUS   int64     `json:"latency_us"`
	Client      string    `json:"client"`
}
type prediction struct {
	ID         string  `json:"request_id"`
	Release    string  `json:"release_id"`
	Generation int     `json:"generation"`
	Items      []entry `json:"items"`
	Short      string  `json:"short_reason,omitempty"`
}

func client(r *http.Request) string {
	if r.PathValue("endpoint") != "" {
		return hash([]byte(r.Header.Get("Authorization")))
	}
	return "dashboard"
}
func response(d decision, items []entry) prediction {
	result := prediction{ID: d.ID, Release: d.Release, Generation: d.Generation, Items: items[:min(len(items), d.TopK)]}
	if len(items) < d.TopK {
		result.Short = "eligible_exhausted"
	}
	return result
}

type inputEvent struct {
	Subject   string    `json:"subject_ref"`
	Scene     string    `json:"scene"`
	TopK      int       `json:"top_k"`
	EventID   string    `json:"event_id,omitempty"`
	EventTime time.Time `json:"event_time,omitempty"`
	Schema    int       `json:"schema_version,omitempty"`
}

func predict(s *state, w http.ResponseWriter, r *http.Request) error {
	start := time.Now().UTC()
	x, err := s.find(r.PathValue("id"))
	if err != nil {
		return err
	}
	if x.State != "active" || (!x.Online && r.PathValue("endpoint") != "") {
		return unavailable()
	}
	var q inputEvent
	if !core.Read(w, r, &q) {
		return nil
	}
	key := r.Header.Get("Idempotency-Key")
	if strings.HasSuffix(r.URL.Path, "/events") {
		if q.Schema != 1 || strings.TrimSpace(q.EventID) == "" || len(q.EventID) > 120 || q.EventTime.Before(start.Add(-24*time.Hour)) || q.EventTime.After(start.Add(time.Minute)) {
			return bad("事件需要唯一编号、schema_version 1 及 24 小时内的有效事件时间")
		}
		key = "event:" + q.EventID
	} else if q.EventID != "" || !q.EventTime.IsZero() || q.Schema != 0 {
		return bad("事件字段只允许在 events 入口提交")
	} else if key != "" {
		key = "request:" + key
	}
	if strings.TrimSpace(q.Subject) == "" || len(q.Subject) > 512 || q.Scene != x.Scene || q.TopK < 1 || q.TopK > x.TopK || len(key) == 0 || len(key) > 160 {
		return bad("请检查主体、场景、Top K 与请求幂等键")
	}
	data, err := s.loadData(x, false)
	if err != nil {
		return err
	}
	items, ok := data[q.Subject]
	if !ok {
		return sql.ErrNoRows
	}
	id := "req_" + digest([]string{x.ID, client(r), key})
	if q.EventID != "" {
		var in queuedInput
		err := s.store.Get(s.ctx, s.project, queueKind(x, client(r)), id, &in)
		if err == nil && (in.Signature != digest(q) || in.State != "committed") {
			return conflict("该事件已在持久队列中，请核对其状态和内容")
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	var d decision
	err = s.store.Get(s.ctx, s.project, "decision", id, &d)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		d = decision{ID: id, Release: x.ID, Generation: x.Generation, SubjectHash: hash([]byte(q.Subject)), Input: digest(q), TopK: q.TopK, Size: min(len(items), q.TopK), Issued: start, LatencyUS: time.Since(start).Microseconds(), Client: client(r)}
		if err = s.saveDecision(d); err != nil {
			return err
		}
	case err != nil:
		return err
	case d.Input != digest(q) || d.Generation != x.Generation:
		return conflict("幂等键已绑定其他请求或旧代次")
	}
	if !x.Until.After(time.Now()) {
		return unavailable()
	}
	if r.Header.Get("Prefer") == "respond-async" && r.PathValue("endpoint") != "" {
		core.JSON(w, 202, map[string]string{"request_id": id, "url": "/v3/endpoints/" + r.PathValue("endpoint") + "/requests/" + id})
		return nil
	}
	core.JSON(w, 200, response(d, items))
	return nil
}

func (s *state) replay(r *http.Request, request string) (prediction, error) {
	x, err := s.find(r.PathValue("id"))
	if err != nil {
		return prediction{}, err
	}
	if x.State != "active" || !x.Online {
		return prediction{}, unavailable()
	}
	var d decision
	if err = s.store.Get(s.ctx, s.project, "decision", request, &d); err != nil {
		return prediction{}, err
	}
	if d.Client != client(r) || d.Generation != x.Generation || d.Release != x.ID {
		return prediction{}, sql.ErrNoRows
	}
	if time.Since(d.Issued) > 24*time.Hour {
		return prediction{}, &failure{410, "EXPIRED", "请求已超过保留期"}
	}
	data, err := s.loadData(x, false)
	if err != nil {
		return prediction{}, err
	}
	for key, items := range data {
		if hash([]byte(key)) == d.SubjectHash {
			return response(d, items), nil
		}
	}
	return prediction{}, sql.ErrNoRows
}
func result(s *state, w http.ResponseWriter, r *http.Request) error {
	out, err := s.replay(r, r.PathValue("request_id"))
	if err != nil {
		return err
	}
	core.JSON(w, 200, out)
	return nil
}

// stream sends the finite history of an authenticated decision, then closes.
// The final result is always reauthorized, including after Last-Event-ID.
func stream(s *state, w http.ResponseWriter, r *http.Request) error {
	out, err := s.replay(r, r.URL.Query().Get("request_id"))
	if err != nil {
		return err
	}
	cursor := 0
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		cursor, err = strconv.Atoi(raw)
		if err != nil || cursor < 0 || cursor > 2 {
			return bad("无效的订阅游标")
		}
	}
	if cursor == 2 {
		w.WriteHeader(204)
		return nil
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	for seq, name := range []string{"accepted", "result"} {
		if seq+1 <= cursor {
			continue
		}
		message := map[string]any{"seq": seq + 1, "type": name, "emitted_at": time.Now().UTC(), "release_id": out.Release, "request_id": out.ID, "generation": out.Generation}
		if name == "result" {
			message["result"] = out
		}
		b, _ := json.Marshal(message)
		if _, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", seq+1, name, b); err != nil {
			return nil
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	return nil
}

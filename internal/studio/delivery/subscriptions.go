package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/websocket"
	"readyrec/internal/studio/core"
)

// A monotonic microsecond cursor is committed atomically with the decision.
// Sorting by wall clock only risks skipping late writes and identical timestamps.
type sqlWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func appendDecision(ctx context.Context, db sqlWriter, p string, d decision) error {
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO resources(project,kind,id,body,created_us,updated_us)
 SELECT ?, 'decision', ?, ?, max(coalesce(max(created_us),0)+1,?), ?
 FROM resources WHERE project=? AND kind='decision'`, p, d.ID, raw, d.Issued.UnixMicro(), d.Issued.UnixMicro(), p)
	return err
}
func (s *state) saveDecision(d decision) error {
	err := appendDecision(s.ctx, s.store.DB, s.project, d)
	if err == nil {
		close(s.wake)
		s.wake = make(chan struct{})
	}
	return err
}

type subscription struct {
	ID         string    `json:"stream_id"`
	Release    string    `json:"release_id"`
	Generation int       `json:"generation"`
	Client     string    `json:"client"`
	Start      int64     `json:"start_seq"`
	Ack        int64     `json:"ack"`
	Request    string    `json:"request_id,omitempty"`
	Filter     string    `json:"subject_hash,omitempty"`
	Until      time.Time `json:"expires_at"`
	Cancelled  bool      `json:"cancelled"`
}
type subscribeRequest struct {
	Request string `json:"request_id"`
	Topic   string `json:"topic_ref"`
	Filter  struct {
		Subject string `json:"subject_ref"`
	} `json:"filter"`
}

func subscribe(s *state, w http.ResponseWriter, r *http.Request) error {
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
	var body subscribeRequest
	if !core.Read(w, r, &body) {
		return nil
	}
	key := r.Header.Get("Idempotency-Key")
	if len(key) == 0 || len(key) > 150 || len(body.Filter.Subject) > 512 ||
		(body.Request == "" && body.Topic != "decisions") || (body.Request != "" && (body.Topic != "" || body.Filter.Subject != "")) {
		return bad("请提供操作号并选择单次请求，或订阅 decisions 主题")
	}
	if body.Request != "" {
		if _, err = s.replay(r, body.Request); err != nil {
			return err
		}
	}
	sub := subscription{ID: "stream_" + digest([]string{x.ID, client(r), key}), Client: client(r), Generation: x.Generation, Release: x.ID, Request: body.Request, Until: time.Now().UTC().Add(15 * time.Minute)}
	if body.Filter.Subject != "" {
		sub.Filter = hash([]byte(body.Filter.Subject))
	}
	var prev subscription
	err = s.store.Get(s.ctx, s.project, "stream", sub.ID, &prev)
	switch {
	case err == nil:
		if sub.Generation != prev.Generation || prev.Request != sub.Request || prev.Filter != sub.Filter || prev.Cancelled || time.Now().After(prev.Until) {
			return conflict("该订阅已结束或幂等键已绑定其他参数")
		}
		sub = prev
	case !errors.Is(err, sql.ErrNoRows):
		return err
	default:
		if sub.Request == "" {
			if err = s.store.DB.QueryRowContext(s.ctx, "SELECT coalesce(max(created_us),0) FROM resources WHERE project=? AND kind='decision'", s.project).Scan(&sub.Start); err != nil {
				return err
			}
		}
		if err = s.store.Create(s.ctx, s.project, "stream", sub.ID, sub); err != nil {
			return err
		}
	}
	core.JSON(w, 201, map[string]any{"stream_id": sub.ID, "start_seq": sub.Start, "expires_at": sub.Until})
	return nil
}
func unsubscribe(s *state, w http.ResponseWriter, r *http.Request) error {
	var sub subscription
	if err := s.store.Get(s.ctx, s.project, "stream", r.PathValue("stream_id"), &sub); err != nil {
		return err
	}
	if sub.Client != client(r) || sub.Release != r.PathValue("id") {
		return sql.ErrNoRows
	}
	sub.Cancelled = true
	if err := s.store.Put(s.ctx, s.project, "stream", sub.ID, sub); err != nil {
		return err
	}
	close(s.wake)
	s.wake = make(chan struct{})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type controlFrame struct {
	Type   string `json:"type"`
	Stream string `json:"stream_id"`
	After  int64  `json:"after_seq"`
	Seq    int64  `json:"seq"`
}
type decisionFrame struct {
	Type       string      `json:"type"`
	Stream     string      `json:"stream_id"`
	Sequence   int64       `json:"seq"`
	Request    string      `json:"request_id"`
	Release    string      `json:"release_id"`
	Generation int         `json:"generation"`
	At         time.Time   `json:"emitted_at"`
	Decision   *prediction `json:"result,omitempty"`
}

type streamWindow struct {
	after int64
	done  bool
	wait  <-chan struct{}
	frame *decisionFrame
}

func (s *state) subscription(r *http.Request, id string) (subscription, error) {
	var sub subscription
	if err := s.store.Get(s.ctx, s.project, "stream", id, &sub); err != nil {
		return sub, err
	}
	if sub.Client != client(r) || sub.Release != r.PathValue("id") {
		return sub, sql.ErrNoRows
	}
	if sub.Cancelled || time.Now().After(sub.Until) {
		return sub, &failure{410, "EXPIRED", "订阅已过期或已取消"}
	}
	x, err := s.find(sub.Release)
	if err != nil {
		return sub, err
	}
	if x.Generation != sub.Generation || x.State != "active" || !x.Online {
		return sub, unavailable()
	}
	return sub, s.check(x)
}

// Each poll authenticates the caller and verifies the current routing generation.
// No low-speed connection may retain a project lock or a SQL cursor.
func (a *service) next(r *http.Request, id string, after int64) (streamWindow, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	window := streamWindow{after: after, wait: a.wake}
	p, ok := authenticate(r, a.store)
	if !ok {
		return window, &failure{401, "INVALID_CREDENTIAL", "服务凭据不可用"}
	}
	s, err := a.load(r.Context(), p)
	if err != nil {
		return window, err
	}
	sub, err := s.subscription(r, id)
	if err != nil {
		return window, err
	}
	if after == 0 {
		after = max(sub.Ack, sub.Start)
	}
	if after < sub.Start || sub.Request != "" && after > 2 {
		return window, bad("游标不在订阅范围内")
	}
	window.after = after
	var request string
	var seq int64
	typ := "result"
	if sub.Request != "" {
		if after == 2 {
			window.done = true
			return window, nil
		}
		request = sub.Request
		seq = after + 1
		if seq == 1 {
			typ = "accepted"
		}
	} else {
		// Read a single eligible frame. JSON is a UTF-8 blob in the shared control ledger.
		err = s.store.DB.QueryRowContext(s.ctx, `SELECT id,created_us FROM resources WHERE project=? AND kind='decision' AND created_us>?
 AND json_extract(CAST(body AS TEXT),'$.client')=? AND json_extract(CAST(body AS TEXT),'$.release_id')=?
 AND json_extract(CAST(body AS TEXT),'$.generation')=? AND (?='' OR json_extract(CAST(body AS TEXT),'$.subject_hash')=?)
 ORDER BY created_us ASC LIMIT 1`, p, after, sub.Client, sub.Release, sub.Generation, sub.Filter, sub.Filter).Scan(&request, &seq)
		if errors.Is(err, sql.ErrNoRows) {
			return window, nil
		}
		if err != nil {
			return window, err
		}
	}
	out, err := s.replay(r, request)
	if err != nil {
		return window, err
	}
	f := &decisionFrame{Type: typ, Stream: id, Sequence: seq, Request: request, Release: sub.Release, Generation: sub.Generation, At: time.Now().UTC()}
	if typ == "result" {
		f.Decision = &out
	}
	window.frame = f
	window.after = seq
	return window, nil
}

func (a *service) streamHandler(ws bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		if _, ok := authenticate(r, a.store); !ok {
			core.Error(w, 401, "INVALID_CREDENTIAL", "无效的服务凭据")
			return
		}
		select {
		case a.streams <- struct{}{}:
			defer func() { <-a.streams }()
		default:
			w.Header().Set("Retry-After", "5")
			core.Error(w, 429, "STREAM_LIMIT", "订阅连接已满")
			return
		}
		if ws {
			if _, ok := w.(http.Hijacker); !ok || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+r.Host {
				core.Error(w, 400, "WS_HANDSHAKE", "需要有效的本机 WebSocket 升级请求")
				return
			}
			server := websocket.Server{Handler: func(conn *websocket.Conn) { a.socket(conn, r) }}
			server.ServeHTTP(w, r)
			return
		}
		id := r.URL.Query().Get("stream_id")
		if id == "" {
			a.handle(true, stream)(w, r)
			return
		}
		var cursor int64
		if last := r.Header.Get("Last-Event-ID"); last != "" {
			v, err := strconv.ParseInt(last, 10, 64)
			if err != nil || v < 0 {
				respond(w, bad("游标格式错误"))
				return
			}
			cursor = v
		}
		ctl := http.NewResponseController(w)
		started := false
		for {
			step, err := a.next(r, id, cursor)
			if err != nil {
				if !started {
					respond(w, err)
				}
				return
			}
			if step.done {
				if !started {
					w.WriteHeader(204)
				}
				return
			}
			if !started {
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				w.Header().Set("X-Accel-Buffering", "no")
				_ = ctl.SetWriteDeadline(time.Now().Add(4 * time.Second))
				if _, err = fmt.Fprint(w, ": connected\n\n"); err != nil || ctl.Flush() != nil {
					return
				}
				started = true
			}
			cursor = step.after
			if step.frame == nil {
				select {
				case <-r.Context().Done():
					return
				case <-step.wait:
					continue
				case <-time.After(2 * time.Second):
					_ = ctl.SetWriteDeadline(time.Now().Add(4 * time.Second))
					if _, err = fmt.Fprint(w, ": heartbeat\n\n"); err != nil || ctl.Flush() != nil {
						return
					}
				}
				continue
			}
			b, err := json.Marshal(step.frame)
			if err != nil {
				return
			}
			_ = ctl.SetWriteDeadline(time.Now().Add(4 * time.Second))
			if _, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", cursor, step.frame.Type, b); err != nil || ctl.Flush() != nil {
				return
			}
		}
	}
}

func (a *service) socket(conn *websocket.Conn, r *http.Request) {
	conn.MaxPayloadBytes = 2048
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var msg controlFrame
	if websocket.JSON.Receive(conn, &msg) != nil || msg.Type != "subscribe" || msg.Stream == "" || msg.After < 0 {
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Minute))
	updates := make(chan controlFrame, 1)
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(updates)
		for {
			var c controlFrame
			if websocket.JSON.Receive(conn, &c) != nil {
				return
			}
			select {
			case updates <- c:
			case <-done:
				return
			}
		}
	}()
	after := msg.After
	for {
		step, err := a.next(r, msg.Stream, after)
		if err != nil || step.done {
			return
		}
		after = step.after
		if step.frame != nil {
			_ = conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
			if websocket.JSON.Send(conn, step.frame) != nil {
				return
			}
		}
		var wake <-chan struct{}
		idle := 2 * time.Second
		if step.frame == nil {
			wake = step.wait
		} else {
			idle = 12 * time.Second
		}
		select {
		case <-r.Context().Done():
			return
		case <-wake:
			continue
		case <-time.After(idle):
			if step.frame != nil {
				return
			}
		case c, ok := <-updates:
			if !ok || c.Stream != msg.Stream {
				return
			}
			if c.Type == "cancel" {
				_ = a.acknowledge(r, c, true)
				return
			}
			if c.Type != "ack" || step.frame == nil || c.Seq != after || a.acknowledge(r, c, false) != nil {
				return
			}
		}
	}
}
func (a *service) acknowledge(r *http.Request, c controlFrame, cancel bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := authenticate(r, a.store)
	if !ok {
		return unavailable()
	}
	s, err := a.load(r.Context(), p)
	if err != nil {
		return err
	}
	sub, err := s.subscription(r, c.Stream)
	if err != nil {
		return err
	}
	sub.Cancelled = cancel
	if !cancel {
		sub.Ack = max(sub.Ack, c.Seq)
	}
	return a.store.Put(s.ctx, p, "stream", sub.ID, sub)
}

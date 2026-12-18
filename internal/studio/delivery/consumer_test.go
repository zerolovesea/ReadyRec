package delivery

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type inputPage struct {
	Consumer consumer       `json:"consumer"`
	Items    []inputReceipt `json:"items"`
	Next     int64          `json:"next_seq"`
}
type queueTest struct {
	*fixture
	x    release
	base string
}

func newQueue(t *testing.T) *queueTest {
	f := setup(t)
	x := f.publish()
	return &queueTest{f, x, access(f, x)}
}
func (q *queueTest) event(id string) inputEvent {
	return inputEvent{Schema: 1, EventID: id, Subject: "001", Scene: "home", TopK: 2, EventTime: time.Now().UTC()}
}
func (q *queueTest) send(method, path string, body any, status int, dst any) string {
	q.t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, q.base+path, bytes.NewReader(b))
	r.RemoteAddr = "127.0.0.1:3210"
	r.Header.Set("Authorization", "Bearer "+q.token)
	w := httptest.NewRecorder()
	q.mux.ServeHTTP(w, r)
	if w.Code != status {
		q.t.Fatalf("%s status=%d want=%d %s", path, w.Code, status, w.Body.String())
	}
	if dst != nil {
		if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
			q.t.Fatal(err)
		}
	}
	return w.Body.String()
}
func (q *queueTest) wait() {
	q.t.Helper()
	done := make(chan struct{})
	go func() { q.app.workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		q.t.Fatal("consumer did not drain")
	}
}
func (q *queueTest) input(events ...inputEvent) inputPage {
	var page inputPage
	q.send("POST", "/inputs", map[string]any{"events": events}, 202, &page)
	return page
}
func (q *queueTest) restart() {
	q.t.Helper()
	q.mux = http.NewServeMux()
	q.app = &service{store: q.app.store, input: q.app.input, verifySource: q.app.verifySource, memo: map[string]batch{}}
	q.app.register(q.mux)
}
func TestQueueBackpressureRecoveryAndReplay(t *testing.T) {
	q := newQueue(t)
	q.call("GET", q.base+"/consumer", nil, 403, nil)
	token := q.token
	q.token = ""
	q.send("GET", "/consumer", nil, 401, nil)
	q.token = token
	q.send("PUT", "/consumer", map[string]any{"action": "configure", "expected_revision": 0, "settings": consumerSettings{Limit: 3, Lateness: 120}}, 200, nil)
	q.send("PUT", "/consumer", map[string]any{"action": "pause", "expected_revision": 1}, 200, nil)
	q.send("PUT", "/consumer", map[string]any{"action": "resume", "expected_revision": 1}, 409, nil)
	a, b := q.event("first"), q.event("second")
	p := q.input(a, b, a)
	if p.Consumer.Offset != 2 || p.Consumer.Checkpoint != 0 || p.Items[2].Seq != 1 || !p.Items[2].Duplicate {
		t.Fatal(p)
	}
	q.send("POST", "/inputs", map[string]any{"events": []inputEvent{q.event("third"), q.event("fourth")}}, 429, nil)
	q.send("POST", "/events", a, 409, nil)
	changed := a
	changed.TopK = 1
	q.send("POST", "/inputs", map[string]any{"events": []inputEvent{q.event("third"), changed}}, 409, nil)
	q.restart()
	q.wait()
	var before consumer
	q.send("GET", "/consumer", nil, 200, &before)
	if !before.Paused || before.Offset != 2 || before.Checkpoint != 0 {
		t.Fatal(before)
	}
	// Simulate process loss immediately after recording resume and before the first worker step.
	q.app.working[before.ID] = true
	q.send("PUT", "/consumer", map[string]any{"action": "resume", "expected_revision": 2}, 200, nil)
	q.restart()
	q.wait()
	var out inputPage
	q.send("GET", "/inputs/replay?after_seq=0", nil, 200, &out)
	if out.Next != 2 || out.Consumer.Delivered != 2 || len(out.Items) != 2 || out.Items[0].Result == nil || out.Items[0].Result.Items[0].Item != "a" {
		t.Fatal(out)
	}
	var sync prediction
	q.send("POST", "/events", a, 200, &sync)
	if sync.ID != out.Items[0].Request {
		t.Fatal("sync and queued requests diverged")
	}
	if replay := q.input(a); replay.Items[0].Request != sync.ID || !replay.Items[0].Duplicate {
		t.Fatal(replay)
	}
	var tail inputPage
	q.send("GET", "/inputs/replay?after_seq=1", nil, 200, &tail)
	if len(tail.Items) != 1 || tail.Items[0].Seq != 2 {
		t.Fatal(tail)
	}
	q.send("GET", "/inputs/replay?after_seq=3", nil, 422, nil)
	q.call("PUT", root+"/blocks", map[string]any{"release_id": q.x.ID, "kind": "subject", "key": "001", "reason": "移除", "expected_generation": 1}, 200, nil)
	q.send("GET", "/inputs/replay", nil, 503, nil)
	q.send("POST", "/inputs", map[string]any{"events": []inputEvent{a}}, 503, nil)
}
func TestQueueCommitFailureCannotAdvanceOffset(t *testing.T) {
	q := newQueue(t)
	db := q.app.store.DB
	// Abort the final checkpoint write after the decision insert, not before.
	_, err := db.Exec(`CREATE TRIGGER break_check BEFORE UPDATE ON resources
 WHEN NEW.kind='event_consumer' AND json_extract(CAST(NEW.body AS TEXT),'$.committed_seq')>0
 BEGIN SELECT RAISE(ABORT,'fixture failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	q.input(q.event("a"))
	q.wait()
	var c consumer
	q.send("GET", "/consumer", nil, 200, &c)
	if !c.Paused || c.Offset != 1 || c.Checkpoint != 0 || c.Fault != "commit_failed" {
		t.Fatal(c)
	}
	var count int
	if err = db.QueryRow("SELECT COUNT(*) FROM resources WHERE kind='decision'").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if _, err = db.Exec("DROP TRIGGER break_check"); err != nil {
		t.Fatal(err)
	}
	q.send("PUT", "/consumer", map[string]any{"action": "resume", "expected_revision": c.Revision}, 200, nil)
	q.wait()
	var done consumer
	q.send("GET", "/consumer", nil, 200, &done)
	if done.Delivered != 1 || done.Checkpoint != 1 || done.Paused || done.Fault != "" {
		t.Fatal(done)
	}
}
func TestLateIsolatedAndRotatedEvents(t *testing.T) {
	q := newQueue(t)
	first, late, other, invalid := q.event("first"), q.event("late"), q.event("unmapped"), q.event("invalid")
	late.EventTime = first.EventTime.Add(-time.Hour)
	other.Subject = "secret-placeholder"
	invalid.Schema = 9
	q.input(first, late, other, invalid)
	q.wait()
	var out inputPage
	body := q.send("GET", "/inputs/replay", nil, 200, &out)
	if out.Consumer.Checkpoint != 4 || out.Consumer.Isolated != 2 || out.Consumer.Late != 1 || out.Items[1].State != "late" || strings.Contains(body, other.Subject) {
		t.Fatal(out)
	}
	var n int
	if err := q.app.store.DB.QueryRow("SELECT COUNT(*) FROM resources WHERE kind LIKE 'input_%' AND instr(CAST(body AS TEXT),?)>0", other.Subject).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	q.send("POST", "/inputs/2/retry", map[string]int{"expected_revision": 0}, 200, nil)
	q.send("POST", "/inputs/2/retry", map[string]int{"expected_revision": 0}, 409, nil)
	var replay inputPage
	q.send("GET", "/inputs/replay?after_seq=1", nil, 200, &replay)
	if replay.Consumer.Delivered != 2 || replay.Items[0].Result == nil || replay.Consumer.Late != 0 || replay.Next != 4 {
		t.Fatal(replay)
	}
	q.app.working[out.Consumer.ID] = true
	q.input(q.event("pending"))
	previous := q.token
	q.base = access(q.fixture, q.x)
	next := q.token
	q.token = previous
	q.send("GET", "/inputs/replay", nil, 401, nil)
	q.token = next
	q.restart()
	q.wait()
	var empty inputPage
	q.send("GET", "/inputs/replay", nil, 200, &empty)
	if empty.Consumer.Offset != 0 || len(empty.Items) != 0 {
		t.Fatal("new caller saw older input")
	}
	var old consumer
	if err := q.app.store.Get(t.Context(), "p_test", "event_consumer", out.Consumer.ID, &old); err != nil || old.Checkpoint != 4 || !old.Paused {
		t.Fatal(old, err)
	}
}
func TestStreamingNDJSONAcceptsBeforeClose(t *testing.T) {
	q := newQueue(t)
	server := httptest.NewServer(q.mux)
	defer server.Close()
	cl := server.Client()
	cl.Timeout = 4 * time.Second
	reader, writer := io.Pipe()
	defer writer.Close()
	req, err := http.NewRequest("POST", server.URL+q.base+"/inputs/stream", reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	req.Header.Set("Authorization", "Bearer "+q.token)
	first, _ := json.Marshal(q.event("first"))
	go func() { fmt.Fprintln(writer, string(first)) }()
	resp, err := cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() || !strings.Contains(scanner.Text(), `"seq":1`) {
		t.Fatal("missing live acknowledgement", resp.StatusCode, scanner.Text(), scanner.Err())
	}
	fmt.Fprintln(writer, "{bad line")
	writer.Close()
	if !scanner.Scan() || !strings.Contains(scanner.Text(), `"seq":2`) {
		t.Fatal("malformed line not isolated", scanner.Text())
	}
	q.wait()
	var out inputPage
	q.send("GET", "/inputs/replay", nil, 200, &out)
	if out.Consumer.Delivered != 1 || out.Consumer.Isolated != 1 || out.Consumer.Checkpoint != 2 {
		t.Fatal(out)
	}
}
func TestBackgroundMonitorAndShutdown(t *testing.T) {
	q := newQueue(t)
	spec := testRule()
	spec.Minimum = 1
	spec.Metric = "empty_rate"
	q.call("POST", root+"/alerts", spec, 201, nil)
	q.input(q.event("monitored"))
	q.wait()
	q.app.monitor(t.Context())
	var out struct {
		Items      []alertRule
		Background struct {
			OK bool `json:"ok"`
		}
	}
	q.call("GET", root+"/alerts", nil, 200, &out)
	if !out.Background.OK || len(out.Items) != 1 || out.Items[0].open() == nil {
		t.Fatal(out)
	}
	ctx, cancel := context.WithCancel(t.Context())
	stop := RegisterContext(ctx, http.NewServeMux(), q.app.store)
	cancel()
	stop()
}

func TestQueuedDecisionSubscriptionAndSynchronousDedupe(t *testing.T) {
	q := newQueue(t)
	var sub subscription
	q.call("POST", q.base+"/streams", map[string]any{"topic_ref": "decisions"}, 201, &sub)
	input := q.event("stream-first")
	q.input(input)
	q.wait()
	var state inputPage
	q.send("GET", "/inputs/replay", nil, 200, &state)
	req := httptest.NewRequest("GET", q.base+"/stream", nil)
	req.SetPathValue("endpoint", "p_test~"+q.x.ID)
	req.Header.Set("Authorization", "Bearer "+q.token)
	next, err := q.app.next(req, sub.ID, sub.Start)
	if err != nil || next.frame == nil || next.frame.Decision == nil || next.frame.Request != state.Items[0].Request {
		t.Fatalf("missing committed frame %+v %v", next, err)
	}
	q.input(input)
	q.wait()
	again, err := q.app.next(req, sub.ID, next.after)
	if err != nil || again.frame != nil {
		t.Fatal("replayed a duplicate", err)
	}
	syncFirst := q.event("sync-first")
	var served prediction
	q.send("POST", "/events", syncFirst, 200, &served)
	d := q.input(syncFirst)
	if !d.Items[0].Duplicate || d.Items[0].Request != served.ID || d.Consumer.Offset != 1 {
		t.Fatal(d)
	}
}

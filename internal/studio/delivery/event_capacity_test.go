package delivery

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

const (
	eventReaders = 100
	eventRate    = 100
	eventBatch   = 20
	eventSeconds = 15
	eventTotal   = eventRate * eventSeconds
)

type eventBench struct {
	client      *http.Client
	base, token string
	target      release
	ids         []string
}
type trackedStream struct {
	sub     subscription
	seq     int64
	arrival []time.Time
	err     error
	resumed bool
	idle    time.Duration
}

// No user address, key, file, or production workspace is accepted by this test.
func TestLocalEventCapacity(t *testing.T) {
	mode := os.Getenv("READYREC_EVENT_CAPACITY")
	if mode != "1" && mode != "steady" {
		t.Skip("opt in with READYREC_EVENT_CAPACITY=1 or steady")
	}
	recovery := mode == "1"
	wantResumes := 0
	if recovery {
		wantResumes = 2
	}
	t.Logf("recovery=%v", recovery)
	q := newQueue(t)
	server := httptest.NewServer(q.mux)
	defer server.Close()
	transport := &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 110}
	defer transport.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	b := eventBench{base: server.URL + q.base, token: q.token, target: q.x, client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for i := range eventTotal {
		b.ids = append(b.ids, "req_"+digest([]string{q.x.ID, hash([]byte("Bearer " + q.token)), "event:ev" + strconv.Itoa(i)}))
	}
	// All 100 subscriptions exist before the first input. In recovery mode one reader withholds
	// WS acknowledgements to force the real timeout and resumes over SSE.
	readers := make([]trackedStream, eventReaders)
	var wg sync.WaitGroup
	for i := range readers {
		v := &readers[i]
		b.action(t, ctx, "POST", "/streams", fmt.Sprintf("sub-%d", i), map[string]string{"topic_ref": "decisions"}, 201, &v.sub)
		if recovery && i == eventReaders-1 {
			config, err := websocket.NewConfig("ws"+strings.TrimPrefix(b.base, "http")+"/ws", server.URL)
			if err != nil {
				t.Fatal(err)
			}
			config.Header.Set("Authorization", "Bearer "+b.token)
			ws, err := websocket.DialConfig(config)
			if err != nil {
				t.Fatal(err)
			}
			defer ws.Close()
			_ = ws.SetDeadline(time.Now().Add(25 * time.Second))
			if err = websocket.JSON.Send(ws, controlFrame{Type: "subscribe", Stream: v.sub.ID}); err != nil {
				t.Fatal(err)
			}
			wg.Add(1)
			go func() { defer wg.Done(); v.err = b.stall(ctx, ws, v) }()
		} else {
			resp, err := b.sse(ctx, v)
			if err != nil {
				t.Fatal(err)
			}
			wg.Add(1)
			go func() { defer wg.Done(); v.err = b.collect(ctx, v, resp, recovery && i == 0) }()
		}
	}
	b.action(t, ctx, "GET", "/stream?stream_id="+readers[0].sub.ID, "", nil, 429, nil)
	t.Logf("connected=%d excess=429 platform=%s/%s procs=%d go=%s", eventReaders, runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), runtime.Version())
	var accepted []time.Time
	var peak, checkpoint int64
	var paused, restarted, drained time.Time
	start := time.Now()
	for i := 0; i < eventTotal; i += eventBatch {
		due := start.Add(time.Duration(i) * time.Second / eventRate)
		time.Sleep(time.Until(due))
		if recovery && (i == 400 || i == 500) {
			action, rev := "pause", 0
			if i == 500 {
				action, rev = "resume", 1
			}
			b.action(t, ctx, "PUT", "/consumer", "", map[string]any{"action": action, "expected_revision": rev}, 200, nil)
			if i == 400 {
				paused = time.Now()
			} else {
				restarted = time.Now()
			}
		}
		events := make([]inputEvent, eventBatch)
		for j := range events {
			events[j] = q.event("ev" + strconv.Itoa(i+j))
		}
		var page inputPage
		b.action(t, ctx, "POST", "/inputs", "", map[string]any{"events": events}, 202, &page)
		if len(page.Items) != eventBatch {
			t.Fatal("bad receipt count")
		}
		for j, rc := range page.Items {
			if rc.Duplicate || rc.Seq != int64(i+j+1) || rc.State != "accepted" {
				t.Fatal("unexpected receipt")
			}
			accepted = append(accepted, rc.Accepted)
		}
		checkpoint = page.Consumer.Checkpoint
		peak = max(peak, page.Consumer.Offset-checkpoint)
	}
	time.Sleep(time.Until(start.Add(eventSeconds * time.Second)))
	end := time.Now()
	t.Logf("arrival scheduled=%d accepted=%d elapsed_s=%.3f accepted_eps=%.3f sampled_peak_backlog=%d pause_ms=%.2f", eventTotal, len(accepted), end.Sub(start).Seconds(), float64(len(accepted))/end.Sub(start).Seconds(), peak, capacityMS(restarted.Sub(paused)))
	var state consumer
	b.action(t, ctx, "GET", "/consumer", "", nil, 200, &state)
	t.Logf("first_post_load_status elapsed_s=%.3f checkpoint=%d backlog=%d", time.Since(start).Seconds(), state.Checkpoint, state.Offset-state.Checkpoint)
	for state.Checkpoint < eventTotal && time.Since(start) < 70*time.Second {
		time.Sleep(100 * time.Millisecond)
		b.action(t, ctx, "GET", "/consumer", "", nil, 200, &state)
	}
	drained = time.Now()
	wg.Wait()
	var latency []time.Duration
	var frames, within, resumed, complete, failures int
	var last time.Time
	for i, v := range readers {
		if v.err != nil {
			if failures == 0 {
				t.Logf("reader %d: %v", i, v.err)
			}
			failures++
		}
		if v.resumed {
			resumed++
		}
		if len(v.arrival) == eventTotal {
			complete++
		}
		for j, at := range v.arrival {
			if !at.After(end) {
				within++
			}
			if at.After(last) {
				last = at
			}
			frames++
			latency = append(latency, at.Sub(accepted[j]))
		}
	}
	slices.Sort(latency)
	quantile := func(q float64) float64 {
		if len(latency) == 0 {
			return 0
		}
		return capacityMS(latency[int(math.Ceil(q*float64(len(latency))))-1])
	}
	var ledger int
	if err := q.app.store.DB.QueryRow("SELECT count(*) FROM resources WHERE kind='decision'").Scan(&ledger); err != nil {
		t.Fatal(err)
	}
	// Read only after the load is over. updated_us on a committed input
	// records when the consumer prepared the output transaction.
	rows, err := q.app.store.DB.Query("SELECT created_us,updated_us FROM resources WHERE project=? AND kind=? ORDER BY created_us", "p_test", "input_"+state.ID)
	if err != nil {
		t.Fatal(err)
	}
	var queueLatency []time.Duration
	for rows.Next() {
		var seq, stamp int64
		if err := rows.Scan(&seq, &stamp); err != nil {
			t.Fatal(err)
		}
		if seq != int64(len(queueLatency))+1 || seq > eventTotal {
			t.Fatal("input ledger gap")
		}
		queueLatency = append(queueLatency, time.UnixMicro(stamp).Sub(accepted[seq-1]))
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(queueLatency) != eventTotal {
		t.Fatal("incomplete input ledger")
	}
	slices.Sort(queueLatency)
	queueQ := func(q float64) float64 { return capacityMS(queueLatency[int(math.Ceil(q*eventTotal))-1]) }
	t.Logf("before_output_tx_ms p50=%.3f p95=%.3f p99=%.3f max=%.3f", queueQ(.5), queueQ(.95), queueQ(.99), queueQ(1))
	t.Logf("postload_checkpoint_observed_s=%.3f committed=%d isolated=%d late=%d ledger=%d slow_disconnect_s=%.3f resumes=%d", drained.Sub(end).Seconds(), state.Checkpoint, state.Isolated, state.Late, ledger, readers[eventReaders-1].idle.Seconds(), resumed)
	t.Logf("frames=%d in_window=%d window_frames_ps=%.2f complete_readers=%d errors=%d last_frame_s=%.3f postload_tail_s=%.3f p50_ms=%.3f p95_ms=%.3f p99_ms=%.3f max_ms=%.3f", frames, within, float64(within)/end.Sub(start).Seconds(), complete, failures, last.Sub(start).Seconds(), max(0., last.Sub(end).Seconds()), quantile(.5), quantile(.95), quantile(.99), quantile(1))
	if complete != eventReaders || failures != 0 || resumed != wantResumes || ledger != eventTotal || state.Delivered != eventTotal || state.Checkpoint != eventTotal || state.Isolated+state.Late != 0 {
		t.Error("fanout or recovery was incomplete")
	}
}

func (b *eventBench) action(t *testing.T, ctx context.Context, method, path, key string, input any, want int, out any) {
	t.Helper()
	raw, _ := json.Marshal(input)
	req, err := http.NewRequestWithContext(ctx, method, b.base+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		t.Fatal("loopback request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("%s status=%d want=%d", method, resp.StatusCode, want)
	}
	if out != nil {
		if err = json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
}
func (b *eventBench) sse(ctx context.Context, v *trackedStream) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", b.base+"/stream?stream_id="+v.sub.ID, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	if v.seq != 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatInt(v.seq, 10))
	}
	for range 50 {
		resp, err := b.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("connection failed")
		}
		if resp.StatusCode == 200 {
			return resp, nil
		}
		resp.Body.Close()
		if resp.StatusCode != 429 {
			return nil, fmt.Errorf("SSE status %d", resp.StatusCode)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("no free slot after reconnect")
}
func (b *eventBench) receive(v *trackedStream, f decisionFrame) error {
	i := len(v.arrival)
	if f.Type != "result" || f.Stream != v.sub.ID || f.Release != b.target.ID || f.Generation != b.target.Generation || f.Sequence <= v.seq || f.Request != b.ids[i] || f.Decision == nil || f.Decision.ID != f.Request || f.Decision.Release != f.Release || f.Decision.Generation != f.Generation || f.Decision.Short != "" {
		return fmt.Errorf("wrong order, duplicate or invalid decision at %d", i)
	}
	items := f.Decision.Items
	if len(items) != 2 || items[0].Item != "a" || items[1].Item != "c" || items[0].Rank != 1 || items[1].Rank != 2 || items[0].Score != .9 || items[1].Score != .7 {
		return fmt.Errorf("incorrect recommendation at %d", i)
	}
	v.seq = f.Sequence
	v.arrival = append(v.arrival, time.Now())
	return nil
}
func (b *eventBench) collect(ctx context.Context, v *trackedStream, resp *http.Response, interrupt bool) error {
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		raw, ok := strings.CutPrefix(scanner.Text(), "data: ")
		if !ok {
			continue
		}
		var f decisionFrame
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			return err
		}
		if err := b.receive(v, f); err != nil {
			return err
		}
		if len(v.arrival) == eventTotal {
			return nil
		}
		if interrupt && len(v.arrival) == 30 {
			resp.Body.Close()
			time.Sleep(250 * time.Millisecond)
			next, err := b.sse(ctx, v)
			if err != nil {
				return err
			}
			v.resumed = true
			return b.collect(ctx, v, next, false)
		}
	}
	return fmt.Errorf("interrupted after %d frames", len(v.arrival))
}
func (b *eventBench) stall(ctx context.Context, ws *websocket.Conn, v *trackedStream) error {
	var f decisionFrame
	if err := websocket.JSON.Receive(ws, &f); err != nil {
		return err
	}
	if err := b.receive(v, f); err != nil {
		return err
	}
	start := time.Now()
	if websocket.JSON.Receive(ws, &f) == nil {
		return fmt.Errorf("WS advanced without ack")
	}
	v.idle = time.Since(start)
	if v.idle < 11*time.Second || v.idle > 18*time.Second {
		return fmt.Errorf("unexpected slow subscriber deadline")
	}
	resp, err := b.sse(ctx, v)
	if err != nil {
		return err
	}
	v.resumed = true
	return b.collect(ctx, v, resp, false)
}

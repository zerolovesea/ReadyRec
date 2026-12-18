package delivery

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func access(f *fixture, x release) string {
	var out struct{ Token, Endpoint string }
	f.call("POST", root+"/releases/"+x.ID+"/credential", confirmation{Action: "rotate", Generation: x.Generation, Digest: x.Digest}, 200, &out)
	f.token = out.Token
	return out.Endpoint
}
func TestDecisionStream(t *testing.T) {
	f := setup(t)
	x := f.publish()
	base := access(f, x)
	var sub subscription
	f.call("POST", base+"/streams", map[string]any{"topic_ref": "decisions", "filter": map[string]string{"subject_ref": "001"}}, 201, &sub)
	server := httptest.NewServer(f.mux)
	defer server.Close()
	client := server.Client()
	client.Timeout = 4 * time.Second
	next := func(seq int64) *decisionFrame {
		req, err := http.NewRequest("GET", server.URL+base+"/stream?stream_id="+sub.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.token)
		req.Header.Set("Last-Event-ID", strconv.FormatInt(seq, 10))
		rsp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer rsp.Body.Close()
		scan := bufio.NewScanner(rsp.Body)
		for scan.Scan() {
			b, ok := strings.CutPrefix(scan.Text(), "data: ")
			if !ok {
				continue
			}
			var out decisionFrame
			if err = json.Unmarshal([]byte(b), &out); err != nil {
				t.Fatal(err)
			}
			return &out
		}
		t.Fatalf("no SSE frame: status %d %v", rsp.StatusCode, scan.Err())
		return nil
	}
	q := map[string]any{"event_id": "e0", "event_time": time.Now().UTC(), "schema_version": 1, "subject_ref": "002", "scene": "home", "top_k": 2}
	f.call("POST", base+"/events", q, 200, nil)
	q["event_id"] = "e1"
	q["subject_ref"] = "001"
	f.call("POST", base+"/events", q, 200, nil)
	f.call("POST", base+"/events", q, 200, nil)
	a := next(0)
	if a.Type != "result" || a.Decision == nil || len(a.Decision.Items) != 2 {
		t.Fatal(a)
	}
	q["event_id"] = "e2"
	f.call("POST", base+"/events", q, 200, nil)
	b := next(a.Sequence)
	if b.Sequence <= a.Sequence || b.Request == a.Request {
		t.Fatal("cursor replayed duplicate")
	}
	config, err := websocket.NewConfig("ws"+strings.TrimPrefix(server.URL, "http")+base+"/ws", server.URL)
	if err != nil {
		t.Fatal(err)
	}
	config.Header.Set("Authorization", "Bearer "+f.token)
	ws, err := websocket.DialConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.SetDeadline(time.Now().Add(4 * time.Second))
	if err = websocket.JSON.Send(ws, controlFrame{Type: "subscribe", Stream: sub.ID, After: a.Sequence}); err != nil {
		t.Fatal(err)
	}
	var out decisionFrame
	if err = websocket.JSON.Receive(ws, &out); err != nil || out.Sequence != b.Sequence {
		t.Fatalf("socket replay got %+v, %v", out, err)
	}
	if err = websocket.JSON.Send(ws, controlFrame{Type: "ack", Stream: sub.ID, Seq: b.Sequence}); err != nil {
		t.Fatal(err)
	}
	q["event_id"] = "e3"
	f.call("POST", base+"/events", q, 200, nil)
	if err = websocket.JSON.Receive(ws, &out); err != nil || out.Sequence <= b.Sequence {
		t.Fatalf("socket tail got %+v, %v", out, err)
	}
	if err = websocket.JSON.Send(ws, controlFrame{Type: "cancel", Stream: sub.ID}); err != nil {
		t.Fatal(err)
	}
	if err = websocket.JSON.Receive(ws, &out); err == nil {
		t.Fatal("cancellation ignored")
	}
	f.call("GET", base+"/stream?stream_id="+sub.ID, nil, 410, nil)
	f.call("DELETE", base+"/streams/"+sub.ID, nil, 204, nil)
}

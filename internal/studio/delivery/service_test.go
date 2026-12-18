package delivery

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/xuri/excelize/v2"
	"readyrec/internal/studio/core"
)

const root = "/v3/projects/p_test"

type fixture struct {
	t     *testing.T
	mux   *http.ServeMux
	app   *service
	token string
}

func sample(id string) input {
	return input{source{ID: id, Name: "模拟候选", FeatureVersion: "v1", Task: "recommendation", Algorithm: "popular", Digest: "d1"}, []candidate{{"001", "a", "red", .9, 1}, {"001", "b", "red", .8, 2}, {"001", "c", "green", .7, 3}, {"002", "", "", 0, 0}}}
}
func setup(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := core.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	app := &service{store: store, memo: map[string]batch{},
		input:        func(_ context.Context, _ *core.Store, _, id string) (input, error) { return sample(id), nil },
		verifySource: func(context.Context, *core.Store, string, source) error { return nil }}
	mux := http.NewServeMux()
	app.register(mux)
	return &fixture{t: t, app: app, mux: mux}
}
func (f *fixture) request(method, path string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Idempotency-Key", "one")
	if f.token != "" {
		r.Header.Set("Authorization", "Bearer "+f.token)
	}
	rr := httptest.NewRecorder()
	f.mux.ServeHTTP(rr, r)
	return rr
}
func (f *fixture) call(method, path string, body any, status int, dst any) string {
	f.t.Helper()
	rr := f.request(method, path, body)
	if rr.Code != status {
		f.t.Fatalf("%s %s got %d want %d: %s", method, path, rr.Code, status, rr.Body.String())
	}
	if dst != nil {
		if err := json.Unmarshal(rr.Body.Bytes(), dst); err != nil {
			f.t.Fatal(err)
		}
	}
	return rr.Body.String()
}
func validPlan() plan {
	return plan{Name: "测试", Scene: "home", RunIDs: []string{"run"}, TopK: 2, GroupLimit: 2, Diversity: .35, Format: "csv", Filename: "文件名", Online: true}
}
func (f *fixture) approve() release {
	f.t.Helper()
	var x release
	f.call("POST", root+"/releases", validPlan(), 201, &x)
	path := root + "/releases/" + x.ID + "/"
	f.call("POST", path+"validate", nil, 200, &x)
	c := confirmation{Digest: x.Digest, Action: "approve", Reason: "核对通过", Generation: x.Expected}
	f.call("PUT", path+"routing", c, 422, nil)
	f.call("POST", path+"submit", c, 200, &x)
	f.call("PUT", path+"approval", c, 200, &x)
	return x
}
func (f *fixture) publish() release {
	x := f.approve()
	f.call("PUT", root+"/releases/"+x.ID+"/routing", confirmation{Digest: x.Digest, Action: "activate", Generation: x.Expected}, 200, &x)
	return x
}
func TestProjectReleaseDeliveryAndWithdrawal(t *testing.T) {
	f := setup(t)
	x := f.publish()
	if x.Subjects != 2 || x.Rows != 2 || x.Empty != 1 || x.Generation != 1 || x.State != "active" {
		t.Fatalf("bad release %+v", x)
	}
	path := root + "/releases/" + x.ID + "/"
	f.call("GET", "/v3/projects/other/releases/"+x.ID, nil, 404, nil)
	var d receipt
	req := map[string]any{"release_id": x.ID, "expected_generation": 1, "output_digest": x.Digest}
	f.call("POST", root+"/deliveries", req, 201, &d)
	var again receipt
	f.call("POST", root+"/deliveries", req, 200, &again)
	if d.ID != again.ID || d.State != "committed" {
		t.Fatal("delivery not idempotent")
	}
	file := root + "/deliveries/" + d.ID + "/"
	ticket := map[string]any{"digest": d.Digest, "recipient": "数据分析组", "deadline": "2026-12-19"}
	f.call("PUT", file+"void", ticket, 409, nil)
	b := f.call("GET", file+"download", nil, 200, nil)
	rs, err := csv.NewReader(strings.NewReader(b)).ReadAll()
	if err != nil || len(rs) != 3 || rs[1][0] != "001" || rs[2][1] != "c" || rs[2][2] != "2" || hash([]byte(b)) != d.Digest {
		t.Fatalf("bad file %q %v", b, err)
	}
	var key struct{ Token, Endpoint string }
	f.call("POST", path+"credential", confirmation{Action: "rotate", Generation: 1, Digest: x.Digest}, 200, &key)
	query := map[string]any{"subject_ref": "001", "top_k": 2, "scene": "home"}
	f.call("POST", key.Endpoint+"/predict", query, 401, nil)
	f.token = key.Token
	var response prediction
	f.call("POST", key.Endpoint+"/predict", query, 200, &response)
	if len(response.Items) != 2 || response.Items[1].Item != "c" {
		t.Fatalf("decision %v", response)
	}
	query["top_k"] = 1
	f.call("POST", key.Endpoint+"/predict", query, 409, nil)
	query["top_k"] = 2
	f.call("POST", key.Endpoint+"/predict", query, 200, nil)
	stream := key.Endpoint + "/stream?request_id=" + response.ID
	if b = f.call("GET", stream, nil, 200, nil); !strings.Contains(b, "event: result") || !strings.Contains(b, "event: accepted") {
		t.Fatal("malformed stream")
	}
	f.call("GET", path+"stream?request_id="+response.ID, nil, 404, nil)
	f.call("GET", key.Endpoint+"/requests/"+response.ID, nil, 200, nil)
	f.call("PUT", root+"/blocks", map[string]any{"release_id": x.ID, "kind": "subject", "key": "001", "reason": "测试撤回", "expected_generation": 1}, 200, nil)
	f.call("GET", file+"download", nil, 409, nil)
	f.call("GET", file+"preview", nil, 409, nil)
	f.call("PUT", file+"void", ticket, 200, nil)
	ticket["reference"] = "proof-01"
	ticket["evidence"] = "接收方已经确认删除"
	var acknowledged receipt
	f.call("PUT", file+"void", ticket, 200, &acknowledged)
	if acknowledged.Void == nil || acknowledged.Void.Confirmed == nil || acknowledged.Void.Reference != ticket["reference"] {
		t.Fatalf("missing void evidence: %+v", acknowledged)
	}
	f.call("PUT", file+"void", ticket, 409, nil)
	f.call("GET", file+"download", nil, 409, nil)
	f.call("POST", key.Endpoint+"/predict", query, 503, nil)
	f.call("GET", stream, nil, 503, nil)
	f.call("GET", path+"preview", nil, 503, nil)
	f.call("POST", root+"/deliveries", req, 409, nil)
	next := f.publish()
	if next.Rows != 0 || next.Subjects != 1 || next.Empty != 1 || next.Generation != 2 {
		t.Errorf("revival %+v", next)
	}
}
func TestConcurrentActivationPauseRollbackAndTampering(t *testing.T) {
	f := setup(t)
	a, b := f.approve(), f.approve()
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for _, x := range []release{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- f.request("PUT", root+"/releases/"+x.ID+"/routing", confirmation{Digest: x.Digest, Action: "activate"}).Code
		}()
	}
	wg.Wait()
	close(codes)
	got := map[int]int{}
	for c := range codes {
		got[c]++
	}
	if got[200] != 1 || got[409] != 1 {
		t.Fatal(got)
	}
	f.call("GET", root+"/releases/"+a.ID, nil, 200, &a)
	if a.State != "active" {
		a = b
	}
	route := root + "/releases/" + a.ID + "/routing"
	f.call("PUT", route, confirmation{Digest: a.Digest, Action: "pause", Generation: 1}, 200, nil)
	y := f.publish()
	if y.State != "paused" {
		t.Fatal("activation ignored pause")
	}
	f.call("PUT", root+"/releases/"+y.ID+"/routing", confirmation{Digest: y.Digest, Action: "resume", Generation: 3}, 200, nil)
	f.call("PUT", route, confirmation{Digest: a.Digest, Action: "rollback", Generation: 4}, 200, &a)
	if a.State != "active" || a.Generation != 5 {
		t.Fatal("rollback lost generation")
	}
	p := filepath.Join(f.app.store.Dir("p_test"), a.ID+"-"+a.DataDigest+".json")
	if err := os.WriteFile(p, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	f.call("POST", root+"/deliveries", map[string]any{"release_id": a.ID, "expected_generation": 5, "output_digest": a.Digest}, 409, nil)
}
func TestAttributionOnlyCountsRealExposures(t *testing.T) {
	f := setup(t)
	x := f.publish()
	var decision prediction
	f.call("POST", root+"/releases/"+x.ID+"/predict", map[string]any{"subject_ref": "001", "scene": "home", "top_k": 1}, 200, &decision)
	var reports struct{ Items []summary }
	f.call("GET", root+"/reports", nil, 200, &reports)
	if reports.Items[0].CTR != nil || reports.Items[0].Requests != 1 {
		t.Fatal("query incorrectly counted exposure")
	}
	e := observation{Action: "click", ID: "click", Request: decision.ID, Impression: "0", Item: "b", Position: 1, At: time.Now().UTC()}
	f.call("POST", root+"/feedback", e, 422, nil)
	e.Item = "a"
	if !strings.Contains(f.call("POST", root+"/feedback", e, 200, nil), "pending") {
		t.Fatal("expected missing impression")
	}
	if !strings.Contains(f.call("POST", root+"/feedback", e, 200, nil), "duplicate") {
		t.Fatal("expected duplicate")
	}
	e.ID = "repeat-click"
	f.call("POST", root+"/feedback", e, 200, nil)
	e.Impression = "1"
	e.ID = "click-1"
	f.call("POST", root+"/feedback", e, 200, nil)
	for n := range 4 {
		e.Impression = fmt.Sprint(n)
		e.ID = "show" + e.Impression
		e.Action = "impression"
		f.call("POST", root+"/feedback", e, 200, nil)
	}
	f.call("GET", root+"/reports", nil, 200, &reports)
	m := reports.Items[0]
	if m.Clicked != 2 || m.Impressions != 4 || m.Pending != 0 || m.CTR == nil || *m.CTR != .5 {
		t.Fatalf("bad attribution %+v", m)
	}
}
func TestCompileAndFormats(t *testing.T) {
	r := release{plan: validPlan()}
	r.RunIDs = []string{"a", "b"}
	ins := []input{sample("a"), sample("b")}
	result, err := compile(t.Context(), &r, ins, blocked{})
	if err != nil || len(result["001"]) != 2 || result["001"][1].Item != "c" {
		t.Fatalf("bad merge %v %v", result, err)
	}
	rs := rows(r, result, 10)
	for _, format := range []string{"csv", "txt", "xlsx", "parquet"} {
		b, err := serialize(format, rs)
		if err != nil || len(b) == 0 {
			t.Fatalf("bad %s: %v", format, err)
		}
		switch format {
		case "xlsx":
			book, err := excelize.OpenReader(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			cell, err := book.GetCellValue("Sheet1", "A2")
			_ = book.Close()
			if cell != "001" || err != nil {
				t.Fatalf("XLSX discarded leading zero %q %v", cell, err)
			}
		case "parquet":
			data, err := parquet.Read[row](bytes.NewReader(b), int64(len(b)))
			if err != nil || len(data) != len(rs) || data[0] != rs[0] {
				t.Fatal(data, err)
			}
		}
	}
	ins[1].FeatureVersion = "v2"
	if _, err := compile(t.Context(), &r, ins, blocked{}); err == nil {
		t.Fatal("mismatched dependency accepted")
	}
	r.Filename = "../bad"
	if err := r.check(); err == nil {
		t.Fatal("path escape accepted")
	}
	if _, err := serialize("csv", []row{{Subject: "=cmd"}}); err == nil {
		t.Fatal("unsafe formula accepted")
	}
}

func TestScalarArtifacts(t *testing.T) {
	rs := []scalar{{"id01", "2024-01-01T00:00:00Z", "temp", -2.3, "scalar", "m01"}}
	for _, format := range []string{"parquet", "csv", "xlsx", "txt"} {
		b, err := serializeScalars(format, rs)
		if err != nil {
			t.Fatal(err)
		}
		switch format {
		case "csv":
			if !strings.Contains(string(b), "as_of,target,value,score_kind,model_version") || !strings.Contains(string(b), "temp,-2.3,scalar,m01") {
				t.Error(string(b))
			}
		case "parquet":
			rows, err := parquet.Read[scalar](bytes.NewReader(b), int64(len(b)))
			if err != nil || len(rows) != 1 || rows[0] != rs[0] {
				t.Fatal(rows, err)
			}
		}
	}
	rs[0].Target = "=malicious"
	if _, err := serializeScalars("txt", rs); err == nil {
		t.Fatal("target formula accepted")
	}
}

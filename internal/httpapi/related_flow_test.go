package httpapi

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
	"readyrec/internal/app"
	"readyrec/internal/source"
	"readyrec/internal/store"
)

type flow struct {
	t       *testing.T
	dir     string
	now     atomic.Int64
	db      *store.Store
	app     *app.Service
	handler http.Handler
	ops     map[string]operation
}

func newFlow(t *testing.T) *flow {
	t.Helper()
	f := &flow{t: t, dir: t.TempDir(), ops: map[string]operation{}}
	f.now.Store(time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC).UnixMicro())
	ops, err := contract("readyrec")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range ops {
		f.ops[op.name] = op
	}
	f.open()
	t.Cleanup(f.close)
	return f
}

func (f *flow) open() { f.openWithSources(nil) }
func (f *flow) openWithSources(registry *source.Registry) {
	var err error
	f.db, err = store.Open(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	f.app, err = app.New(f.t.Context(), f.db, app.Config{Sources: registry, Now: func() time.Time { return time.UnixMicro(f.now.Load()).UTC() }, FeedbackScenes: []string{"default"}, SubjectExport: true})
	if err != nil {
		f.t.Fatal(err)
	}
	f.handler, err = New(f.app, Tokens{"admin", "service", "ingest"})
	if err != nil {
		f.t.Fatal(err)
	}
}
func (f *flow) close() {
	f.app.Close()
	if err := f.db.Close(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *flow) raw(op, id, key, actor string, v any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(v)
	if v == nil {
		body = nil
	}
	endpoint := f.ops[op]
	method, path, _ := strings.Cut(endpoint.pattern, " ")
	path = strings.ReplaceAll(path, "{"+endpoint.idParam+"}", id)
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if actor != "" {
		req.Header.Set("Authorization", "Bearer "+actor)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}

func (f *flow) call(op, id, key string, v any, want int) object {
	f.t.Helper()
	route := f.ops[op]
	w := f.raw(op, id, key, route.role, v)
	if w.Code != want {
		f.t.Fatalf("%s %d want %d: %s", op, w.Code, want, w.Body)
	}
	var out object
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	if want < 300 {
		if err := route.response.Validate(out); err != nil {
			f.t.Fatalf("%s: %v\n%s", op, err, w.Body)
		}
	}
	return out
}

func (f *flow) upload(raw string, want int) string {
	f.t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("kind", "table"); err != nil {
		f.t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "items.csv")
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err = part.Write([]byte(raw)); err != nil {
		f.t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		f.t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/imports", &body)
	req.Header.Set("Authorization", "Bearer admin")
	req.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	if w.Code != want {
		f.t.Fatalf("upload got %d: %s", w.Code, w.Body)
	}
	if want != 201 {
		return ""
	}
	var out object
	if err = json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	if err = f.ops["importCatalog"].response.Validate(out); err != nil {
		f.t.Fatal(err)
	}
	return out["import_id"].(string)
}

func (f *flow) poll(op, id, state string) object {
	f.t.Helper()
	for i := 0; i < 500; i++ {
		job := f.call(op, id, "", nil, 200)
		switch job["status"] {
		case state:
			return job
		case "running", "pending", "staging", "committing":
			time.Sleep(5 * time.Millisecond)
		default:
			f.t.Fatalf("%s unexpected state %v", op, job)
		}
	}
	f.t.Fatalf("%s timeout", op)
	return nil
}

func related(t *testing.T, file string) string {
	b, err := os.ReadFile(filepath.Join("../../docs/reference/examples/related", file))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func (f *flow) build(raw, version, at string) object {
	f.t.Helper()
	imp := f.upload(raw, 201)
	p := strings.ReplaceAll(related(f.t, "dataset.json"), "imp_items", imp)
	p = strings.ReplaceAll(p, "01:00:00Z", at)
	key := "k-d" + version
	id := f.call("prepareDataset", "", key, json.RawMessage(p), 202)["dataset_id"].(string)
	if f.call("prepareDataset", "", key, json.RawMessage(p), 202)["dataset_id"] != id {
		f.t.Fatal("non-idempotent")
	}
	f.call("prepareDataset", "", key, json.RawMessage(strings.Replace(p, "12-22", "12-23", 1)), 409)
	d := f.poll("getDataset", id, "ready")
	if d["report"].(object)["exact"] != true {
		f.t.Fatal(d)
	}
	b := strings.ReplaceAll(related(f.t, "build.json"), "ds_items", id)
	build := f.call("createBuild", "", "k-b"+version, json.RawMessage(b), 202)
	return f.poll("getBuild", build["build_id"].(string), "ready")
}

func publishBody(b object, gen int) object {
	return object{"action": "publish", "confirmed_catalog_digest": b["report"].(object)["catalog_digest"], "build_id": b["build_id"], "expected_generation": gen}
}

func checkItems(t *testing.T, result object, want ...string) {
	t.Helper()
	var got []string
	for i, v := range result["items"].([]any) {
		item := v.(object)
		got = append(got, item["item_id"].(string))
		if item["rank"] != float64(i+1) {
			t.Fatal(item)
		}
		if item["item_id"] == "002" && item["reason"] != "TITLE_SIMILAR" || item["item_id"] == "003" && item["reason"] != "SAME_CATEGORY" {
			t.Fatal(item)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("want %v got %v", want, result)
	}
}

func (f *flow) download(format string) *bytes.Buffer {
	req := httptest.NewRequest("GET", "/v1/export?format="+format, nil)
	req.Header.Set("Authorization", "Bearer admin")
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	if w.Code != 200 {
		f.t.Fatalf("download %d %s", w.Code, w.Body)
	}
	return w.Body
}

func TestRelatedFlow(t *testing.T) {
	f := newFlow(t)
	if f.raw("getWorkspace", "", "", "", nil).Code != 401 || f.raw("getWorkspace", "", "", "service", nil).Code != 403 {
		t.Fatal("auth")
	}
	if f.call("getWorkspace", "", "", nil, 200)["live"].(object)["generation"] != float64(0) {
		t.Fatal("initial generation")
	}
	f.upload("id,id\na,b\n", 422)
	f.upload("id\n"+strings.Repeat("1\n", 10001), 413)
	raw := related(t, "items.csv")
	b1 := f.build(raw, "1", "01:00:00Z")
	if b1["report"].(object)["active_count"] != float64(4) {
		t.Fatal(b1)
	}
	id := b1["build_id"].(string)
	query := object{"seed_item_id": "001", "top_k": 3}
	preview := object{"build_id": id, "query": query}
	for i := 0; i < 2; i++ {
		if i == 1 {
			f.close()
			f.open()
		}
		p := f.call("previewBuild", "", "", preview, 200)
		if p["view"] != "candidate" {
			t.Fatal(p)
		}
		checkItems(t, p["result"].(object), "002", "003")
	}
	var n int
	if err := f.db.Read.QueryRow("SELECT COUNT(*) FROM decisions").Scan(&n); err != nil || n != 0 {
		t.Fatal("preview created a decision")
	}
	wrong := publishBody(b1, 0)
	wrong["confirmed_catalog_digest"] = strings.Repeat("f", 64)
	f.call("changeLive", "", "", wrong, 409)
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- f.raw("changeLive", "", "", "admin", publishBody(b1, 0)).Code }()
	}
	codes := []int{<-results, <-results}
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409}) {
		t.Fatal(codes)
	}
	live := f.call("recommend", "", "", query, 200)
	checkItems(t, live, "002", "003")
	f.feedback(live["request_id"].(string))
	f.call("setBlocked", "", "", object{"item_id": "002", "blocked": true, "expected_generation": 1}, 200)
	f.close()
	f.open()
	checkItems(t, f.call("recommend", "", "", query, 200), "003")
	checkItems(t, f.call("previewBuild", "", "", preview, 200)["result"].(object), "003")
	records, err := csv.NewReader(f.download("csv")).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if records[1][6] != "001" || records[1][7] != "003" {
		t.Fatal(records)
	}
	book, err := excelize.OpenReader(f.download("xlsx"))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if key, err := book.GetCellValue("推荐结果", "G2"); err != nil || key != "001" {
		t.Fatal(key, err)
	}
	spec := object{"build_id": id, "expected_generation": 2, "mode": "append", "by": "item", "business_date": "2026-12-15", "scene": "default", "top_k": 3, "sink_id": "local"}
	delivery := f.call("createDelivery", "", "ship", spec, 202)["delivery_id"].(string)
	f.poll("getDelivery", delivery, "committed")
	if _, err = os.Stat(filepath.Join(f.dir, "outbox", delivery, "_SUCCESS")); err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(raw, "海边露营,户外,是", "海边露营,户外,否", 1) + "006,家常烘焙面包,美食,是,g6\n007,家常食谱,美食,是,g7\n"
	b2 := f.build(next, "2", "01:30:00Z")
	f.call("changeLive", "", "", publishBody(b2, 2), 200)
	l := f.call("changeLive", "", "", object{"action": "rollback", "expected_generation": 3}, 200)
	if l["active_id"] != id || l["catalog_id"] != b2["build_id"] || l["previous_id"] != nil || l["generation"] != float64(4) {
		t.Fatal(l)
	}
	checkItems(t, f.call("recommend", "", "", query, 200))
	f.call("changeLive", "", "", object{"action": "rollback", "expected_generation": 4}, 409)
	f.call("changeLive", "", "", publishBody(b2, 4), 409)
	f.call("changeLive", "", "", object{"action": "disable", "expected_generation": 4}, 200)
	f.call("recommend", "", "", query, 503)
	f.call("changeLive", "", "", object{"action": "resume", "expected_generation": 5}, 200)
	f.now.Add((10 * 24 * time.Hour).Microseconds())
	f.call("recommend", "", "", query, 503)
}

func (f *flow) feedback(id string) {
	t := f.t
	f.now.Add((time.Minute).Microseconds())
	ev := func(action string, second int) object {
		return object{"event_id": fmt.Sprintf("e%d", second), "item_id": "002", "action": action, "position": 2, "event_time": fmt.Sprintf("2026-12-15T02:00:%02dZ", second)}
	}
	body := object{"request_id": id, "session_id": "session-1", "events": []object{ev("click", 3), ev("play", 4)}}
	f.call("ingestFeedback", "", "", body, 200)
	body["events"] = []object{ev("impression", 1)}
	f.call("ingestFeedback", "", "", body, 200)
	body["events"] = []object{ev("impression", 1), ev("click", 3), ev("play", 4)}
	if dup := f.call("ingestFeedback", "", "", body, 200)["duplicates"]; dup != float64(3) {
		t.Fatal(dup)
	}
	body["events"] = []object{ev("complete", 6), ev("impression", 7)}
	f.call("ingestFeedback", "", "", body, 409)
	stats := f.call("getWorkspace", "", "", nil, 200)["feedback_summary"].([]any)[0].(object)
	if stats["impressions"] != float64(1) || stats["clicked_impressions"] != float64(1) || stats["completed_impressions"] != float64(0) || stats["unmatched"] != float64(0) {
		t.Fatal(stats)
	}
}

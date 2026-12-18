package graph

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
	"readyrec/internal/studio/trainer"
)

// Round-trip the public HTTP contract with a bounded local Hive fixture.
// Never instantiate a gateway or use the workstation's site configuration.
func TestSparkDraftIsolation(t *testing.T) {
	ctx := t.Context()
	st, err := core.Open(filepath.Join(t.TempDir(), "drafts"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := service{ctx: ctx, st: st, reason: "offline"}
	m := http.NewServeMux()
	data.Register(m, st, "")
	s.registerDrafts(m)
	m.HandleFunc("POST "+route+"/plans", s.plan)
	m.HandleFunc("POST "+route+"/runs", s.submit)
	call := func(project, path string, body any, code int, out any) string {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		b, e := json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
		w := httptest.NewRecorder()
		m.ServeHTTP(w, httptest.NewRequest(method, "/v3/projects/"+project+"/"+path, bytes.NewReader(b)))
		if w.Code != code {
			t.Fatalf("%s %s returned %d %.256s", method, path, w.Code, w.Body.String())
		}
		if out != nil {
			if e = json.Unmarshal(w.Body.Bytes(), out); e != nil {
				t.Fatal(e)
			}
		}
		return w.Body.String()
	}
	var raw []byte
	var rows [][]string
	for i := 0; i < 20; i++ {
		row := []string{strconv.Itoa(i), strconv.Itoa(i % 2)}
		for _, value := range row {
			raw = binary.BigEndian.AppendUint32(raw, uint32(len(value)))
			raw = append(raw, value...)
		}
		rows = append(rows, row)
	}
	stop := data.RegisterHiveAuthorizer(st, func(context.Context, string, data.HiveTable, []string) error { return nil })
	defer stop()
	source := data.HiveTable{Database: "db", Table: "private_training_table", Path: "readyrec-hive/s_0123456789abcdef0123456789abcdef/0", Digest: hash(raw), Grant: strings.Repeat("a", 64)}
	snap, err := data.PublishHive(ctx, st, "p", "", []data.HiveProjection{{Name: "events", Columns: []string{"x", "label"}, Rows: rows, Hive: source}})
	if err != nil {
		t.Fatal(err)
	}
	var v data.FeatureVersion
	call("p", "feature-versions", data.Recipe{Name: "test-features", SnapshotID: snap.ID, LabelKind: "binary", Label: "label", Threshold: 1, Nodes: []data.Node{{Name: "value", Op: "number", Column: "x"}}}, 201, &v)
	q := Request{Rows: v.Rows, Executors: 1, Cores: 1, Memory: 1024, Config: trainer.Config{Name: "classifier", VersionName: "v1", Algorithm: "mlp", FeatureVersion: v.ID, Params: trainer.Params{Timeout: 300, Epochs: 5, LearningRate: .1, PositiveWeight: 1, Threshold: .5, Loss: "bce"}}}
	const path = "spark/graph/drafts"
	var saved draft
	body := call("p", path, q, 201, &saved)
	want := q
	want.Config.Params.Hidden = []int{32, 16}
	if saved.ID == "" || saved.Created.IsZero() || !saved.Hive || saved.FeatureName != v.Name || saved.Signature != v.Signature || !reflect.DeepEqual(saved.Request, want) {
		t.Fatal("invalid draft", saved)
	}
	for _, blocked := range []string{"digest", "site", "expires", "operators", "private_training_table", source.Path, source.Grant} {
		if strings.Contains(body, blocked) {
			t.Fatal("draft exposed", blocked)
		}
	}
	var items struct {
		Items []draft `json:"items"`
	}
	call("other", path, nil, 200, &items)
	if len(items.Items) != 0 {
		t.Fatal("cross-project read")
	}
	call("other", path, q, 422, nil)
	call("p", "spark/graph/plans", q, 503, nil)
	s.reason = ""
	call("p", "spark/graph/runs", map[string]string{"plan_id": saved.ID, "digest": ""}, 409, nil)
	for _, change := range []func(*Request){
		func(q *Request) { q.Rows = 100000 },
		func(q *Request) { q.Config.FeatureVersion = "missing" },
		func(q *Request) { q.Config.Params.Hidden = []int{0} },
		func(q *Request) { q.Memory = 8192 },
		func(q *Request) { q.Config.Params.Loss = "mse" },
	} {
		bad := q
		change(&bad)
		call("p", path, bad, 422, nil)
	}
	// No accidental plan creation, version reservation or submission.
	var count int
	if err = st.DB.QueryRow("SELECT COUNT(*) FROM resources WHERE kind IN ('spark_graph','spark_plan','spark_version')").Scan(&count); err != nil || count != 0 {
		t.Fatal(err, count)
	}
	var plan Plan
	call("p", "spark/graph/plans", saved.Request, 201, &plan)
	if !reflect.DeepEqual(plan.Request, saved.Request) || plan.Signature != saved.Signature || plan.Digest != plan.sealed() {
		t.Fatal("draft and plan disagree")
	}
	stop()
	call("p", path, q, 422, nil)
	call("p", "spark/graph/plans", saved.Request, 422, nil)
	call("p", path, nil, 200, &items)
	if len(items.Items) != 1 || !reflect.DeepEqual(items.Items[0], saved) {
		t.Fatal("invalid write changed draft")
	}
}

func TestNoHistoricalDraftRoutes(t *testing.T) {
	s := service{st: &core.Store{HistoryOnly: true}}
	m := http.NewServeMux()
	s.registerDrafts(m)
	for _, method := range []string{"GET", "POST"} {
		w := httptest.NewRecorder()
		m.ServeHTTP(w, httptest.NewRequest(method, "/v3/projects/p/spark/graph/drafts", nil))
		if w.Code != 404 {
			t.Fatal("historical draft endpoint enabled")
		}
	}
}

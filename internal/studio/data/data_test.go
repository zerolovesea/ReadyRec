package data

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"readyrec/internal/studio/core"
)

func testService(t *testing.T, archive string) (*core.Store, *http.ServeMux) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	db, e := core.Open(root)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	mux := http.NewServeMux()
	Register(mux, db, archive)
	return db, mux
}
func post(t *testing.T, h http.Handler, path string, v any, want int, dst any) {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("POST", "/v3/projects/p/"+path, bytes.NewReader(b))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s returned %d: %.300s", path, w.Code, w.Body.String())
	}
	if dst != nil {
		if e := json.Unmarshal(w.Body.Bytes(), dst); e != nil {
			t.Fatal(e)
		}
	}
}
func TestPublic(t *testing.T) {
	archive := filepath.Join("..", "..", "..", ".rr-private", "ml-100k.zip")
	if _, err := os.Stat(archive); os.IsNotExist(err) {
		t.Skip("supply verified ml-100k.zip to run public integration")
	}
	db, h := testService(t, archive)
	var snap Snapshot
	post(t, h, "connections", map[string]string{"driver": "movielens"}, 201, &snap)
	var view preview
	post(t, h, "previews", Flow{snap.ID, snap.Base, snap.Joins}, 200, &view)
	if view.Total != 100000 || len(view.Checks) != 2 || view.Checks[1].Matched != 100000 || len(view.Rows) != 50 {
		t.Fatal(view.Total, view.Checks)
	}
	recipe := Recipe{Name: "recent", SnapshotID: snap.ID, User: "user_id", Time: "timestamp", Item: "movie_id", Group: "genre", Label: "rating", LabelKind: "binary", Threshold: 4, Nodes: []Node{{Name: "recent", Days: 7, Op: "count"}, {Name: "mean", Days: 7, Op: "mean", Column: "rating"}, {Name: "genre", Op: "hash", Column: "genre"}}}
	var version FeatureVersion
	post(t, h, "feature-versions", recipe, 201, &version)
	data, e := Load(t.Context(), db, "p", version.ID)
	if e != nil {
		t.Fatal(e)
	}
	users := map[string]bool{}
	items := map[string]bool{}
	for _, r := range data.Rows {
		users[r.User] = true
		items[r.Item] = true
	}
	if len(users) != 943 || len(items) != 1682 || len(data.Rows) != 100000 || !version.Recommendation {
		t.Fatal(len(users), len(items), len(data.Rows))
	}
	// The same signed public input drives a parameterized SQL expression.
	// Counts above are computed by the prior point-in-time window node.
	recipe.Name = "public-sql"
	recipe.Nodes = append(recipe.Nodes, Node{Name: "scaled", Op: "sql", Column: "recent", FromFeature: true, Expression: "SELECT input.x * :factor FROM input", Parameters: map[string]*float64{"factor": param(0.5)}})
	var preview featureSummary
	post(t, h, "feature-previews", recipe, 200, &preview)
	if preview.Rows != 100000 || len(preview.Plans) != 1 || preview.Plans[0].Rows != 100000 {
		t.Fatal(preview.Rows, preview.Plans)
	}
	for _, row := range preview.Values {
		if row[3] != row[0]*0.5 {
			t.Fatal(row)
		}
	}
	t.Logf("verified ml-100k: %d rows, %d pseudonyms, %d movies", len(data.Rows), len(users), len(items))
}
func TestAsOfAndLabels(t *testing.T) {
	m := matrix{[]string{"user", "time", "known", "rating"}, [][]string{{"a", "1", "1", "5"}, {"a", "2", "8", "4"}, {"b", "2", "2", "3"}, {"a", "4", "4", "1"}, {"a", "4", "4", "4"}, {"a", "8", "8", "5"}, {"a", "86401", "86401", "5"}, {"a", "86402", "86402", "5"}}}
	r := Recipe{Name: "recent", User: "user", Time: "time", Available: "known", Label: "rating", LabelKind: "binary", Threshold: 4, Nodes: []Node{{Name: "count", Days: 1, Op: "count"}, {Name: "mean", Days: 1, Op: "mean", Column: "rating"}}}
	d, e := transform(t.Context(), m, Snapshot{}, r)
	if e != nil {
		t.Fatal(e)
	}
	for i, v := range []float64{0, 1, 0, 1, 1, 4, 5, 5} {
		if d.Rows[i].X[0] != v {
			t.Fatal(i, d.Rows[i].X)
		}
	}
	if d.Rows[3].X[1] != 5 || d.Rows[5].X[1] != 3.5 {
		t.Fatal(d.Rows)
	}
	r.Nodes[1].Op = "number"
	if _, e = transform(t.Context(), m, Snapshot{}, r); e == nil {
		t.Fatal("label leakage accepted")
	}
}
func TestUploadAndImmutability(t *testing.T) {
	db, h := testService(t, "")
	upload := func(parent, content string) plan {
		var b bytes.Buffer
		form := multipart.NewWriter(&b)
		form.WriteField("parent_id", parent)
		form.WriteField("table", "events")
		form.WriteField("mode", "merge")
		form.WriteField("key", "id")
		f, _ := form.CreateFormFile("file", "events.csv")
		f.Write([]byte(content))
		form.Close()
		req := httptest.NewRequest("POST", "/v3/projects/p/uploads", &b)
		req.Header.Set("Content-Type", form.FormDataContentType())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 201 {
			t.Fatal(w.Body.String())
		}
		var out plan
		if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	confirm := func(p plan, want int) {
		post(t, h, "snapshots", map[string]string{"plan_id": p.ID, "digest": p.Digest}, want, nil)
	}
	a := upload("", "id,x,y\n001,1,0\n002,2,1\n003,3,1\n")
	confirm(a, 201)
	confirm(a, 200)
	b := upload(a.Snapshot.ID, "id,x,y\n002,9,1\n004,4,0\n")
	c := upload(a.Snapshot.ID, "id,x,y\n003,8,1\n")
	if b.Delta.Inserted != 1 || b.Delta.Changed != 1 || b.Delta.Kept != 2 {
		t.Fatal(b)
	}
	confirm(b, 201)
	confirm(c, 409)
	r := Recipe{Name: "v1", SnapshotID: a.Snapshot.ID, LabelKind: "binary", Threshold: 1, Label: "y", User: "id", Nodes: []Node{{Name: "x", Column: "x", Op: "number"}}}
	var first, second FeatureVersion
	post(t, h, "feature-versions", r, 201, &first)
	r.SnapshotID = b.Snapshot.ID
	post(t, h, "feature-versions", r, 409, nil)
	r.Name = "v2"
	post(t, h, "feature-versions", r, 201, &second)
	if first.Signature != second.Signature {
		t.Fatal("signature changed across updates")
	}
	d, err := Load(t.Context(), db, "p", first.ID)
	if err != nil || len(d.Rows) != 3 || d.Rows[0].User != "001" || d.Rows[1].X[0] != 2 {
		t.Fatal(d, err)
	}
	if _, err = Load(t.Context(), db, "q", first.ID); err == nil {
		t.Fatal("cross-project read")
	}
}
func TestJoinValidationAndMerge(t *testing.T) {
	db, _ := testService(t, "")
	m := matrix{[]string{"id"}, [][]string{{"1"}, {"1"}}}
	table, _ := seal(t.Context(), db, "p", "events", "file", m)
	dim := table
	dim.Name = "dim"
	snap := Snapshot{ID: "s", Tables: []Table{table, dim}, Base: "events"}
	f := Flow{"s", "events", []Join{{"events", "dim", "id", "id", "left"}}}
	if _, _, err := assemble(t.Context(), db, "p", snap, f); err == nil {
		t.Fatal("duplicate dimension")
	}
	f.Joins[0].Right = "events"
	if _, _, err := assemble(t.Context(), db, "p", snap, f); err == nil {
		t.Fatal("cycle")
	}
	merged, _, err := mergeRows(matrix{}, m, "append", "id", "")
	if err != nil || len(merged.Rows) != 1 {
		t.Fatal(merged, err)
	}
}
func TestFileReaders(t *testing.T) {
	m, err := decodeFile(context.Background(), []byte("id\tfoo\n001\tx"), ".txt", "tab")
	if err != nil || !slices.Equal(m.Rows[0], []string{"001", "x"}) {
		t.Fatal(m, err)
	}
	f := excelize.NewFile()
	defer f.Close()
	f.SetCellStr("Sheet1", "A1", "id")
	f.SetCellStr("Sheet1", "A2", "001")
	b, _ := f.WriteToBuffer()
	m, err = decodeFile(t.Context(), b.Bytes(), ".xlsx", "")
	if err != nil || m.Rows[0][0] != "001" {
		t.Fatal(m, err)
	}
	f.SetCellFormula("Sheet1", "A2", "=1+1")
	b, _ = f.WriteToBuffer()
	if _, err = decodeFile(t.Context(), b.Bytes(), ".xlsx", ""); err == nil {
		t.Fatal("formula accepted")
	}
}

func TestComposedFeaturesAndFoldBoundaries(t *testing.T) {
	m := matrix{Columns: []string{"user", "stamp", "known", "amount", "text", "weight"}}
	for i := range 20 {
		stamp := strconv.Itoa(i + 1)
		known := stamp
		if i == 3 {
			known = "18"
		}
		m.Rows = append(m.Rows, []string{"001", stamp, known, stamp, "", "0.5"})
	}
	r := Recipe{Name: "composed", User: "user", Time: "stamp", Available: "known", Weight: "weight", LabelKind: "none", TrainPercent: 60, ValidPercent: 20, Nodes: []Node{
		{Name: "raw", Op: "number", Column: "amount"},
		{Name: "bands", Op: "bucket", Column: "raw", FromFeature: true, Width: 3},
		{Name: "missing", Op: "missing", Column: "text"},
		{Name: "prior", Op: "sum", Column: "bands", FromFeature: true, Days: 2},
		{Name: "scaled", Op: "log", Column: "prior", FromFeature: true},
		{Name: "cross", Op: "cross", Column: "missing", FromFeature: true, Other: "raw", OtherFeature: true},
	}}
	d, e := transform(t.Context(), m, Snapshot{}, r)
	if e != nil {
		t.Fatal(e)
	}
	if len(d.Rows) != 19 || d.Rows[11].Split != "valid" || d.Rows[15].Split != "test" {
		t.Fatal(summarize(d).Counts)
	}
	// The fourth value arrives after the training boundary. At time=6 only
	// known predecessor buckets for values 1,2,3,5 are available.
	six := d.Rows[4]
	if six.Time != 6e6 || six.Weight != .5 || !slices.Equal(six.X[:4], []float64{6, 2, 1, 2}) || six.X[4] != math.Log1p(2) {
		t.Fatal(six)
	}
	r.Nodes[1].Column = "prior"
	if _, err := transform(t.Context(), m, Snapshot{}, r); err == nil {
		t.Fatal("cycle accepted")
	}
	r.TrainPercent = 90
	if _, err := transform(t.Context(), m, Snapshot{}, r); err == nil || !strings.Contains(err.Error(), "分区") {
		t.Fatal(err)
	}
}

func TestDraftRevisionAndSnapshotIntegrity(t *testing.T) {
	db, h := testService(t, "")
	table, e := seal(t.Context(), db, "p", "visits", "file", matrix{[]string{"id"}, [][]string{{"001"}}})
	if e != nil {
		t.Fatal(e)
	}
	snap := Snapshot{ID: "snap_a", Tables: []Table{table}, Base: table.Name, Joins: []Join{}}
	if e = db.Create(t.Context(), "p", "snapshot", snap.ID, snap); e != nil {
		t.Fatal(e)
	}
	patch := func(v draft, status int) {
		b, _ := json.Marshal(v)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("PATCH", "/v3/projects/p/flows/data-snap_a/draft", bytes.NewReader(b)))
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	v := draft{Flow: &Flow{snap.ID, snap.Base, snap.Joins}}
	patch(v, 200)
	patch(v, 409)
	v.Revision = 1
	v.Flow.SnapshotID = "another"
	patch(v, 422)
	var persisted draft
	if err := db.Get(t.Context(), "p", "flow_draft", "data-snap_a", &persisted); err != nil || persisted.Revision != 1 {
		t.Fatal(err, persisted)
	}
	if _, _, err := Relation(t.Context(), db, "p", snap.ID, "not_present"); err == nil {
		t.Fatal("out of scope table")
	}
	if _, _, err := Relation(t.Context(), db, "p", snap.ID, ""); err != nil {
		t.Fatal(err)
	}
	if e = os.WriteFile(filepath.Join(db.Dir("p"), "relation-"+table.Digest+".json"), []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, err := Relation(t.Context(), db, "p", snap.ID, table.Name); err == nil {
		t.Fatal("bad manifest accepted")
	}
}

func TestResumableUpload(t *testing.T) {
	db, h := testService(t, "")
	b := []byte("id,value\n" + strings.Repeat("001,abcdefghijklm\n", 60000))
	decl := declaration{Table: "signals", Extension: ".csv", Mode: "replace", Length: len(b), SHA: digest(b), Parts: []string{digest(b[:partSize]), digest(b[partSize:])}}
	declare := func() []int {
		raw, _ := json.Marshal(decl)
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v3/projects/p/uploads", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(w, req)
		if w.Code != 201 {
			t.Fatal(w.Code, w.Body.String())
		}
		var d struct {
			Missing []int  `json:"missing"`
			ID      string `json:"upload_id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil || d.ID != decl.id() {
			t.Fatal(err, d)
		}
		return d.Missing
	}
	part := func(n int, content []byte, want int) {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		f, _ := form.CreateFormFile("part", "part")
		f.Write(content)
		form.Close()
		req := httptest.NewRequest("PUT", "/v3/projects/p/uploads/"+decl.id()+"/parts/"+strconv.Itoa(n), &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if !slices.Equal(declare(), []int{0, 1}) {
		t.Fatal("incorrect declarations")
	}
	part(0, b[:partSize], 200)
	part(1, bytes.Repeat([]byte("a"), len(b)-partSize), 422)
	end := "uploads/" + decl.id() + "/complete"
	post(t, h, end, nil, 422, nil)
	if !slices.Equal(declare(), []int{1}) {
		t.Fatal("resume failed")
	}
	part(1, b[partSize:], 200)
	var next plan
	post(t, h, end, nil, 201, &next)
	if next.Snapshot.Tables[0].Rows != 60000 {
		t.Fatal(next)
	}
	var current []Snapshot
	if e := db.List(t.Context(), "p", "snapshot", &current); e != nil || len(current) > 0 {
		t.Fatal("completion activated an unconfirmed snapshot")
	}
	post(t, h, "snapshots", map[string]string{"plan_id": next.ID, "digest": next.Digest}, 201, nil)
	// The declaration must bind independent import even across retries.
	decl.Parent = next.Snapshot.ID
	decl.Table = "other"
	linkedID := decl.id()
	decl.Independent = true
	if linkedID == decl.id() || !slices.Equal(declare(), []int{0, 1}) {
		t.Fatal("different import modes reused a session")
	}
	part(0, b[:partSize], 200)
	part(1, b[partSize:], 200)
	var independent plan
	post(t, h, "uploads/"+decl.id()+"/complete", nil, 201, &independent)
	if s := independent.Snapshot; s.ParentID != decl.Parent || s.Base != decl.Table || len(s.Tables) != 1 || s.Tables[0].Rows != 60000 {
		t.Fatal("independent option lost at completion")
	}
}

func TestChainedJoinDoesNotResurrectUnmatchedDimension(t *testing.T) {
	db, _ := testService(t, "")
	snap := Snapshot{Base: "events"}
	for _, name := range []string{"events", "users", "regions"} {
		rows := [][]string{{"1"}, {"2"}}
		if name == "users" {
			rows = rows[:1]
		}
		table, err := seal(t.Context(), db, "p", name, "file", matrix{[]string{"id"}, rows})
		if err != nil {
			t.Fatal(err)
		}
		snap.Tables = append(snap.Tables, table)
	}
	flow := Flow{Base: snap.Base, Joins: []Join{{"events", "users", "id", "id", "left"}, {"users", "regions", "id", "id", "inner"}}}
	m, checks, err := assemble(t.Context(), db, "p", snap, flow)
	if err != nil || len(m.Rows) != 1 || m.Rows[0][0] != "1" || checks[1].NullKeys != 1 {
		t.Fatal(err, m, checks)
	}
}

func TestRegistryGrantRevocationAndIsolation(t *testing.T) {
	db, routes := testService(t, "")
	root := t.TempDir()
	config := filepath.Join(root, "sources.yml")
	credentials := filepath.Join(root, "source.json")
	if err := os.WriteFile(credentials, []byte(`{"dsn":"private-dsn-not-for-export"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`sources:
  warehouse:
    driver: postgres
    connection_ref: studio_test
    relations:
      scores:
        view: public.scores
        columns: [user_id, score]
`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RR_SOURCE_STUDIO_TEST_FILE", credentials)
	t.Setenv("RR_STUDIO_SOURCES", config)
	w := httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("GET", "/v3/projects/p/connections", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "warehouse") || strings.Contains(w.Body.String(), "private-dsn") || strings.Contains(w.Body.String(), "public.scores") {
		t.Fatal(w.Code, w.Body.String())
	}
	post(t, routes, "snapshots/plan", map[string]any{"source_id": "warehouse", "table": "scores", "relation": "scores", "columns": []string{"secret"}}, 422, nil)

	// Seal an authorized matrix locally; this test never opens a DB connection.
	m := matrix{[]string{"user_id", "score"}, [][]string{{"001", "1"}}}
	g := projection{Source: "warehouse", Relation: "scores"}
	if _, _, err := g.resolve(t.Context(), m.Columns); err != nil {
		t.Fatal(err)
	}
	table, err := seal(t.Context(), db, "p", "scores", "projection", m)
	if err != nil {
		t.Fatal(err)
	}
	table.Grant = &g
	snap := Snapshot{ID: "snap_grant", Base: "scores", Tables: []Table{table}}
	if err = db.Create(t.Context(), "p", "snapshot", snap.ID, snap); err != nil {
		t.Fatal(err)
	}
	if _, rows, e := Relation(t.Context(), db, "p", snap.ID, ""); e != nil || rows[0][0] != "001" {
		t.Fatal(e, rows)
	}
	if _, _, e := Relation(t.Context(), db, "other", snap.ID, "scores"); e == nil {
		t.Fatal("cross-project access")
	}
	var v FeatureVersion
	recipe := Recipe{Name: "registered", SnapshotID: snap.ID, LabelKind: "none", Nodes: []Node{{Name: "double", Op: "sql", Column: "score", Expression: "x * 2"}}}
	post(t, routes, "feature-versions", recipe, 201, &v)
	if d, e := Load(t.Context(), db, "p", v.ID); e != nil || d.Rows[0].X[0] != 2 {
		t.Fatal(e, d)
	}
	var users plan
	fileUpload(t, routes, []byte("user_id,city\n001,杭州\n"), "users.csv", "", snap.ID, "replace", 201, &users)
	post(t, routes, "snapshots", map[string]string{"plan_id": users.ID, "digest": users.Digest}, 201, nil)
	selection := composeRequest{users.Snapshot.ID, []tableRef{{users.Snapshot.ID, "users"}, {snap.ID, "scores"}}}
	var selected Snapshot
	post(t, routes, "snapshots/compose", selection, 201, &selected)
	if len(selected.Tables) != 2 || selected.Tables[1].Grant == nil || *selected.Tables[1].Grant != g {
		t.Fatal("composition lost the original registry grant")
	}
	t.Setenv("RR_STUDIO_SOURCES", "")
	selection.Parent = selected.ID
	post(t, routes, "snapshots/compose", selection, 422, nil)
	// Revocation blocks updating the original table, but a new file under
	// the same name can still become a separate source in this project.
	fields := map[string]string{"parent_id": selected.ID, "table": "scores", "mode": "replace"}
	data := []byte("user_id,score\n002,3\n")
	uploadForm(t, routes, data, "scores.csv", fields, 422, nil)
	fields["independent"] = "true"
	var replacement plan
	uploadForm(t, routes, data, "scores.csv", fields, 201, &replacement)
	if len(replacement.Snapshot.Tables) != 1 || replacement.Snapshot.Tables[0].Grant != nil || replacement.Delta.Removed != 0 {
		t.Fatal("independent plan inherited a revoked projection")
	}
	post(t, routes, "snapshots", map[string]string{"plan_id": replacement.ID, "digest": replacement.Digest}, 201, nil)
	if _, e := Load(t.Context(), db, "p", v.ID); e == nil {
		t.Fatal("revoked grant allowed SQL replay")
	}
	if _, _, e := Relation(t.Context(), db, "p", snap.ID, "scores"); e == nil {
		t.Fatal("revoked grant still accessible")
	}
}

func TestCompoundUpdate(t *testing.T) {
	old := matrix{Columns: []string{"id", "day", "value"}, Rows: [][]string{{"001", "1", "a"}, {"001", "2", "b"}, {"1", "2", "c"}}}
	in := matrix{Columns: old.Columns, Rows: [][]string{{"001", "2", "updated"}, {"1", "3", "new"}}}
	got, d, err := mergeRows(old, in, "merge", "id", "day")
	if err != nil || d.Inserted != 1 || d.Changed != 1 || d.Kept != 2 || got.Rows[1][2] != "updated" || got.Rows[2][2] != "c" || old.Rows[1][2] != "b" {
		t.Fatal(got, d, err)
	}
	for _, bad := range []string{"id", "", "missing"} {
		if _, _, err := mergeRows(old, in, "merge", "id", bad); err == nil {
			t.Fatal(bad)
		}
	}
	in.Rows[0][1] = ""
	if _, _, err := mergeRows(old, in, "merge", "id", "day"); err == nil {
		t.Fatal("empty second key")
	}
}

func TestPatchLabelsAfterScoring(t *testing.T) {
	old := matrix{Columns: []string{"id", "day", "amount", "label"}, Rows: [][]string{{"001", "1", "5", "1"}}}
	today := matrix{Columns: []string{"day", "id", "amount"}, Rows: [][]string{{"1", "001", "4"}, {"2", "001", "8"}}}
	if _, _, err := mergeRows(old, today, "merge", "id", "day"); err == nil {
		t.Fatal("implicit missing column")
	}
	next, d, err := mergeRows(old, today, "patch", "id", "day")
	if err != nil || d.Changed != 1 || d.Inserted != 1 || len(d.Dropped) != 0 || len(d.Omitted) != 1 || d.Omitted[0] != "label" || next.Rows[1][3] != "" || next.Rows[0][3] != "1" {
		t.Fatal(next, d, err)
	}
	labels := matrix{Columns: []string{"id", "day", "label"}, Rows: [][]string{{"001", "2", "0"}}}
	after, d, err := mergeRows(next, labels, "patch", "id", "day")
	if err != nil || d.Changed != 1 || d.Inserted != 0 || after.Rows[1][3] != "0" || after.Rows[1][2] != "8" || next.Rows[1][3] != "" {
		t.Fatal(after, d, err)
	}
	labels.Columns[2] = "unknown"
	if _, _, err := mergeRows(next, labels, "patch", "id", "day"); err == nil {
		t.Fatal("silently added a new column")
	}
	labels.Columns = []string{"id", "amount", "label"}
	if _, _, err := mergeRows(next, labels, "patch", "id", "day"); err == nil {
		t.Fatal("missing part of key")
	}
}

func TestPredictionBindings(t *testing.T) {
	training := Snapshot{
		Base: "events",
		Tables: []Table{
			{Name: "events", Columns: []string{"id", "y", "unused"}, Kinds: []string{"text", "number", "text"}},
			{Name: "members", Columns: []string{"id", "x"}, Kinds: []string{"text", "number"}},
		},
		Joins: []Join{{Left: "events", Right: "members", Key: "id", Foreign: "id", Kind: "left"}},
	}
	recipe := Recipe{User: "id", Label: "y", Nodes: []Node{{Column: "x", Op: "number"}}}
	next := training
	next.Tables = []Table{{Name: "events", Columns: []string{"id"}, Kinds: []string{"text"}}, training.Tables[1]}
	if err := checkProjection(training, next, recipe); err != nil {
		t.Fatal("unused fields or labels blocked prediction", err)
	}
	next.Tables[0] = Table{Name: "events", Columns: []string{"id", "x"}, Kinds: []string{"text", "number"}}
	if checkProjection(training, next, recipe) == nil {
		t.Fatal("silent rebinding of members.x to events.x")
	}
	next.Tables[0] = Table{Name: "events", Columns: []string{"id"}, Kinds: []string{"number"}}
	next.Tables[1] = Table{Name: "members", Columns: []string{"id", "x"}, Kinds: []string{"number", "number"}}
	if checkProjection(training, next, recipe) == nil {
		t.Fatal("join identity changed")
	}
}

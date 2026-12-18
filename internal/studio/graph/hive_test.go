package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

const policyFixture = `{"sources":[
{"database":"shop","prefix":"*","projects":["p"],"columns":["sku","day"],"preview":true,"materialize":true,"train":true},
{"database":"shop","prefix":"blocked_","columns":["sku"]},
{"database":"shop","prefix":"view_","columns":["sku"],"preview":true}]}`

func TestCatalogScopeAndProjection(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".rr-private", 0700); err != nil {
		t.Fatal(err)
	}
	const file = ".rr-private/hive-sources.json"
	write := func(body string) {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(policyFixture)
	st, err := core.Open(filepath.Join(t.TempDir(), "studio"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &service{st: st, g: gateway{site: testSite}}
	defer data.RegisterHiveAuthorizer(st, s.verifyGrant)()
	calls := 0
	h := &hiveAPI{s, func(ctx context.Context, q, dst any, end bool) error {
		calls++
		raw, _ := json.Marshal(q)
		var v struct {
			Op string `json:"op"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		switch v.Op {
		case "list":
			return json.Unmarshal([]byte(`{"items":["orders"]}`), dst)
		case "describe":
			return json.Unmarshal([]byte(`{"columns":[{"name":"sku","type":"string","selectable":true}],"partitions":[]}`), dst)
		case "preview":
			return json.Unmarshal([]byte(`{"columns":["sku"],"rows":[["42"]],"bytes":2}`), dst)
		case "freeze":
			if !end || strings.Contains(string(raw), "local_alias") {
				t.Fatal("bad batch")
			}
			return json.Unmarshal([]byte(fmt.Sprintf(`{"tables":[{"rows":[["42"]],"digest":"%s"}]}`, hash([]byte("\x00\x00\x00\x0242")))), dst)
		default:
			t.Fatal("bad operation")
		}
		return nil
	}}
	post := func(f http.HandlerFunc, project, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.SetPathValue("project_id", project)
		f(w, r)
		if w.Code != status {
			t.Fatalf("want %d received %d: %s", status, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	post(h.catalog, "p", `{"database":"shop"}`, 200)
	post(h.catalog, "p", `{"database":"shop","table":"orders"}`, 200)
	const q = `{"database":"shop","table":"orders","partition":{"day":"2011-12-09"},"columns":["sku"]}`
	post(h.preview, "p", q, 200)
	post(h.preview, "other", q, 403)
	for _, bad := range []string{
		strings.Replace(q, "sku", "secret", 1), strings.Replace(q, "orders", "blocked_payments", 1),
		strings.Replace(q, "2011-12-09", "x' OR true", 1), strings.Replace(q, "shop", "elsewhere", 1),
		strings.Replace(q, "orders", "orders; drop", 1), strings.Replace(q, `"sku"`, `"sku","SKU"`, 1),
	} {
		post(h.preview, "p", bad, 403)
	}
	post(h.preview, "p", `{"sql":"select 1"}`, 422)
	batch := `{"parent_id":"","tables":[{"name":"local_alias",` + q[1:] + `]}`
	post(h.materialize, "p", strings.Replace(batch, "orders", "view_items", 1), 403)
	if calls != 3 {
		t.Fatal("denied selection reached gateway")
	}
	raw := post(h.materialize, "p", batch, 201)
	if strings.Contains(raw, "readyrec-hive/") || strings.Contains(raw, `"grant"`) {
		t.Fatal("private binding exposed")
	}
	var snap data.Snapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		t.Fatal(err)
	}
	var private data.Snapshot
	if err := st.Get(t.Context(), "p", "snapshot", snap.ID, &private); err != nil {
		t.Fatal(err)
	}
	src := private.Tables[0]
	if s.verifyGrant(t.Context(), "p", *src.Hive, src.Columns) != nil || s.verifyGrant(t.Context(), "p", *src.Hive, []string{"day"}) == nil {
		t.Fatal("column binding")
	}
	v := data.FeatureVersion{ID: "version", Hive: true, SnapshotID: snap.ID}
	if err := st.Create(t.Context(), "p", "feature_version", v.ID, v); err != nil {
		t.Fatal(err)
	}
	j := Job{Preview: [][]string{{"42"}}, Receipt: &Receipt{}}
	j.Plan.Hive = true
	j.Plan.Config.FeatureVersion = v.ID
	if s.visible(t.Context(), "p", j).Receipt == nil {
		t.Fatal("current grant denied")
	}
	write(strings.ReplaceAll(policyFixture, `"train":true`, `"train":false`))
	if got := s.visible(t.Context(), "p", j); got.Receipt != nil || got.Preview != nil {
		t.Fatal("revocation bypass")
	}
	if s.verifyGrant(t.Context(), "p", *src.Hive, src.Columns) == nil {
		t.Fatal("grant survived policy change")
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readPolicy(); err == nil {
		t.Fatal("unprotected config accepted")
	}
}

func TestSelectionReceipt(t *testing.T) {
	p := testPlan()
	p.Config.Algorithm = "correlation"
	p.Columns = []string{"z", "a"}
	j := newJob(p, testSite, false)
	r := trainEvent(j)
	r.Metrics["train/selected"] = 1
	r.Metrics["train/retention"] = 0.5
	r.Metrics["train/selected_1"] = 1
	if j.accept(r) == nil {
		t.Fatal("incomplete projection")
	}
	r.Metrics["train/selected_0"] = 0
	if err := j.accept(r); err != nil {
		t.Fatal(err)
	}
	if err := j.apply("approve", Action{Revision: j.Revision, Digest: j.Digest, Reason: "test"}); err == nil {
		t.Fatal("selection approved for inference")
	}
}

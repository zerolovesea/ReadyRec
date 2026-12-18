package delivery

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"readyrec/internal/studio/data"
	"readyrec/internal/studio/trainer"
)

func TestMovieLensDeliveryAndRelationReport(t *testing.T) {
	archive := filepath.Join("..", "..", "..", ".rr-private", "ml-100k.zip")
	if _, err := os.Stat(archive); os.IsNotExist(err) {
		t.Skip("supply a local MovieLens 100K archive")
	}
	f := setup(t)
	store := f.app.store
	f.app.input = readApproved
	f.app.verifySource = verifyApproved
	data.Register(f.mux, store, archive)
	trainer.Register(f.mux, store)
	var snap data.Snapshot
	f.call("POST", root+"/connections", map[string]string{"driver": "movielens"}, 201, &snap)
	var vv data.FeatureVersion
	f.call("POST", root+"/feature-versions", data.Recipe{Name: "电影兴趣", SnapshotID: snap.ID, User: "user_id", Time: "timestamp", Item: "movie_id", Group: "genre", Label: "rating", LabelKind: "binary", Threshold: 4, Nodes: []data.Node{{Name: "recent", Days: 7, Op: "count"}}}, 201, &vv)
	var pl struct {
		ID     string `json:"plan_id"`
		Digest string `json:"plan_digest"`
	}
	f.call("POST", root+"/plans", trainer.Config{Name: "电影", VersionName: "v1", Algorithm: "popular", FeatureVersion: vv.ID, Params: trainer.Params{TopK: 20, GroupLimit: 5, Pool: 30, Timeout: 300}}, 201, &pl)
	var run trainer.Run
	f.call("POST", root+"/runs", map[string]string{"plan_id": pl.ID, "plan_digest": pl.Digest}, 202, &run)
	until := time.Now().Add(120 * time.Second)
	for time.Now().Before(until) && run.State != "succeeded" && run.State != "failed" {
		time.Sleep(50 * time.Millisecond)
		f.call("GET", root+"/runs/"+run.ID, nil, 200, &run)
	}
	if run.State != "succeeded" {
		t.Fatalf("run %s %s", run.State, run.Error)
	}
	p := validPlan()
	p.RunIDs = []string{run.ID}
	p.Diversity = 0
	p.GroupLimit = 5
	p.TopK = 20
	var x release
	f.call("POST", root+"/releases", p, 201, &x)
	path := root + "/releases/" + x.ID + "/"
	f.call("POST", path+"validate", nil, 422, nil)
	f.call("PUT", root+"/model-versions/"+run.ID+"/approval", map[string]any{"revision": run.Revision, "decision": "approved", "reason": "verified", "digest": run.Digest}, 200, &run)
	f.call("POST", path+"validate", nil, 200, &x)
	c := confirmation{Digest: x.Digest, Action: "approve", Reason: "覆盖已复核"}
	f.call("POST", path+"submit", c, 200, &x)
	f.call("PUT", path+"approval", c, 200, &x)
	c.Action = "activate"
	f.call("PUT", path+"routing", c, 200, &x)
	var d receipt
	f.call("POST", root+"/deliveries", map[string]any{"release_id": x.ID, "expected_generation": 1, "output_digest": x.Digest}, 201, &d)
	b := f.call("GET", root+"/deliveries/"+d.ID+"/download", nil, 200, nil)
	rows, err := csv.NewReader(strings.NewReader(b)).ReadAll()
	if err != nil || len(rows)-1 != x.Rows || x.Subjects != 943 {
		t.Fatalf("wrong delivery rows %d subjects %d err %v", x.Rows, x.Subjects, err)
	}
	_, preds, err := trainer.Approved(t.Context(), store, "p_test", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string][]string{}
	groups := map[[2]string]int{}
	for _, v := range preds {
		group := [2]string{v.Subject, v.Group}
		if v.Item != "" && (v.Group == "" || groups[group] < 5) && len(expected[v.Subject]) < 20 {
			expected[v.Subject] = append(expected[v.Subject], v.Item)
			groups[group]++
		}
	}
	users := map[string]int{}
	for _, r := range rows[1:] {
		id := r[0]
		if users[id] >= len(expected[id]) || expected[id][users[id]] != r[1] || r[2] != strconv.Itoa(users[id]+1) {
			t.Fatalf("wrong order for %q", id)
		}
		users[id]++
	}
	for k, values := range expected {
		if len(values) != users[k] {
			t.Fatal("missing detail", k)
		}
	}
	t.Logf("local approved popularity: %d subjects, %d rows, %d empty, every delivered rank reconciled", x.Subjects, x.Rows, x.Empty)
	spec := tableSpec{Name: "评分分布", Snapshot: snap.ID, Dimension: "rating", Measure: "count", Minimum: 1, Limit: 20}
	var report reportResult
	f.call("POST", root+"/report-runs", spec, 200, &report)
	if report.Total != 100000 || report.Visible != 5 {
		t.Fatalf("report %+v", report)
	}
	f.call("GET", root+"/report-runs/"+report.ID, nil, 200, nil)
	t.Logf("grouped by rating: %d authorized joined rows, %d groups", report.Total, report.Visible)
}
func TestMissingAndThreshold(t *testing.T) {
	spec := tableSpec{Measure: "mean", Field: "amount", Dimension: "group"}
	result, missing, err := spec.roll(t.Context(), []string{"group", "amount"}, [][]string{{"a", "4"}, {"b", ""}, {"a", "2"}})
	if err != nil || missing != 1 || result["b"].Value != nil || *result["a"].Value != 3 {
		t.Fatal("null incorrectly folded into mean")
	}
	if _, _, err = spec.roll(t.Context(), []string{"group", "amount"}, [][]string{{"a", "NaN"}}); err == nil {
		t.Fatal("NaN ignored")
	}
}

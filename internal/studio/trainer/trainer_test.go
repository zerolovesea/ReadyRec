package trainer

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

func noop(metrics, string) error { return nil }

func sampleNumeric(label string) *data.Dataset {
	d := &data.Dataset{LabelKind: label, Columns: []string{"x", "correlated", "constant"}}
	for i := 0; i < 100; i++ {
		split := "train"
		if i >= 80 {
			split = "valid"
		}
		if i >= 90 {
			split = "test"
		}
		x := float64(i%10) - 4.5
		y := 3*x + 1
		if label == "binary" {
			y = 0
			if x > 0 {
				y = 1
			}
		}
		d.Rows = append(d.Rows, data.Sample{ID: string(rune(65 + i)), Split: split, Weight: 1, X: []float64{x, 2 * x, 1}, Y: y})
	}
	return d
}
func classifier() Params {
	return Params{Epochs: 60, Loss: "bce", PositiveWeight: 1, Threshold: .5, LearningRate: .2, Timeout: 60, Seed: 42, Intercept: true}
}
func TestTrainOnlyScalingAndMetrics(t *testing.T) {
	for _, label := range []string{"binary", "regression"} {
		d := sampleNumeric(label)
		c := Config{Algorithm: "logistic", Params: classifier(), Name: "model", VersionName: "v1"}
		if label == "regression" {
			c.Algorithm = "linear"
			c.Params = Params{Epochs: 100, Loss: "mse", LearningRate: .1, Intercept: true, Timeout: 30}
		}
		c.Params.Selector = "correlation"
		c.Params.Correlation = .95
		m := model{Config: c}
		if err := checkConfig(c, d); err != nil {
			t.Fatal(err)
		}
		if err := fitNumeric(t.Context(), &m, d, noop); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(m.Selected, []string{"correlated"}) {
			t.Fatal(m.Selected)
		}
		pred, score, err := predict(t.Context(), &m, d, true)
		if err != nil || len(pred) != 100 {
			t.Fatal(err, len(pred))
		}
		if label == "binary" && score["test/auc"] != 1 {
			t.Fatal(score)
		}
		if label == "regression" && score["test/rmse"] > 1e-5 {
			t.Fatal(score)
		}
		for i := 80; i < len(d.Rows); i++ {
			d.Rows[i].X = []float64{-12345, -4567, 20}
			d.Rows[i].Y = 1
		}
		changed := model{Config: c}
		if err := fitNumeric(t.Context(), &changed, d, noop); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(m.Mean, changed.Mean) || !slices.Equal(m.Beta, changed.Beta) {
			t.Fatal("held-out data changed training")
		}
		d.Signature = "incompatible"
		if _, _, err := predict(t.Context(), &m, d, true); err == nil {
			t.Fatal("changed signature accepted")
		}
	}
}

func TestNegativeSamplingValidationAndTies(t *testing.T) {
	d := sampleNumeric("binary")
	p := classifier()
	p.NegativeRatio = 1
	for i := range d.Rows {
		if i > 10 {
			d.Rows[i].Y = 0
		}
	}
	a, err := sampleNegatives(slices.Clone(d.Rows), p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := sampleNegatives(slices.Clone(d.Rows), p)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 10 || len(a) != len(b) {
		t.Fatal(len(a), len(b))
	}
	for i := range a {
		if a[i].ID != b[i].ID {
			t.Fatal("unstable negative sampling")
		}
	}
	m := model{Config: Config{Params: p}, Beta: []float64{0, 0, 0, 0}}
	if out := evaluateNumeric(&m, a); out["auc"] != .5 {
		t.Fatal(out)
	}
	if _, ok := evaluateNumeric(&m, a[:1])["auc"]; ok {
		t.Fatal("single class AUC should be undefined")
	}
	if err := checkConfig(Config{Algorithm: "linear", Name: "reg", VersionName: "v1", Params: p}, sampleNumeric("regression")); err == nil {
		t.Fatal("negative sampling in regression")
	}
}

func TestDelayedRankingFeatures(t *testing.T) {
	rows := []data.Sample{
		{User: "u", Item: "i", Y: 1, Time: 1, Known: 5, Split: "train", Weight: 1},
		{User: "u", Item: "i", Y: 1, Time: 3, Known: 3, Split: "train", Weight: 1},
		{User: "u", Item: "i", Y: 1, Time: 3, Known: 3, Split: "train", Weight: 1},
		{User: "u", Item: "i", Y: 0, Time: 6, Known: 6, Split: "valid", Weight: 1},
		{User: "u", Item: "i", Y: 1, Time: 8, Known: 8, Split: "test", Weight: 1},
	}
	d := rankedDataset(rows)
	if len(d.Rows) != 4 || d.Rows[1].X[0] != .5 || d.Rows[2].X[0] != .5 || d.Rows[3].X[0] != .8 {
		t.Fatal(d.Rows)
	}
}
func TestRecommendationAndSelection(t *testing.T) {
	d := sampleNumeric("binary")
	d.Recommendation = true
	for i := range d.Rows {
		r := &d.Rows[i]
		r.User = string(rune('a' + i/10))
		r.Item = string(rune('A' + i%10))
		r.Group = string(rune('A' + i%2))
		r.Time = int64(i + 1)
	}
	for _, key := range []string{"popular", "itemcf", "content", "hybrid", "rank_lr", "variance", "correlation"} {
		p := Params{Timeout: 20}
		if key == "rank_lr" {
			p = classifier()
		}
		if key == "correlation" {
			p.Correlation = .95
		}
		if key == "hybrid" || key == "rank_lr" {
			p.Routes = []string{"itemcf", "popular", "content"}
		}
		if taskFor(key) == "recommendation" {
			p.Pool = 10
			p.GroupLimit = 2
			p.TopK = 5
		}
		c := Config{Algorithm: key, Params: p, Name: "demo", VersionName: "v1"}
		if err := checkConfig(c, d); err != nil {
			t.Fatal(key, err)
		}
		m := model{Config: c}
		if taskFor(key) == "selection" {
			if err := fitNumeric(t.Context(), &m, d, noop); err != nil {
				t.Fatal(key, err)
			}
			if slices.Contains(m.Selected, "constant") {
				t.Fatal(m.Selected)
			}
		} else {
			if err := fitRecommendation(t.Context(), &m, d, noop); err != nil {
				t.Fatal(key, err)
			}
			rows, s, err := predict(t.Context(), &m, d, true)
			if err != nil || len(rows) != 10 {
				t.Fatal(key, err, len(rows))
			}
			if math.IsNaN(s["test/recall@5"]) {
				t.Fatal(s)
			}
			for _, r := range rows {
				if r.Item != "" {
					t.Fatal("seen item leaked", r)
				}
			}
		}
	}
}

func communicate(t *testing.T, mux *http.ServeMux, method, path string, body any, want int, out any) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, "/v3/projects/p/"+path, bytes.NewReader(b)))
	if w.Code != want {
		t.Fatalf("%s got %d: %.300s", path, w.Code, w.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}
func setup(t *testing.T) (*core.Store, *http.ServeMux) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := core.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	m := http.NewServeMux()
	Register(m, s)
	return s, m
}

func TestInterruptedRunAndCancel(t *testing.T) {
	s, _ := setup(t)
	v := &service{store: s, cancels: map[string]context.CancelFunc{}, draining: true}
	pl := plan{Config: Config{Name: "n", VersionName: "v"}, ID: "frozen", Expires: time.Now().Add(time.Minute)}
	r, err := v.reserve(t.Context(), "p", pl)
	if err != nil {
		t.Fatal(err)
	}
	rr, err := v.reserve(t.Context(), "p", pl)
	if err != nil || r.ID != rr.ID {
		t.Fatal(err, rr.ID)
	}
	pl.ID = "second"
	if _, err = v.reserve(t.Context(), "p", pl); err != errConflict {
		t.Fatal(err)
	}
	fault := core.WithReceipt(t.Context(), func(*sql.Tx, int, []byte) error { return sql.ErrTxDone })
	if _, err := v.cancel(fault, "p", r.ID); err == nil || len(v.queue) != 1 || v.cancels[r.ID] == nil {
		t.Fatal("cancelled before audit commit", err)
	}
	if got, err := v.cancel(t.Context(), "p", r.ID); err != nil || got.State != "cancelled" {
		t.Fatal(got.State, err)
	}
	pl.Config.VersionName = "v2"
	another, err := v.reserve(t.Context(), "p", pl)
	if err != nil {
		t.Fatal(err)
	}
	defer v.cancels[another.ID]()
	if err := v.recoverLocal(t.Context()); err != nil {
		t.Fatal(err)
	}
	var old Run
	if err := s.Get(t.Context(), "p", "run", another.ID, &old); err != nil || old.State != "failed" {
		t.Fatal(err, old.State)
	}
}

func TestMovieLensThroughApproval(t *testing.T) {
	path := filepath.Join("..", "..", "..", ".rr-private", "ml-100k.zip")
	if _, err := os.Stat(path); err != nil {
		t.Skip("MovieLens archive unavailable")
	}
	s, m := setup(t)
	data.Register(m, s, path)
	var snap data.Snapshot
	communicate(t, m, "POST", "connections", map[string]string{"driver": "movielens"}, 201, &snap)
	var f data.FeatureVersion
	recipe := data.Recipe{Name: "电影兴趣", SnapshotID: snap.ID, User: "user_id", Time: "timestamp", Item: "movie_id", Group: "genre", Label: "rating", LabelKind: "binary", Threshold: 4, Nodes: []data.Node{{Name: "recent", Days: 7, Op: "count"}}}
	communicate(t, m, "POST", "feature-versions", recipe, 201, &f)
	c := Config{Algorithm: "popular", FeatureVersion: f.ID, VersionName: "v1", Name: "电影", Params: Params{TopK: 20, GroupLimit: 5, Pool: 30, Timeout: 300}}
	var pl plan
	communicate(t, m, "POST", "plans", c, 201, &pl)
	var run Run
	submit := map[string]string{"plan_id": pl.ID, "plan_digest": pl.Digest}
	communicate(t, m, "POST", "runs", submit, 202, &run)
	if _, _, err := Approved(t.Context(), s, "p", run.ID); err == nil {
		t.Fatal("approval bypass")
	}
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) && run.State != "succeeded" && run.State != "failed" {
		time.Sleep(50 * time.Millisecond)
		communicate(t, m, "GET", "runs/"+run.ID, nil, 200, &run)
	}
	if run.State != "succeeded" || len(run.Elapsed["test/ndcg@20"]) != 1 || run.Digest == "" || len(run.Metrics["test/ndcg@20"]) != 1 {
		t.Fatalf("%+v", run)
	}
	review := "model-versions/" + run.ID + "/approval"
	approve := map[string]any{"revision": 1, "decision": "approved", "reason": "fixture", "digest": run.Digest}
	communicate(t, m, "PUT", review, approve, 200, &run)
	communicate(t, m, "PUT", review, approve, 409, nil)
	if _, _, err := Approved(t.Context(), s, "other", run.ID); err == nil {
		t.Fatal("project isolation")
	}
	_, rows, err := Approved(t.Context(), s, "p", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	users := map[string]int{}
	for _, v := range rows {
		users[v.Subject]++
		if v.Item == "" || v.Rank != users[v.Subject] || v.Rank > 30 {
			t.Fatal("candidate order")
		}
	}
	if len(users) != 943 {
		t.Fatal(len(users))
	}
	t.Logf("Verified %d subjects, %d candidates, test NDCG@20 %.6f", len(users), len(rows), run.Metrics["test/ndcg@20"][0])
	var out replay
	communicate(t, m, "POST", "model-versions/"+run.ID+"/replay", map[string]string{"feature_version": f.ID}, 200, &out)
	if out.Metrics["replay/subjects"] != 943 {
		t.Fatal(out)
	}
	// Check pairing on an independently trained model, then deny mixed
	// validation cohorts even though the projects and algorithm are identical.
	c.VersionName = "v2"
	c.Algorithm = "content"
	c.Params.Pool = 50
	var secondPlan plan
	communicate(t, m, "POST", "plans", c, 201, &secondPlan)
	var secondary Run
	communicate(t, m, "POST", "runs", map[string]string{"plan_id": secondPlan.ID, "plan_digest": secondPlan.Digest}, 202, &secondary)
	for time.Now().Before(deadline) && secondary.State != "succeeded" && secondary.State != "failed" {
		time.Sleep(50 * time.Millisecond)
		communicate(t, m, "GET", "runs/"+secondary.ID, nil, 200, &secondary)
	}
	if secondary.State != "succeeded" {
		t.Fatal(secondary.State, secondary.Error)
	}
	var pair comparison
	communicate(t, m, "POST", "comparisons", map[string]string{"baseline_id": run.ID, "candidate_id": secondary.ID}, 201, &pair)
	if pair.Subjects == 0 || pair.Metric != "test/mrr@20" {
		t.Fatal(pair)
	}
	t.Logf("paired MRR@20 on %d subjects, delta %.6f, CI [%.6f, %.6f]", pair.Subjects, pair.Delta, pair.Lower, pair.Upper)
	communicate(t, m, "POST", "comparisons", map[string]string{"baseline_id": run.ID, "candidate_id": run.ID}, 422, nil)
	if err := os.WriteFile(filepath.Join(s.Dir("p"), run.ID+".model.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Approved(t.Context(), s, "p", run.ID); err == nil {
		t.Fatal("tamper accepted")
	}
	approve["revision"] = run.Revision
	approve["decision"] = "revoked"
	communicate(t, m, "PUT", review, approve, 200, &run)
	if run.Approved || run.Approval != "revoked" {
		t.Fatal(run.Approval)
	}
}

func TestSearchValidationBoundaryAndFM(t *testing.T) {
	s, _ := setup(t)
	svc := service{store: s}
	params := classifier()
	params.Search = &SearchSpec{Method: "grid", Metric: "loss", Rates: []float64{.03, .2}, Penalties: []float64{0, .1}, Budget: 3}
	c := Config{Name: "example", VersionName: "r1", Algorithm: "fm", Params: params}
	c.Params.Factors = 3
	if _, err := proposals(c); err == nil {
		t.Fatal("accepted grid above limit")
	}
	c.Params.Search.Method = "random"
	c.Params.Search.Seed = 13
	a, err := proposals(c)
	if err != nil || len(a) != 3 {
		t.Fatal(a, err)
	}
	b, err := proposals(c)
	if err != nil || !slices.Equal(a, b) {
		t.Fatal("search not reproducible")
	}
	d := sampleNumeric("binary")
	if err := checkConfig(c, d); err != nil {
		t.Fatal(err)
	}
	for i := range d.Rows {
		if d.Rows[i].Split == "test" {
			d.Rows[i].Y = math.NaN()
			d.Rows[i].X[0] = math.Inf(1)
		}
	}
	r := Run{Config: c, ID: "x", Metrics: map[string][]float64{}}
	var winner model
	if err := svc.tune(t.Context(), "p", &r, &winner, d, noop); err != nil {
		t.Fatal(err)
	}
	if len(r.Trials) != 3 || r.BestTrial == "" || len(winner.Vectors) != 3 {
		t.Fatal("missing child runs or winner")
	}
	var all []trialRecord
	if err := s.List(t.Context(), "p", "tuning_trial", &all); err != nil || len(all) != 3 {
		t.Fatal(err, len(all))
	}
	best := math.Inf(1)
	for _, child := range all {
		if child.State != "succeeded" || child.Value == nil || len(child.Metrics["test/loss"]) != 0 {
			t.Fatal(child.ID)
		}
		best = min(best, *child.Value)
	}
	scores := r.Metrics["valid/loss"]
	if len(r.Elapsed["valid/loss"]) != len(scores) || r.Elapsed["valid/loss"][0] < 0 {
		t.Fatal("best trial times missing")
	}
	if scores[len(scores)-1] != best {
		t.Fatal("not the minimum validation loss")
	}
	x := []float64{1, -2, .5}
	got := winner.interaction(x)
	var explicit float64
	for _, v := range winner.Vectors {
		for i := range x {
			for j := 0; j < i; j++ {
				explicit += v[i] * v[j] * x[i] * x[j]
			}
		}
	}
	if math.Abs(got-explicit) > 1e-9 {
		t.Fatal(got, explicit)
	}
}
func TestClusteringWithoutLabels(t *testing.T) {
	d := sampleNumeric("none")
	for i := range d.Rows {
		d.Rows[i].Y = 0
	}
	m := model{Config: Config{Name: "cluster", VersionName: "v1", Algorithm: "kmeans", Params: Params{Epochs: 20, Clusters: 2, Timeout: 30, Seed: 9}}}
	if err := checkConfig(m.Config, d); err != nil {
		t.Fatal(err)
	}
	if err := fitModel(t.Context(), &m, d, noop); err != nil {
		t.Fatal(err)
	}
	pred, measures, err := predict(t.Context(), &m, d, true)
	if err != nil || len(pred) != len(d.Rows) || measures["test/silhouette"] < .2 {
		t.Fatal(err, len(pred), measures)
	}
	encoded, _ := json.Marshal(m)
	var restored model
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	pred2, _, err := predict(t.Context(), &restored, d, false)
	if err != nil || !slices.Equal(pred, pred2) {
		t.Fatal("inconsistent clusters", err)
	}
	for i := range d.Rows {
		d.Rows[i].X = []float64{1, 1, 1}
	}
	m = model{Config: m.Config}
	if err := fitModel(t.Context(), &m, d, noop); err == nil {
		t.Fatal("duplicate centers")
	}
}

func TestFMRanking(t *testing.T) {
	d := sampleNumeric("binary")
	d.Recommendation = true
	for i := range d.Rows {
		r := &d.Rows[i]
		r.User = string(rune('a' + i/10))
		r.Item = string(rune('A' + i%10))
		r.Group = string(rune('a' + (i%10)%3))
		r.Time = int64(i + 1)
	}
	p := classifier()
	p.Factors = 3
	p.Routes = []string{"popular", "itemcf"}
	p.Pool = 10
	p.TopK = 5
	p.GroupLimit = 3
	m := model{Config: Config{Name: "rank", VersionName: "v1", Algorithm: "rank_fm", Params: p}}
	if err := checkConfig(m.Config, d); err != nil {
		t.Fatal(err)
	}
	if err := fitModel(t.Context(), &m, d, noop); err != nil {
		t.Fatal(err)
	}
	if len(m.Vectors) != 3 {
		t.Fatal("FM vectors missing")
	}
	_, eval, err := predict(t.Context(), &m, d, true)
	if err != nil || eval["test/ndcg@5"] <= 0 {
		t.Fatal(err, eval)
	}
}

func TestPairedCohortAndInterval(t *testing.T) {
	a := map[string]contribution{"a": {1, 0}, "b": {2, 0}}
	b := map[string]contribution{"a": {1, 1}, "b": {2, 2}}
	x, err := paired(t.Context(), a, b)
	if err != nil || x.Subjects != 2 || x.Delta != 1 || x.Lower != 1 || x.Upper != 1 {
		t.Fatal(err, x)
	}
	b["a"] = contribution{weight: 2, numerator: 1}
	if _, err := paired(t.Context(), a, b); err == nil {
		t.Fatal("unequal weights allowed")
	}
	delete(b, "a")
	b["c"] = contribution{weight: 1}
	if _, err := paired(t.Context(), a, b); err == nil {
		t.Fatal("different keys allowed")
	}
	c := data.Recipe{LabelKind: "binary", Threshold: 3}
	d := c
	d.Threshold = 4
	if sameTargets(c, d) {
		t.Fatal("different label definitions")
	}
}

func TestPairedLabelAvailability(t *testing.T) {
	a := data.Recipe{LabelKind: "binary", Label: "converted", Threshold: 1, LabelReady: "available_at", LabelWindowHours: 24, AsOf: "2026-01-01"}
	b := a
	b.Name = "new features"
	b.Nodes = []data.Node{{Name: "recent", Op: "count", Days: 7}}
	b.TrainPercent, b.ValidPercent = 80, 10
	if !sameTargets(a, b) {
		t.Fatal("equivalent split with different features")
	}
	for _, change := range []func(*data.Recipe){
		func(r *data.Recipe) { r.LabelReady = "ingested_at" },
		func(r *data.Recipe) { r.LabelWindowHours = 48 },
		func(r *data.Recipe) { r.AsOf = "2026-01-02" },
		func(r *data.Recipe) { r.TrainPercent = 70 },
		func(r *data.Recipe) { r.ValidPercent = 15 },
	} {
		changed := b
		change(&changed)
		if sameTargets(a, changed) {
			t.Fatal("different evaluation definitions", changed)
		}
	}
}

package trainer

import (
	"math"
	"slices"
	"testing"

	"readyrec/internal/studio/data"
)

func TestRerankCannotPromoteUnscoredItems(t *testing.T) {
	// With a pool of one, A wins the fusion tie over B. Even a near-zero LR
	// probability for A must not let B back into the output with its RRF score.
	m := model{Config: Config{Algorithm: "rank_lr", Params: Params{Pool: 1, Routes: []string{"popular", "itemcf"}, Loss: "bce"}},
		Index: &recIndex{Groups: map[string]string{"A": "G", "B": "G"}, Popular: []edge{{"A", 1}}, Neighbors: map[string][]edge{"seed": {{"B", 1}}}},
		Beta:  []float64{-100}}
	o := observationsFor([]data.Sample{{User: "u", Item: "seed", Weight: 1, Y: 1}, {User: "u", Item: "A", Weight: 0}})
	if o.user("u").seen["A"] {
		t.Fatal("zero weight affected user history")
	}
	result := m.recommend("u", o)
	if len(result) != 1 || result[0].Item != "A" || result[0].Score >= 1e-30 {
		t.Fatal(result)
	}
}

func TestWeightedTransformsAndStableMetrics(t *testing.T) {
	rows := []data.Sample{{Weight: 1, X: []float64{0}}, {Weight: 3, X: []float64{4}}, {Weight: 0, X: []float64{99999}}}
	var m model
	if err := m.fitTransform(t.Context(), []string{"x"}, rows); err != nil {
		t.Fatal(err)
	}
	if m.Mean[0] != 3 || math.Abs(m.Scale[0]-math.Sqrt(3)) > 1e-10 {
		t.Fatal(m.Mean, m.Scale)
	}
	m = model{Config: Config{Params: Params{Loss: "mse"}}, Beta: []float64{1e12}}
	report := evaluateNumeric(&m, []data.Sample{{Weight: 1, Y: 1e12 - 1}, {Weight: 1, Y: 1e12 + 1}})
	if r, ok := report["r2"]; !ok || math.Abs(r) > 1e-10 {
		t.Fatal(report)
	}
	m = model{Config: Config{Params: classifier()}, Beta: []float64{0}}
	report = evaluateNumeric(&m, []data.Sample{{Weight: 2, Y: 1}, {Weight: 1, Y: 0}, {Weight: 0, Y: 0}})
	if report["accuracy"] != 2.0/3 || report["logloss"] != report["loss"] || math.Abs(report["logloss"]-math.Log(2)) > 1e-12 {
		t.Fatal(report)
	}
}

func TestBoundedSearchVisibilityAndValidation(t *testing.T) {
	c := Config{Name: "test", VersionName: "v1", Algorithm: "logistic", Params: classifier()}
	c.Params.Epochs = 4
	c.Params.Search = &SearchSpec{Method: "grid", Rates: []float64{.01, .1}, Penalties: []float64{0}, Budget: 2, Metric: "auc"}
	d := sampleNumeric("binary")
	store, _ := setup(t)
	svc := service{store: store}
	r := Run{ID: "parent", Config: c, Metrics: map[string][]float64{}}
	var winner model
	live := false
	err := svc.tune(t.Context(), "p", &r, &winner, d, func(vals metrics, _ string) error {
		if _, ok := vals["trials/01_auc"]; ok && r.Trials[0].State == "running" {
			live = true
		}
		return nil
	})
	if err != nil || !live || len(r.Metrics["trials/01_auc"]) != 4 || len(r.Elapsed["trials/02_auc"]) != 4 || !slices.IsSorted(r.Elapsed["trials/01_auc"]) {
		t.Fatal(err, r.Metrics, r.Elapsed)
	}
	for i := 80; i < 90; i++ {
		d.Rows[i].Y = 1
	}
	if _, err = preflight(t.Context(), c, d); err == nil {
		t.Fatal("AUC requires both classes")
	}
	d.Rows = d.Rows[:1]
	if _, err = inspectInput(t.Context(), c, d, false); err != nil {
		t.Fatal("frozen search winner must not refit on replay", err)
	}
	c.Params.Search = nil
	d = sampleNumeric("binary")
	c.Params.PositiveWeight = 2
	d.Rows[8].Weight = math.MaxFloat64
	if _, err = preflight(t.Context(), c, d); err == nil {
		t.Fatal("weight overflow accepted")
	}
}

func TestKMeansReportedInertiaMatchesFrozenCenters(t *testing.T) {
	d := sampleNumeric("none")
	m := model{Config: Config{Algorithm: "kmeans", Params: Params{Clusters: 2, Epochs: 1, Seed: 42}}}
	var reported float64
	err := fitModel(t.Context(), &m, d, func(series metrics, _ string) error { reported = series["train/inertia"]; return nil })
	if err != nil {
		t.Fatal(err)
	}
	var actual float64
	for _, r := range split(d.Rows, "train") {
		_, dist := nearest(m.transform(r.X), m.Centers)
		actual += dist * r.Weight
	}
	if math.Abs(actual-reported) > 1e-9 {
		t.Fatal(reported, actual)
	}
}

func TestRecallWeightGuard(t *testing.T) {
	d := sampleNumeric("binary")
	d.Recommendation = true
	for i := range d.Rows {
		d.Rows[i].Weight = 2
		d.Rows[i].User = "u"
		d.Rows[i].Item = d.Rows[i].ID
	}
	c := Config{Name: "rec", VersionName: "v1", Algorithm: "popular", Params: Params{Timeout: 10, Pool: 10, TopK: 5, GroupLimit: 2}}
	if _, err := preflight(t.Context(), c, d); err == nil {
		t.Fatal("plain recall silently ignored non-unit weights")
	}
	c.Algorithm = "rank_lr"
	c.Params = classifier()
	c.Params.Pool, c.Params.TopK, c.Params.GroupLimit = 10, 5, 2
	c.Params.Routes = []string{"popular", "itemcf"}
	if _, err := preflight(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
}

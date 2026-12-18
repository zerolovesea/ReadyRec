package trainer

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"readyrec/internal/studio/data"
)

func forestConfig(algorithm string) Config {
	opts := &ForestOptions{Trees: 20, Depth: 6, MinLeaf: 1, RowFraction: 1, MaxSamples: 512, ColumnFraction: 1}
	p := Params{Timeout: 120, Seed: 7, Forest: opts}
	switch algorithm {
	case "forest_classifier":
		p.Threshold = .5
		p.PositiveWeight = 1
		p.Loss = "bce"
	case "forest_regressor":
		p.Loss = "mse"
	case "isolation_forest":
		opts.Contamination = .05
		opts.MaxSamples = 64
	}
	return Config{Name: "树模型", VersionName: "v1", Algorithm: algorithm, Params: p}
}

func TestCARTBaselinesAndPermutation(t *testing.T) {
	for _, task := range []struct{ kind, alg string }{{"binary", "forest_classifier"}, {"regression", "forest_regressor"}} {
		t.Run(task.alg, func(t *testing.T) {
			d := sampleNumeric(task.kind)
			for i := range d.Rows {
				d.Rows[i].X[1] = 0
			}
			c := forestConfig(task.alg)
			c.Params.Forest.Permutation = true
			c.Params.Forest.Patience = 3
			pl, err := preflight(t.Context(), c, d)
			if err != nil || pl.ForestBudget == nil || pl.ForestBudget.Samples != 80 {
				t.Fatal(pl, err)
			}
			m := model{Config: c, Format: 1}
			err = fitModel(t.Context(), &m, d, noop)
			if err != nil {
				t.Fatal(err)
			}
			report := m.Forest.Report
			if report.Retained != 1 || report.Built != 4 || len(report.Importance) != 3 {
				t.Fatal(report)
			}
			if math.Abs(report.Importance[0].Gain-1) > 1e-12 || report.Importance[0].Permutation == nil || *report.Importance[0].Permutation <= 0 || report.Importance[1].Gain != 0 || *report.Importance[2].Permutation != 0 {
				t.Fatal("incorrect importance", report.Importance)
			}
			pred, eval, err := predict(t.Context(), &m, d, true)
			if err != nil || len(pred) != len(d.Rows) {
				t.Fatal(eval, err)
			}
			if task.kind == "binary" && (eval["test/accuracy"] != 1 || eval["test/auc"] != 1) {
				t.Fatal(eval)
			}
			if task.kind == "regression" && (eval["test/mae"] > 1e-10 || eval["test/r2"] != 1) {
				t.Fatal(eval)
			}
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			var reload model
			if err = json.Unmarshal(raw, &reload); err != nil {
				t.Fatal(err)
			}
			actual, _, err := predict(t.Context(), &reload, d, false)
			if err != nil || !slices.Equal(pred, actual) {
				t.Fatal("reload", err)
			}
			// Poison the test targets. Fit, early stopping and importance must be unchanged.
			for i := 90; i < 100; i++ {
				d.Rows[i].Y = 1 - d.Rows[i].Y
			}
			repeat := model{Config: c, Format: 1}
			if err := fitModel(t.Context(), &repeat, d, noop); err != nil {
				t.Fatal(err)
			}
			second, _ := json.Marshal(repeat)
			if string(raw) != string(second) {
				t.Fatal("test examples influenced model")
			}
			d.Columns[0] = "changed"
			if _, _, err := predict(t.Context(), &reload, d, true); err == nil {
				t.Fatal("column rename allowed")
			}
			d.Columns[0] = "x"
			reload.Forest.Trees[0][0].Right = 1000
			if _, _, err := predict(t.Context(), &reload, d, true); err == nil {
				t.Fatal("invalid tree loaded")
			}
		})
	}
}

func TestForestWeightsAndZeroWeight(t *testing.T) {
	d := sampleNumeric("binary")
	for i, r := range d.Rows {
		d.Rows[i].X = []float64{1, 1, 1}
		if r.Y == 0 {
			d.Rows[i].Weight = 2
		}
	}
	d.Rows[0].Weight = 0
	c := forestConfig("forest_classifier")
	c.Params.PositiveWeight = 3
	m := model{Config: c}
	if err := fitModel(t.Context(), &m, d, noop); err != nil {
		t.Fatal(err)
	}
	got := m.score([]float64{0, 0, 0})
	want := float64(40*3) / (40*3 + 39*2)
	if math.Abs(got-want) > 1e-12 {
		t.Fatal("weighted constant prediction", got, want)
	}
	for _, feature := range m.Forest.Report.Importance {
		if feature.Gain != 0 {
			t.Fatal(feature)
		}
	}
}

func TestForestConfigBoundsAndCancellation(t *testing.T) {
	d := sampleNumeric("binary")
	for _, change := range []func(*Config){
		func(c *Config) { c.Algorithm = "logistic" },
		func(c *Config) { c.Params.Forest = nil },
		func(c *Config) { c.Params.Forest.Trees = 501 },
		func(c *Config) { c.Params.Forest.Depth = 0 },
		func(c *Config) { c.Params.Forest.ColumnFraction = 0 },
		func(c *Config) { c.Params.Forest.RowFraction = math.NaN() },
		func(c *Config) { c.Params.Forest.MaxSamples = 1 },
		func(c *Config) { c.Params.Forest.Patience = 20 },
		func(c *Config) { c.Params.Forest.MinLeaf = 41 },
		func(c *Config) { c.Params.Forest.ReviewBudget = 20 },
		func(c *Config) { c.Params.Forest.Contamination = .1 },
		func(c *Config) { c.Params.LearningRate = .1 },
		func(c *Config) { c.Params.Search = &SearchSpec{} },
		func(c *Config) { c.Params.Seed = -1 },
	} {
		c := forestConfig("forest_classifier")
		change(&c)
		if _, err := preflight(t.Context(), c, d); err == nil {
			t.Fatalf("accepted invalid forest %+v", c)
		}
	}
	c := forestConfig("forest_regressor")
	c.Params.Loss = "mae"
	if _, err := preflight(t.Context(), c, sampleNumeric("regression")); err == nil {
		t.Fatal("unsupported objective")
	}
	c = forestConfig("forest_classifier")
	for i := range d.Rows {
		if d.Rows[i].Split == "valid" {
			d.Rows[i].Weight = 0
		}
	}
	c.Params.Forest.Permutation = true
	if _, err := preflight(t.Context(), c, d); err == nil {
		t.Fatal("missing validation examples")
	}
	c.Params.Forest.Permutation = false
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := model{Config: c}
	err := fitModel(ctx, &m, d, func(values metrics, _ string) error {
		if values["train/trees"] == 1 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestIsolationAndBudgetMetrics(t *testing.T) {
	d := sampleNumeric("none")
	for i := range d.Rows {
		d.Rows[i].Y = 0
	}
	d.Rows[99].X = []float64{100, 200, 1}
	d.Rows[5].X = []float64{20, 40, 1}
	c := forestConfig("isolation_forest")
	c.Params.Forest.Trees = 100
	m := model{Config: c}
	if _, err := preflight(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	if err := fitModel(t.Context(), &m, d, noop); err != nil {
		t.Fatal(err)
	}
	pred, eval, err := predict(t.Context(), &m, d, true)
	if err != nil || eval["test/flag_rate"] <= 0 || pred[99].Score <= pred[94].Score || pred[99].Score <= m.Forest.Report.Cutoff {
		t.Fatal(err, eval)
	}
	if _, set := eval["test/average_precision"]; set {
		t.Fatal("unlabeled average precision")
	}
	raw, _ := json.Marshal(m.Forest.Trees)
	d.LabelKind = "binary"
	d.Rows[99].Y = 1
	d.Rows[5].Y = 1
	c.Params.Forest.ReviewBudget = 2
	other := model{Config: c}
	if _, err := preflight(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	if err = fitModel(t.Context(), &other, d, noop); err != nil {
		t.Fatal(err)
	}
	raw2, _ := json.Marshal(other.Forest.Trees)
	if string(raw) != string(raw2) || m.Forest.Report.Cutoff != other.Forest.Report.Cutoff {
		t.Fatal("isolation used supervision")
	}
	_, labeled, err := predict(t.Context(), &other, d, true)
	if err != nil || labeled["test/precision@2"] != .5 || labeled["test/recall@2"] != 1 || labeled["test/average_precision"] != 1 || len(other.Forest.Report.PR) == 0 {
		t.Fatal(err, labeled)
	}
	encoded, _ := json.Marshal(other)
	var restored model
	if err = json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	after, _, err := predict(t.Context(), &restored, d, false)
	if err != nil || !slices.Equal(pred, after) {
		t.Fatal("isolation reload", err)
	}
	d.Rows[0].Weight = 2
	if _, err := preflight(t.Context(), c, d); err == nil {
		t.Fatal("unequal weights")
	}
	d.Rows[0].Weight = 1
	for i := range d.Rows {
		d.Rows[i].X = []float64{1, 2, 3}
	}
	constant := model{Config: c}
	if err := fitModel(t.Context(), &constant, d, noop); err == nil {
		t.Fatal("unidentifiable anomaly threshold")
	}
	tied, pr := evaluateAnomaly([]anomalyPoint{{"b", .8, true}, {"a", .8, false}, {"c", .1, false}}, .8, 1)
	if tied["average_precision"] != .5 || tied["flag_rate"] != 0 || tied["precision@1"] != 0 || len(pr) != 2 {
		t.Fatal(tied, pr)
	}
}

func TestMovieLensForestVersions(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	path := filepath.Join("..", "..", "..", ".rr-private", "ml-100k.zip")
	if _, err := os.Stat(path); err != nil {
		t.Skip("public archive not installed")
	}
	s, m := setup(t)
	data.Register(m, s, path)
	var snap data.Snapshot
	communicate(t, m, "POST", "connections", map[string]string{"driver": "movielens"}, 201, &snap)
	for _, task := range []struct{ alg, kind, metric string }{{"forest_classifier", "binary", "test/auc"}, {"forest_regressor", "regression", "test/rmse"}} {
		t.Run(task.alg, func(t *testing.T) {
			var f data.FeatureVersion
			recipe := data.Recipe{Name: task.alg, SnapshotID: snap.ID, User: "user_id", Time: "timestamp", Item: "movie_id", Group: "genre", Label: "rating", LabelKind: task.kind, Threshold: 4, Nodes: []data.Node{{Name: "recent", Days: 7, Op: "count"}, {Name: "previous", Days: 7, Op: "mean", Column: "rating"}}}
			communicate(t, m, "POST", "feature-versions", recipe, 201, &f)
			c := forestConfig(task.alg)
			c.FeatureVersion = f.ID
			c.VersionName = task.kind
			c.Params.Forest.Trees = 8
			c.Params.Forest.Permutation = true
			c.Params.Forest.Bootstrap = true
			var pl plan
			communicate(t, m, "POST", "plans", c, 201, &pl)
			var run Run
			started := time.Now()
			communicate(t, m, "POST", "runs", map[string]string{"plan_id": pl.ID, "plan_digest": pl.Digest}, 202, &run)
			deadline := started.Add(120 * time.Second)
			for time.Now().Before(deadline) && run.State != "succeeded" && run.State != "failed" {
				time.Sleep(40 * time.Millisecond)
				communicate(t, m, "GET", "runs/"+run.ID, nil, 200, &run)
			}
			if run.State != "succeeded" || run.Forest == nil || len(run.Forest.Importance) != 2 || len(run.Metrics[task.metric]) != 1 || len(run.Elapsed["train/trees"]) != 8 || !slices.IsSorted(run.Elapsed["train/trees"]) {
				t.Fatal(run.State, run.Error, run.Forest, run.Metrics)
			}
			t.Logf("submitted to sealed %s, %s %.6f, trees=%d samples=%d", time.Since(started), task.metric, run.Metrics[task.metric][0], run.Forest.Retained, run.Forest.Samples)
			var rep replay
			communicate(t, m, "POST", "model-versions/"+run.ID+"/replay", map[string]string{"feature_version": f.ID}, 200, &rep)
			if rep.Rows != 100000 || rep.Metrics[task.metric] != run.Metrics[task.metric][0] {
				t.Fatal(rep)
			}
			communicate(t, m, "PUT", "model-versions/"+run.ID+"/approval", map[string]any{"revision": 1, "decision": "approved", "reason": "verified", "digest": run.Digest}, 200, &run)
			_, rows, err := Approved(t.Context(), s, "p", run.ID)
			if err != nil || len(rows) != rep.Rows {
				t.Fatal(err, len(rows))
			}
		})
	}
}

func TestFrozenForestScoresSingleClassWithoutValidation(t *testing.T) {
	c := forestConfig("forest_classifier")
	c.Params.Forest.Permutation = true
	d := sampleNumeric("binary")
	m := model{Config: c}
	if err := fitModel(t.Context(), &m, d, noop); err != nil {
		t.Fatal(err)
	}
	d.Rows = d.Rows[:1]
	if _, err := preflight(t.Context(), c, d); err == nil {
		t.Fatal("single class training allowed")
	}
	if _, err := inspectInput(t.Context(), c, d, false); err != nil {
		t.Fatal(err)
	}
	rows, measures, err := predict(t.Context(), &m, d, false)
	if err != nil || len(rows) != 1 || len(measures) != 0 {
		t.Fatal(rows, measures, err)
	}
}

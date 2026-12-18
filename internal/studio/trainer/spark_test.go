package trainer

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"readyrec/internal/studio/data"
)

func sparkExample(alg string) (Config, *data.Dataset) {
	d := &data.Dataset{VersionID: "feat_1", LabelKind: "binary", Recommendation: true, Columns: []string{"actions_7d"}}
	add := func(user, item, group, fold string, y float64) {
		n := len(d.Rows) + 1
		d.Rows = append(d.Rows, data.Sample{ID: string(rune('a' + n)), User: user, Item: item, Group: group, Split: fold, Time: int64(n), Known: int64(n), Weight: 1, Y: y, X: []float64{float64(n)}})
	}
	add("alice", "a", "drama", "train", 1)
	add("alice", "b", "comedy", "train", 1)
	add("alice", "c", "drama", "train", 0)
	add("bob", "d", "drama", "train", 1)
	add("bob", "e", "comedy", "train", 0)
	add("cam", "a", "drama", "valid", 1)
	add("alice", "e", "comedy", "valid", 0)
	add("cam", "b", "comedy", "test", 1)
	c := Config{Name: "movie", VersionName: "v1", FeatureVersion: d.VersionID, Algorithm: alg}
	p := Params{Timeout: 900}
	if alg == "rank_lr" || alg == "logistic" {
		p = classifier()
		p.Epochs = 5
		p.LearningRate = .1
		p.L2 = .001
		p.Tolerance = .0001
	}
	if alg == "linear" {
		d.LabelKind = "regression"
		d.Recommendation = false
		p.Loss = "mse"
		p.LearningRate = .1
		p.Epochs = 5
	}
	if taskFor(alg) == "recommendation" {
		p.TopK, p.Pool, p.GroupLimit = 20, 30, 5
		if alg == "rank_lr" || alg == "hybrid" {
			p.Routes = []string{"popular", "content"}
		}
	}
	c.Params = p
	return c, d
}

func TestSparkSupportedPlans(t *testing.T) {
	for _, alg := range []string{"popular", "content", "itemcf", "hybrid", "rank_lr", "logistic", "linear"} {
		t.Run(alg, func(t *testing.T) {
			c, d := sparkExample(alg)
			d.Rows[4].Known = d.Rows[5].Time // Exactly at the split cutoff is mature.
			if err := ValidateSpark(t.Context(), c, d); err != nil {
				t.Fatal(err)
			}
			if err := ValidateSparkBenchmark(t.Context(), c, d); (err == nil) != (alg == "rank_lr") {
				t.Fatal(alg, err)
			}
		})
	}
	c, d := sparkExample("linear")
	c.Params.Loss = "huber"
	c.Params.Huber = 1
	d.Rows[0].Y = 2.5
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	c, d = sparkExample("popular")
	d.Columns = nil
	for i := range d.Rows {
		d.Rows[i].X = nil
	}
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	c, d = sparkExample("rank_lr")
	c.Params.Epochs = 200
	c.Params.L2 = 10
	c.Params.NegativeRatio = 100
	c.Params.Seed = math.MaxInt32
	c.Params.PositiveWeight = 1000
	c.Params.Routes = []string{"popular", "content", "itemcf"}
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(ValidateSpark(ctx, c, d), context.Canceled) {
		t.Fatal("cancelled validation continued")
	}
}

func TestSparkRejectsIncompatibleConfig(t *testing.T) {
	for name, modify := range map[string]func(*Config){
		"stale feature":              func(c *Config) { c.FeatureVersion = "other" },
		"unsupported model":          func(c *Config) { c.Algorithm = "unknown" },
		"unsupported search":         func(c *Config) { c.Params.Search = &SearchSpec{} },
		"unsupported forest":         func(c *Config) { c.Params.Forest = &ForestOptions{} },
		"unsupported selector":       func(c *Config) { c.Params.Selector = "variance" },
		"oversized pool":             func(c *Config) { c.Params.Pool = 101 },
		"smaller pool than list":     func(c *Config) { c.Params.Pool = 19 },
		"oversized K":                func(c *Config) { c.Params.TopK = 21 },
		"empty group limit":          func(c *Config) { c.Params.GroupLimit = 0 },
		"invalid seed":               func(c *Config) { c.Params.Seed = -1 },
		"duplicate route":            func(c *Config) { c.Params.Routes = []string{"popular", "popular"} },
		"single route":               func(c *Config) { c.Params.Routes = []string{"itemcf"} },
		"unsupported route":          func(c *Config) { c.Params.Routes = []string{"popular", "embedding"} },
		"extra regression parameter": func(c *Config) { c.Params.Huber = 1 },
		"nonfinite weight":           func(c *Config) { c.Params.PositiveWeight = math.NaN() },
		"short timeout":              func(c *Config) { c.Params.Timeout = 59 },
		"long timeout":               func(c *Config) { c.Params.Timeout = 3601 },
		"local-only epochs":          func(c *Config) { c.Params.Epochs = 201 },
	} {
		t.Run(name, func(t *testing.T) {
			c, d := sparkExample("rank_lr")
			modify(&c)
			if ValidateSpark(t.Context(), c, d) == nil {
				t.Fatal("accepted incompatible Spark config")
			}
		})
	}
}

func TestSparkRejectsIncompatibleInput(t *testing.T) {
	for name, modify := range map[string]func(*data.Dataset){
		"missing features": func(d *data.Dataset) {
			d.Columns = nil
			for i := range d.Rows {
				d.Rows[i].X = nil
			}
		},
		"too many features": func(d *data.Dataset) {
			d.Columns = make([]string, 33)
			for i := range d.Rows {
				d.Rows[i].X = make([]float64, 33)
			}
		},
		"no test":                   func(d *data.Dataset) { d.Rows = d.Rows[:7] },
		"same timestamp split":      func(d *data.Dataset) { d.Rows[4].Time = d.Rows[5].Time; d.Rows[4].Known = d.Rows[5].Time },
		"delayed training target":   func(d *data.Dataset) { d.Rows[4].Known = d.Rows[5].Time + 1 },
		"delayed validation target": func(d *data.Dataset) { d.Rows[5].Known = d.Rows[7].Time + 1 },
		"premature label":           func(d *data.Dataset) { d.Rows[7].Known = d.Rows[7].Time - 1 },
		"missing label":             func(d *data.Dataset) { d.LabelKind = "none" },
		"unstable group":            func(d *data.Dataset) { d.Rows[5].Group = "other" },
		"oversized group":           func(d *data.Dataset) { d.Rows[2].Group = strings.Repeat("文", 257) },
		"duplicate across folds":    func(d *data.Dataset) { d.Rows[5].User = d.Rows[0].User },
		"empty groups": func(d *data.Dataset) {
			for i := range d.Rows {
				d.Rows[i].Group = ""
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, d := sparkExample("rank_lr")
			modify(d)
			if ValidateSpark(t.Context(), c, d) == nil {
				t.Fatal("accepted incompatible Spark input")
			}
		})
	}
	if tooLongForSpark(strings.Repeat("文", 256)) || !tooLongForSpark(strings.Repeat("😀", 129)) {
		t.Fatal("UTF-16 boundary mismatch")
	}
}

func TestSparkRecallAndBenchmarkEligibility(t *testing.T) {
	for _, test := range []string{"weighted", "no group", "one group per item"} {
		t.Run(test, func(t *testing.T) {
			c, d := sparkExample("rank_lr")
			c.Params.Routes = []string{"popular", "itemcf"}
			for i := range d.Rows {
				switch test {
				case "weighted":
					d.Rows[i].Weight = 2
				case "no group":
					d.Rows[i].Group = ""
				case "one group per item":
					d.Rows[i].Group = d.Rows[i].Item
				}
			}
			if err := ValidateSpark(t.Context(), c, d); err != nil {
				t.Fatal("valid LR", err)
			}
			if err := ValidateSparkBenchmark(t.Context(), c, d); err == nil {
				t.Fatal("incompatible baseline accepted")
			}
			content, _ := sparkExample("content")
			if err := ValidateSpark(t.Context(), content, d); err == nil {
				t.Fatal("incompatible content accepted")
			}
		})
	}
	c, d := sparkExample("popular")
	for i := range d.Rows {
		if d.Rows[i].Split == "train" {
			d.Rows[i].Y = 0
		}
	}
	if ValidateSpark(t.Context(), c, d) == nil {
		t.Fatal("catalog without training positives")
	}
	d.Rows[0].Y = 1
	d.Rows[3].Item, d.Rows[3].Group = d.Rows[0].Item, d.Rows[0].Group
	if err := ValidateSpark(t.Context(), c, d); err == nil || !strings.Contains(err.Error(), "已看过") {
		t.Fatal("all train positives seen by everyone", err)
	}
	c, d = sparkExample("itemcf")
	d.Rows[1].Y = 0
	if ValidateSpark(t.Context(), c, d) == nil {
		t.Fatal("no positive training co-occurrences")
	}
}

func TestSparkMovieLensPreflight(t *testing.T) {
	path := filepath.Join("..", "..", "..", ".rr-private", "ml-100k.zip")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Skip("MovieLens archive unavailable")
	}
	s, m := setup(t)
	data.Register(m, s, path)
	var snapshot data.Snapshot
	communicate(t, m, "POST", "connections", map[string]string{"driver": "movielens"}, 201, &snapshot)
	r := data.Recipe{Name: "spark-window-v2", SnapshotID: snapshot.ID, User: "user_id", Item: "movie_id", Group: "genre", Time: "timestamp", Label: "rating", LabelKind: "binary", Threshold: 4,
		Nodes: []data.Node{
			{Name: "actions_7d", Op: "count", Days: 7},
			{Name: "rating_mean_7d", Op: "mean", Column: "rating", Days: 7},
			{Name: "group_hash", Op: "hash", Column: "genre"},
			{Name: "interest_genre", Op: "cross", Column: "interest_a", Other: "genre"},
			{Name: "actions_3d", Op: "count", Days: 3},
		}}
	var feature data.FeatureVersion
	communicate(t, m, "POST", "feature-versions", r, 201, &feature)
	d, err := data.Load(t.Context(), s, "p", feature.ID)
	if err != nil || len(d.Rows) != 100000 || len(d.Columns) != 5 {
		t.Fatal("invalid MovieLens projection", err)
	}
	c, _ := sparkExample("rank_lr")
	c.FeatureVersion = feature.ID
	c.Params.Timeout = 900
	if err = ValidateSparkBenchmark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
}

func TestSparkBinaryWorkers(t *testing.T) {
	for _, base := range []string{"logistic", "rank_lr"} {
		c, d := sparkExample(base)
		old, err := json.Marshal(c)
		if err != nil || strings.Contains(string(old), "hidden") {
			t.Fatal("changed old configuration", err)
		}
		current, err := json.Marshal(NormalizeSparkConfig(c))
		if err != nil || string(current) != string(old) {
			t.Fatal("old digest changed", err)
		}
		c.Params.Hidden = []int{16}
		if ValidateSpark(t.Context(), c, d) == nil || checkConfig(c, d) == nil {
			t.Fatal("LR accepted unused hidden layers")
		}
		prefix := ""
		if base == "rank_lr" {
			prefix = "rank_"
		}
		c.Params.Hidden = nil
		c.Algorithm = prefix + "mlp"
		explicit := NormalizeSparkConfig(c)
		if !slices.Equal(explicit.Params.Hidden, []int{32, 16}) || explicit.Algorithm != c.Algorithm || c.Params.Hidden != nil {
			t.Fatal("incorrect implicit MLP defaults")
		}
		if err := ValidateSpark(t.Context(), c, d); err != nil {
			t.Fatal(err)
		}
		if checkConfig(c, d) == nil {
			t.Fatal("MLP should not be a local model")
		}
		c.Params.Hidden = []int{128, 32, 2}
		if err := ValidateSpark(t.Context(), c, d); err != nil {
			t.Fatal(err)
		}
		for _, invalid := range [][]int{{}, {1}, {129}, {16, 16, 16, 16}} {
			c.Params.Hidden = invalid
			if ValidateSpark(t.Context(), c, d) == nil {
				t.Fatal("accepted invalid layers", invalid)
			}
		}
		c.Params.Hidden = nil
		c.Algorithm = prefix + "fm"
		for _, factors := range []int{0, 1, 16, 17} {
			c.Params.Factors = factors
			err := ValidateSpark(t.Context(), c, d)
			if (err == nil) != (factors == 1 || factors == 16) {
				t.Fatal(factors, err)
			}
		}
	}
}

func TestSparkForestConfig(t *testing.T) {
	for _, alg := range []string{"forest_classifier", "forest_regressor"} {
		c, d := sparkExample("logistic")
		c.Algorithm = alg
		f := ForestOptions{Trees: 100, Depth: 10, MinLeaf: 1, MaxSamples: 32, RowFraction: .4, ColumnFraction: 1, Bootstrap: true}
		c.Params = Params{Forest: &f, Timeout: 900, Seed: 42, Loss: "bce", Threshold: .5, PositiveWeight: 1}
		if alg == "forest_regressor" {
			c.Params.Loss, c.Params.PositiveWeight, c.Params.Threshold = "mse", 0, 0
			d.LabelKind = "regression"
		}
		if err := ValidateSpark(t.Context(), c, d); err != nil {
			t.Fatal(alg, err)
		}
		for name, change := range map[string]func(*ForestOptions){
			"trees":              func(f *ForestOptions) { f.Trees++ },
			"depth":              func(f *ForestOptions) { f.Depth++ },
			"expected leaf size": func(f *ForestOptions) { f.RowFraction = .39 },
			"patience":           func(f *ForestOptions) { f.Patience = 1 },
			"permutation":        func(f *ForestOptions) { f.Permutation = true },
		} {
			bad := f
			change(&bad)
			c.Params.Forest = &bad
			if ValidateSpark(t.Context(), c, d) == nil {
				t.Fatal(alg, name)
			}
		}
	}
}

func TestSparkDistinctKMeansCenters(t *testing.T) {
	c, d := sparkExample("logistic")
	c.Algorithm = "kmeans"
	d.LabelKind = "none"
	c.Params = Params{Clusters: 3, Epochs: 10, Tolerance: .0001, Seed: 42, Timeout: 900}
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	d.Rows[0].Weight = 0
	d.Rows[1].X = []float64{0}
	d.Rows[2].X = []float64{math.Copysign(0, -1)}
	d.Rows[3].X = []float64{0}
	if err := ValidateSpark(t.Context(), c, d); err == nil || !strings.Contains(err.Error(), "不同特征向量") {
		t.Fatal(err)
	}
	d.Rows[0].Weight = 1
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
}

func TestHiveCapacityExpansionForbidden(t *testing.T) {
	c, d := sparkExample("rank_lr")
	d.Hive = true
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	if ValidateSparkBenchmark(t.Context(), c, d) == nil {
		t.Fatal("Hive input used as expandable public data")
	}
}

func TestSparkStandaloneSelection(t *testing.T) {
	for _, algorithm := range []string{"variance", "correlation"} {
		t.Run(algorithm, func(t *testing.T) {
			c, d := sparkExample("logistic")
			c.Algorithm = algorithm
			c.Params = Params{Timeout: 300}
			d.LabelKind = "none"
			if algorithm == "correlation" {
				c.Params.Correlation = .95
			}
			if err := ValidateSpark(t.Context(), c, d); err != nil {
				t.Fatal(err)
			}
			// Population variance of training values [1,2,3,4,5] is 2.
			// Values from validation/test would inflate the variance.
			c.Params.Variance = 2
			if err := ValidateSpark(t.Context(), c, d); err == nil || !strings.Contains(err.Error(), "没有通过筛选") {
				t.Fatal("accepted threshold tie", err)
			}
			c.Params.Variance = 1.9
			if err := ValidateSpark(t.Context(), c, d); err != nil {
				t.Fatal(err)
			}
			d.Rows[0].Weight = 0
			if err := ValidateSpark(t.Context(), c, d); err == nil || !strings.Contains(err.Error(), "没有通过筛选") {
				t.Fatal("zero weight row affected variance", err)
			}
			c.Params.Variance = 0
			for _, bad := range []Params{
				{Timeout: 300, Correlation: 1.1},
				{Timeout: 300, Variance: -1},
				{Timeout: 300, Variance: math.Inf(1)},
				{Timeout: 300, Correlation: math.NaN()},
				{Timeout: 300, Selector: "variance"},
				{Timeout: 300, Epochs: 1},
			} {
				c.Params = bad
				if ValidateSpark(t.Context(), c, d) == nil {
					t.Fatal("accepted invalid selector", bad)
				}
			}
			c.Params = Params{Timeout: 300}
			if algorithm == "variance" {
				c.Params.Correlation = .9
			}
			if ValidateSpark(t.Context(), c, d) == nil {
				t.Fatal("wrong correlation parameter")
			}
		})
	}
	c, d := sparkExample("logistic")
	c.Params.Variance = .01
	if ValidateSpark(t.Context(), c, d) == nil {
		t.Fatal("unused threshold accepted by logistic")
	}
}

func TestSparkIsolationConfig(t *testing.T) {
	_, d := sparkExample("logistic")
	d.LabelKind = "none"
	c := forestConfig("isolation_forest")
	c.FeatureVersion = d.VersionID
	f := *c.Params.Forest
	f.Trees, f.Depth, f.MaxSamples = 100, 10, 1024
	c.Params.Forest = &f
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*ForestOptions){
		"trees":         func(f *ForestOptions) { f.Trees++ },
		"depth":         func(f *ForestOptions) { f.Depth++ },
		"max samples":   func(f *ForestOptions) { f.MaxSamples++ },
		"bootstrap":     func(f *ForestOptions) { f.Bootstrap = true },
		"leaf":          func(f *ForestOptions) { f.MinLeaf = 2 },
		"contamination": func(f *ForestOptions) { f.Contamination = 0 },
		"non finite":    func(f *ForestOptions) { f.Contamination = math.NaN() },
		"unlabeled":     func(f *ForestOptions) { f.ReviewBudget = 1 },
		"permutation":   func(f *ForestOptions) { f.Permutation = true },
		"patience":      func(f *ForestOptions) { f.Patience = 1 },
	} {
		bad := f
		change(&bad)
		c.Params.Forest = &bad
		if ValidateSpark(t.Context(), c, d) == nil {
			t.Fatal("accepted invalid isolation setting", name)
		}
	}
	c.Params.Forest = &f
	d.LabelKind = "binary"
	if ValidateSpark(t.Context(), c, d) == nil {
		t.Fatal("missing label review budget")
	}
	c.Params.Forest.ReviewBudget = 2
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	d.Rows[0].Weight = 1.5
	if ValidateSpark(t.Context(), c, d) == nil {
		t.Fatal("accepted non-uniform sample weights")
	}
	d.Rows[0].Weight = 1
	d.Rows[len(d.Rows)-1].Weight = 0
	if ValidateSpark(t.Context(), c, d) == nil {
		t.Fatal("empty weighted test fold")
	}
}

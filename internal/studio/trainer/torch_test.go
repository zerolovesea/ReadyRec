package trainer

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"readyrec/internal/studio/data"
)

func torchExample(key string) (Config, *data.Dataset) {
	c, d := sparkExample("rank_lr")
	c.Algorithm = key
	opts := &TorchOptions{
		Optimizer: "adamw", Scheduler: "none", BatchSize: 128, EmbeddingDim: 64,
		Dropout: .1, Clip: 1, Patience: 2, SequenceLength: 20, Heads: 4, Layers: 2,
		Experts: 4, Temperature: .1, AMP: true, SessionGapMinutes: 30,
		SecondaryWeight: 1, Utility: .5, SceneIndex: -1, Sampling: "observed",
	}
	p := Params{
		Hidden: []int{64, 32}, Torch: opts, Timeout: 900, Epochs: 10, LearningRate: .001,
		L2: .001, Tolerance: .0001, Threshold: .5, Loss: "bce", PositiveWeight: 1,
		Seed: 42, Intercept: true, Routes: []string{},
	}
	if key != "torch_mlp" && key != "torch_regression" {
		p.TopK, p.GroupLimit, p.Pool = 10, 3, 50
	} else {
		d.Recommendation = false
	}
	switch key {
	case "torch_regression":
		p.Loss, p.Threshold, p.PositiveWeight, d.LabelKind = "mse", 0, 0, "regression"
		d.Rows[0].Y = 1.2
	case "torch_dot", "torch_two_tower", "torch_youtube_dnn", "torch_gru4rec",
		"torch_sasrec", "torch_bert4rec", "torch_hgru", "torch_joint",
		"torch_hstu", "torch_generative", "torch_llm4rec":
		p.Loss, p.NegativeRatio, opts.Sampling = "bpr", 2, "uniform"
	case "torch_shared_bottom", "torch_ple", "torch_mmoe", "torch_esmm", "torch_stem", "torch_hinet":
		opts.SecondaryVersion = "feat_2"
	}
	if key == "torch_multiscene" || key == "torch_hinet" {
		opts.SceneIndex = 0
		for i := range d.Rows {
			// Hash operators may produce discrete floating point identifiers.
			d.Rows[i].X[0] = float64(i%2) / 3
		}
	}
	c.Params = p
	return c, d
}

func TestTorchSparkPlans(t *testing.T) {
	for _, key := range []string{
		"torch_mlp", "torch_regression", "torch_dnn", "torch_dot", "torch_two_tower",
		"torch_youtube_dnn", "torch_gru4rec", "torch_sasrec", "torch_bert4rec", "torch_hgru",
		"torch_deepfm", "torch_wide_deep", "torch_dcn", "torch_din", "torch_dien",
		"torch_shared_bottom", "torch_mmoe", "torch_ple", "torch_esmm", "torch_multiscene", "torch_joint",
		"torch_wukong", "torch_stem", "torch_hinet", "torch_hstu", "torch_generative", "torch_llm4rec",
	} {
		t.Run(key, func(t *testing.T) {
			c, d := torchExample(key)
			if !IsTorch(key) || MultiTorch(key) != (c.Params.Torch.SecondaryVersion != "") ||
				SceneTorch(key) != (c.Params.Torch.SceneIndex >= 0) {
				t.Fatal("registry mismatch")
			}
			before, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateSpark(t.Context(), c, d); err != nil {
				t.Fatal(err)
			}
			after, err := json.Marshal(c)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("GPU plan was modified", err)
			}
			if _, err := preflight(t.Context(), c, d); err == nil {
				t.Fatal("local worker accepted a GPU job")
			}
			if err := ValidateSparkBenchmark(t.Context(), c, d); err == nil {
				t.Fatal("non-LR job accepted by fixed LR benchmark")
			}
		})
	}
	if IsTorch("torch_custom") || MultiTorch("torch_multiscene") || IsTorch("mlp") {
		t.Fatal("unexpected algorithm registered")
	}
	c, d := sparkExample("logistic")
	c.Params.Torch = &TorchOptions{}
	if ValidateSpark(t.Context(), c, d) == nil || checkConfig(c, d) == nil {
		t.Fatal("unexpected PyTorch fields accepted")
	}
}

func TestTorchTunableArchitectures(t *testing.T) {
	for _, key := range []string{"torch_wukong", "torch_stem", "torch_hinet", "torch_hstu", "torch_generative", "torch_llm4rec"} {
		t.Run(key, func(t *testing.T) {
			c, d := torchExample(key)
			opts := c.Params.Torch
			opts.EmbeddingDim = 24
			switch key {
			case "torch_wukong":
				c.Params.Hidden, opts.Layers = []int{32}, 3
			case "torch_stem", "torch_hinet":
				c.Params.Hidden, opts.Experts = []int{16, 8}, 3
				opts.SecondaryWeight, opts.Utility = .8, .3
			case "torch_hstu", "torch_generative":
				opts.Heads, opts.Layers, opts.SequenceLength = 3, 4, 16
			case "torch_llm4rec":
				opts.SequenceLength = 32
			}
			if err := ValidateSpark(t.Context(), c, d); err != nil {
				t.Fatal(err)
			}
			if c.Params.Loss == "bpr" {
				c.Params.Loss = "bce"
			} else {
				c.Params.Loss = "bpr"
			}
			if ValidateSpark(t.Context(), c, d) == nil {
				t.Fatal("accepted incompatible loss")
			}
		})
	}
}

func TestTorchRejectsInvalidOptions(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		change    func(*Params)
	}{
		{"missing options", "torch_mlp", func(p *Params) { p.Torch = nil }},
		{"missing hidden", "torch_mlp", func(p *Params) { p.Hidden = nil }},
		{"hidden width", "torch_dnn", func(p *Params) { p.Hidden = []int{257} }},
		{"hidden depth", "torch_dnn", func(p *Params) { p.Hidden = []int{32, 32, 32, 32} }},
		{"fixed hidden", "torch_sasrec", func(p *Params) { p.Hidden = []int{32} }},
		{"frozen decoder width", "torch_llm4rec", func(p *Params) { p.Hidden = []int{16} }},
		{"frozen decoder depth", "torch_llm4rec", func(p *Params) { p.Torch.Layers = 1 }},
		{"hstu head width", "torch_hstu", func(p *Params) { p.Torch.Heads = 3 }},
		{"generative head width", "torch_generative", func(p *Params) { p.Torch.Heads = 5 }},
		{"wukong attention", "torch_wukong", func(p *Params) { p.Torch.Heads = 1 }},
		{"stem missing target", "torch_stem", func(p *Params) { p.Torch.SecondaryVersion = "" }},
		{"stem unused scene", "torch_stem", func(p *Params) { p.Torch.SceneIndex = 0 }},
		{"hinet missing scene", "torch_hinet", func(p *Params) { p.Torch.SceneIndex = -1 }},
		{"hinet missing target", "torch_hinet", func(p *Params) { p.Torch.SecondaryVersion = "" }},
		{"intercept", "torch_dot", func(p *Params) { p.Intercept = false }},
		{"unknown optimizer", "torch_mlp", func(p *Params) { p.Torch.Optimizer = "custom" }},
		{"unknown schedule", "torch_dnn", func(p *Params) { p.Torch.Scheduler = "step" }},
		{"timeout", "torch_mlp", func(p *Params) { p.Timeout = 59 }},
		{"epochs", "torch_deepfm", func(p *Params) { p.Epochs = 101 }},
		{"clip", "torch_joint", func(p *Params) { p.Torch.Clip = -1 }},
		{"patience", "torch_mlp", func(p *Params) { p.Torch.Patience = 101 }},
		{"dropout", "torch_dnn", func(p *Params) { p.Torch.Dropout = math.NaN() }},
		{"batch size", "torch_mlp", func(p *Params) { p.Torch.BatchSize = 1025 }},
		{"tabular embedding", "torch_mlp", func(p *Params) { p.Torch.EmbeddingDim = 32 }},
		{"embedding", "torch_dot", func(p *Params) { p.Torch.EmbeddingDim = 129 }},
		{"hidden temperature", "torch_dnn", func(p *Params) { p.Torch.Temperature = 1 }},
		{"temperature", "torch_joint", func(p *Params) { p.Torch.Temperature = 0 }},
		{"attention", "torch_bert4rec", func(p *Params) { p.Torch.Heads = 3 }},
		{"attention count", "torch_sasrec", func(p *Params) { p.Torch.Heads = 0 }},
		{"hidden heads", "torch_dnn", func(p *Params) { p.Torch.Heads = 1 }},
		{"cross depth", "torch_dcn", func(p *Params) { p.Torch.Layers = 5 }},
		{"session gap", "torch_hgru", func(p *Params) { p.Torch.SessionGapMinutes = 0 }},
		{"hidden gap", "torch_sasrec", func(p *Params) { p.Torch.SessionGapMinutes = 1 }},
		{"sequence length", "torch_din", func(p *Params) { p.Torch.SequenceLength = 101 }},
		{"hidden length", "torch_dcn", func(p *Params) { p.Torch.SequenceLength = 10 }},
		{"experts", "torch_ple", func(p *Params) { p.Torch.Experts = 1 }},
		{"hidden experts", "torch_esmm", func(p *Params) { p.Torch.Experts = 2 }},
		{"missing secondary", "torch_mmoe", func(p *Params) { p.Torch.SecondaryVersion = "" }},
		{"same secondary", "torch_shared_bottom", func(p *Params) { p.Torch.SecondaryVersion = "feat_1" }},
		{"hidden secondary", "torch_multiscene", func(p *Params) { p.Torch.SecondaryVersion = "feat_2" }},
		{"secondary weight", "torch_ple", func(p *Params) { p.Torch.SecondaryWeight = math.Inf(1) }},
		{"utility", "torch_esmm", func(p *Params) { p.Torch.Utility = 2 }},
		{"scene", "torch_multiscene", func(p *Params) { p.Torch.SceneIndex = 1 }},
		{"hidden scene", "torch_esmm", func(p *Params) { p.Torch.SceneIndex = 0 }},
		{"pair loss", "torch_dot", func(p *Params) { p.Loss = "bce" }},
		{"pair sampler", "torch_hgru", func(p *Params) { p.Torch.Sampling = "observed" }},
		{"pair ratio", "torch_joint", func(p *Params) { p.NegativeRatio = 5 }},
		{"pair weight", "torch_sasrec", func(p *Params) { p.PositiveWeight = 2 }},
		{"bce sampler", "torch_din", func(p *Params) { p.Torch.Sampling = "popular" }},
		{"bce ratio", "torch_mlp", func(p *Params) { p.NegativeRatio = 101 }},
		{"bce loss", "torch_dien", func(p *Params) { p.Loss = "mae" }},
		{"regression seed", "torch_regression", func(p *Params) { p.Seed = -1 }},
		{"regression sampling", "torch_regression", func(p *Params) { p.NegativeRatio = 1 }},
		{"huber", "torch_regression", func(p *Params) { p.Loss = "huber" }},
		{"route", "torch_dnn", func(p *Params) { p.Routes = []string{"popular"} }},
		{"pool", "torch_dnn", func(p *Params) { p.Pool = 9 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, d := torchExample(tc.key)
			tc.change(&c.Params)
			if ValidateSpark(t.Context(), c, d) == nil {
				t.Fatal("accepted incompatible options")
			}
		})
	}
}

func TestTorchBPRMaturity(t *testing.T) {
	c, d := torchExample("torch_two_tower")
	for i := range d.Rows {
		d.Rows[i].Y = 1
		d.Rows[i].Weight = 2
		d.Rows[i].Group = ""
	}
	c.Params.Torch.Sampling = "popular"
	c.Params.NegativeRatio = 4
	slices.Reverse(d.Rows)
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal("implicit positives with weighted histories", err)
	}
	rank, _ := torchExample("torch_dnn")
	if ValidateSpark(t.Context(), rank, d) == nil {
		t.Fatal("BCE without a negative")
	}
	for i := range d.Rows {
		if d.Rows[i].Split == "train" {
			d.Rows[i].Known = 5
		}
	}
	if err := ValidateSpark(t.Context(), c, d); err == nil || !strings.Contains(err.Error(), "对照") {
		t.Fatal("candidate at same maturity time", err)
	}
	d.Rows[7].Known = 4
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal("candidate known before a positive", err)
	}
}

func TestTorchCatalogAndBoundaries(t *testing.T) {
	c, d := torchExample("torch_regression")
	c.Params.Loss, c.Params.Huber = "huber", 1
	c.Params.Seed, c.Params.Hidden = math.MaxInt32, []int{2, 256, 2}
	c.Params.Torch.Optimizer, c.Params.Torch.Scheduler = "sgd", "cosine"
	c.Params.Torch.Clip, c.Params.Torch.Patience = 0, 0
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	d.Rows[7].Weight = 0
	if ValidateSpark(t.Context(), c, d) == nil {
		t.Fatal("no positive weight test rows")
	}
	for _, key := range []string{"torch_multiscene", "torch_hinet"} {
		c, d = torchExample(key)
		for i := range d.Rows {
			if d.Rows[i].Split == "train" {
				d.Rows[i].X[0] = 0
			}
		}
		if err := ValidateSpark(t.Context(), c, d); err == nil || !strings.Contains(err.Error(), "2–64") {
			t.Fatal(key, "second scene belongs to holdout", err)
		}
	}
	c, d = torchExample("torch_hgru")
	d.Rows[2].Item = d.Rows[0].Item
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal("repeated item observation with a distinct event", err)
	}
	d.Rows[2].Group = "changed"
	if err := ValidateSpark(t.Context(), c, d); err == nil {
		t.Fatal("catalog group changed")
	}
}

func TestTorchBPRSimultaneousTargets(t *testing.T) {
	_, d := torchExample("torch_dot")
	rows := d.Rows[:4]
	// Alice supplies catalog items A and B. Bob buys A and B at the
	// same instant. The positive pair has no legal control.
	rows[0].Y, rows[1].Y = 0, 0
	rows[2].Y, rows[2].User, rows[2].Item = 1, "bob", "a"
	rows[3].Item, rows[3].Time = "b", rows[2].Time
	if checkTrainingPair(t.Context(), rows) == nil {
		t.Fatal("simultaneous positive used as a negative")
	}
	rows[3].Item = "c"
	if err := checkTrainingPair(t.Context(), rows); err != nil {
		t.Fatal("catalog item B is a legal control", err)
	}
}

func TestTorchFinalSceneCoverage(t *testing.T) {
	c, d := torchExample("torch_multiscene")
	// Alice and Cam finish in an unseen scene. Bob's final training
	// scene has no positive items. Prior scenes still have candidates.
	d.Rows[4].X[0] = 2
	d.Rows[6].X[0], d.Rows[7].X[0] = 99, 99
	blocked := func() {
		t.Helper()
		if err := ValidateSpark(t.Context(), c, d); err == nil || !strings.Contains(err.Error(), "最终推理场景") {
			t.Fatal("accepted an all-empty final batch", err)
		}
	}
	blocked()
	// At a tie, the exchange worker sorts the decimal keys "9" after
	// "10". Only the ninth event selects a scene with an unseen item.
	d.Rows = append(d.Rows,
		data.Sample{ID: "j", User: "alice", Item: "f", X: []float64{1.0 / 3}, Split: "test", Time: 9, Known: 9},
		data.Sample{ID: "k", User: "alice", Item: "f", X: []float64{99}, Split: "test", Time: 9, Known: 9},
	)
	slices.Reverse(d.Rows)
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal("same-time scene order differs from the GPU worker", err)
	}
	d.Rows[0].Time, d.Rows[0].Known = 10, 10
	blocked()
	d.Rows[1].User = "cold"
	if err := ValidateSpark(t.Context(), c, d); err != nil {
		t.Fatal("zero-weight-only subject still receives a cold start query", err)
	}
}

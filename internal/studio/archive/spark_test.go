package archive

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"readyrec/internal/studio/core"
)

func graphSource(t *testing.T) (src, dest, out string) {
	t.Helper()
	root := t.TempDir()
	src, dest, out = filepath.Join(root, "workspace"), filepath.Join(root, "archive"), filepath.Join(root, "history")
	db, err := core.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = os.WriteFile(filepath.Join(src, "instance.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"p_a", "p_b"} {
		job := map[string]any{
			"id": "g_same", "state": "delivered", "preview": [][]string{{"private-sample"}},
			"receipt": map[string]any{"sql": "private-sql", "rows": [][]string{{"private-row"}}},
			"target":  map[string]string{"table": "private-table"}, "attempt": "private-attempt", "decision": "private-note",
			"logs": []string{"private-log"}, "applications": []string{"private-app"}, "error": "private-error",
			"plan": map[string]any{
				"input_digest": "private-input", "worker_digest": "private-worker", "site_digest": "private-site",
				"feature_name": "movie-data", "rows": 100000,
				"config": map[string]any{"name": project + "-movie", "version_name": "v1", "algorithm": "rank_lr", "params": map[string]string{"secret": "private-param"}},
			},
			"metrics":    map[string]float64{"test/ndcg@20": 0.42, "private-measure": 4, "result_rows": 221, "train/loss": 0.7},
			"benchmarks": []map[string]float64{{"round": 2, "private-benchmark": 6, "total_ms": 123}},
		}
		for kind, v := range map[string]any{"spark_graph": job, "spark_plan": "private-plan", "spark_draft": "private-draft", "spark_version": "private-index"} {
			if err = db.Create(t.Context(), project, kind, "g_same", v); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err = db.DB.Exec("INSERT INTO requests VALUES('key','hash',200,'private-cached-response',0)"); err != nil {
		t.Fatal(err)
	}
	return
}

func TestSparkHistoricalModelMetrics(t *testing.T) {
	for _, alg := range []string{"fm", "rank_fm", "mlp", "rank_mlp", "kmeans", "forest_classifier", "forest_regressor"} {
		h := SparkHistory{ID: "g_masked", State: "trained", Algorithm: alg, Rows: 100000, Metrics: map[string]float64{
			"test/mean_distance": 1, "train/importance_31": 0.4, "train/trees": 10, "train/parameters": 32,
			"train/importance_32": 0, "train/importance_private_name": 0,
		}}
		if err := h.sanitize("p_test", h.ID); err != nil || len(h.Metrics) != 4 || h.Metrics["train/importance_31"] != 0.4 {
			t.Fatal(alg, err)
		}
	}
}

func TestSparkHiveGraphArchive(t *testing.T) {
	src, dest, out := graphSource(t)
	ctx := t.Context()
	db, err := core.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	job := map[string]any{
		"id": "g_same", "state": "trained",
		"plan": map[string]any{"config": map[string]string{"algorithm": "forest_classifier"}, "rows": 43, "hive": true},
	}
	if err = db.Put(ctx, "p_a", "spark_graph", "g_same", job); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	sum, err := Transfer(ctx, "snapshot", src, dest, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Transfer(ctx, "restore", dest, out, sum); err != nil {
		t.Fatal(err)
	}
	history, err := core.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	items, err := SparkEvidence(ctx, history.DB, "p_a")
	if err != nil || len(items) != 1 || !items[0].Hive || items[0].Rows != 43 {
		t.Fatal(items, err)
	}
	h := items[0]
	h.Benchmarks = []map[string]float64{{"rows": 100000}}
	if h.sanitize("p_a", h.ID) == nil {
		t.Fatal("accepted replicated Hive data")
	}
	h.Benchmarks, h.Hive = nil, false
	if h.sanitize("p_a", h.ID) == nil {
		t.Fatal("accepted unregistered public resource tier")
	}
}

func TestSparkHistoricalProjection(t *testing.T) {
	src, dest, out := graphSource(t)
	hash, err := Transfer(t.Context(), "snapshot", src, dest, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dest, "studio.db"))
	if err != nil || bytes.Contains(raw, []byte("private-")) {
		t.Fatal("private fields in archived pages", err)
	}
	if _, err = Transfer(t.Context(), "restore", dest, out, hash); err != nil {
		t.Fatal(err)
	}
	db, err := core.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if !db.HistoryOnly {
		t.Fatal("unexpected live workspace")
	}
	for _, p := range []string{"p_a", "p_b"} {
		items, err := SparkEvidence(t.Context(), db.DB, p)
		if err != nil || len(items) != 1 {
			t.Fatal(err, len(items))
		}
		h := items[0]
		if h.Name != p+"-movie" || h.ID != "g_same" || h.State != "delivered" || h.FeatureName != "movie-data" ||
			h.Metrics["test/ndcg@20"] != .42 || h.Metrics["result_rows"] != 221 || len(h.Benchmarks) != 1 || h.Benchmarks[0]["total_ms"] != 123 {
			t.Fatal(h)
		}
	}
	var n int
	if err = db.DB.QueryRow("SELECT count(*) FROM resources WHERE kind IN ('spark_graph','spark_plan','spark_version','spark_draft')").Scan(&n); err != nil || n != 0 {
		t.Fatal("executable metadata present", err, n)
	}
	live, err := core.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	var original json.RawMessage
	if err = live.Get(t.Context(), "p_a", "spark_graph", "g_same", &original); err != nil || !bytes.Contains(original, []byte("private-sample")) {
		t.Fatal("source changed", err)
	}
}

func TestSparkUnresolvedSnapshot(t *testing.T) {
	src, dest, _ := graphSource(t)
	for _, state := range []string{"training", "predicting", "checking", "writing", "benchmarking", "unknown", "unrecognized", ""} {
		db, err := core.Open(src)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.DB.Exec("UPDATE resources SET body=json_set(CAST(body AS TEXT),'$.state',?) WHERE project='p_b' AND kind='spark_graph'", state); err != nil {
			t.Fatal(err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err = Transfer(t.Context(), "snapshot", src, dest, ""); err == nil || !strings.Contains(err.Error(), "Spark") {
			t.Fatal("unresolved state archived", state, err)
		}
		if _, err = os.Stat(dest); !os.IsNotExist(err) {
			t.Fatal("staging not removed")
		}
	}
}

func TestSparkRestoreRejectsExecutableRecords(t *testing.T) {
	for name, change := range map[string]string{
		"raw":           "kind='spark_graph'",
		"draft":         "kind='spark_draft'",
		"active":        "body=json_set(CAST(body AS TEXT),'$.state','training')",
		"receipt":       "body=json_set(CAST(body AS TEXT),'$.receipt','private')",
		"metric":        "body=json_set(CAST(body AS TEXT),'$.metrics.unapproved',123)",
		"mismatched id": "id='g_different'",
	} {
		t.Run(name, func(t *testing.T) {
			src, dest, out := graphSource(t)
			if _, err := Transfer(t.Context(), "snapshot", src, dest, ""); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dest, "studio.db")
			db, err := database(path, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("UPDATE resources SET " + change + " WHERE kind='spark_history'"); err != nil {
				t.Fatal(err)
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			// A matching manifest alone cannot turn historical evidence into a job.
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(manifest{Version: 1, Entries: []entry{{"studio.db", checksum(b)}}})
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dest, "manifest.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = Transfer(t.Context(), "restore", dest, out, checksum(raw)); err == nil || !strings.Contains(err.Error(), "Spark") {
				t.Fatal("unsanitized history accepted", err)
			}
			if _, err = os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("staging not removed")
			}
		})
	}
}

func TestSparkIsolationAggregates(t *testing.T) {
	h := SparkHistory{ID: "g_iso", State: "trained", Algorithm: "isolation_forest", Hive: true, Rows: 432, Metrics: map[string]float64{
		"train/samples": 100, "train/mean_score": .5, "model/threshold": .41, "train/flag_rate": .05, "test/review_count": 10, "test/precision@100000": .25,
		"valid/recall@2500": .85, "test/average_precision": .8, "valid/mean_score": .4, "test/p95": .81,
		"valid/precision@100001": 0, "test/recall@001": 0, "train/score_private": 0, "model/raw": 0, "test/precision@private": 0,
	}}
	if err := h.sanitize("p", h.ID); err != nil || len(h.Metrics) != 10 {
		t.Fatal(h.Metrics, err)
	}
	h.Algorithm = "rank_lr"
	if err := h.sanitize("p", h.ID); err != nil || len(h.Metrics) != 0 {
		t.Fatal(h.Metrics, err)
	}
}

func TestSparkSelectionAggregates(t *testing.T) {
	for _, algorithm := range []string{"variance", "correlation"} {
		h := SparkHistory{ID: "g_selection", State: "trained", Algorithm: algorithm, Hive: true, Rows: 432, Metrics: map[string]float64{
			"train/input_width": 32, "train/selected": 2, "train/retention": .0625, "train/selected_0": 1, "train/selected_31": 1,
			"train/selected_32": 1, "train/selected_01": 1, "train/selected_private": 0, "test/selected": 2,
		}}
		if err := h.sanitize("p", h.ID); err != nil || len(h.Metrics) != 5 {
			t.Fatal(h.Metrics, err)
		}
		h.State = "predicted"
		if h.sanitize("p", h.ID) == nil {
			t.Fatal("standalone selection accepted prediction state")
		}
	}
}

func TestTorchAggregateScope(t *testing.T) {
	for _, algo := range []string{
		"torch_mlp", "torch_regression", "torch_dnn", "torch_dot", "torch_two_tower",
		"torch_youtube_dnn", "torch_gru4rec", "torch_sasrec", "torch_bert4rec", "torch_hgru",
		"torch_deepfm", "torch_wide_deep", "torch_dcn", "torch_din", "torch_dien",
		"torch_shared_bottom", "torch_mmoe", "torch_ple", "torch_esmm", "torch_multiscene", "torch_joint",
		"torch_wukong", "torch_stem", "torch_hinet", "torch_hstu", "torch_generative", "torch_llm4rec",
	} {
		t.Run(algo, func(t *testing.T) {
			h := SparkHistory{ID: "g_gpu", State: "trained", Algorithm: algo, Rows: 100000, Metrics: map[string]float64{
				"epochs": 4, "best_epoch": 3, "gpu_memory_mb": 84, "parameters": 142,
				"valid/loss": .3, "test/ndcg@20": .62, "train/pairs": 56, "train/actual_ratio": 1.3,
				"valid/primary_loss": .39, "test/gauc_excluded": 4, "train/empty_groups": 4, "test/cold": 1,
				"valid/secondary/labeled": 60, "test/secondary/maturity": .95, "test/secondary/gauc": .83,
				"test/scene_65/auc": .9, "valid/scene_1/ece": .1, "train/scene_2/rows": 32,
				"train/scene_1/rows": 1, "valid/scene_0/auc": 1, "valid/scene_66/auc": 1,
				"test/scene_02/loss": 1, "test/scene_private/auc": 1, "test/secondary/private": 1,
				"train/secondary/loss": 1, "device": 1, "private": 1, "train/scene_2/auc": 1,
			}}
			if err := h.sanitize("p", h.ID); err != nil {
				t.Fatal(err)
			}
			want := 12
			if algo == "torch_multiscene" || algo == "torch_hinet" {
				want += 3
				if h.Metrics["test/scene_65/auc"] != .9 || h.Metrics["valid/scene_1/ece"] != .1 || h.Metrics["train/scene_2/rows"] != 32 {
					t.Fatal(h.Metrics)
				}
			}
			switch algo {
			case "torch_shared_bottom", "torch_mmoe", "torch_ple", "torch_esmm", "torch_stem", "torch_hinet":
				want += 3
				if h.Metrics["test/secondary/maturity"] != .95 || h.Metrics["valid/secondary/labeled"] != 60 || h.Metrics["test/secondary/gauc"] != .83 {
					t.Fatal(h.Metrics)
				}
			}
			if len(h.Metrics) != want {
				t.Fatal(h.Metrics)
			}
			h.Rows = 1000000
			if h.sanitize("p", h.ID) == nil {
				t.Fatal("replicated GPU workload accepted")
			}
			h.Rows, h.State = 100000, "benchmarked"
			if h.sanitize("p", h.ID) == nil {
				t.Fatal("GPU benchmark accepted")
			}
		})
	}
	h := SparkHistory{ID: "g_bad", State: "trained", Algorithm: "torch_custom", Rows: 100000}
	if h.sanitize("p", h.ID) == nil {
		t.Fatal("unregistered algorithm accepted")
	}
	h.Algorithm = "rank_lr"
	h.Metrics = map[string]float64{"epochs": 1, "gpu_memory_mb": 3, "valid/secondary/loss": .2, "test/scene_1/loss": .3}
	if err := h.sanitize("p", h.ID); err != nil || len(h.Metrics) != 0 {
		t.Fatal(err, h.Metrics)
	}
}

func TestTorchArchiveRoundTrip(t *testing.T) {
	src, dest, out := graphSource(t)
	ctx := t.Context()
	db, err := core.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	job := map[string]any{
		"id": "g_same", "state": "delivered",
		"plan": map[string]any{
			"rows": 813, "hive": true, "gpu": map[string]string{"device": "private-device", "site_digest": "private-site"},
			"config": map[string]any{"algorithm": "torch_esmm", "params": map[string]string{"secondary_version": "private-label"}},
		},
		"torch":   map[string]any{"device": "private-device", "epochs": []map[string]float64{{"private-progress": 1}}},
		"metrics": map[string]float64{"test/secondary/ece": .01, "valid/brier": .25, "best_epoch": 3, "gpu_memory_mb": 42, "test/secondary/private-id": 8},
	}
	if err = db.Put(ctx, "p_a", "spark_graph", "g_same", job); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	hash, err := Transfer(ctx, "snapshot", src, dest, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dest, "studio.db"))
	if err != nil || bytes.Contains(raw, []byte("private-")) {
		t.Fatal("private GPU fields in historical pages", err)
	}
	if _, err = Transfer(ctx, "restore", dest, out, hash); err != nil {
		t.Fatal(err)
	}
	history, err := core.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	records, err := SparkEvidence(ctx, history.DB, "p_a")
	if err != nil || len(records) != 1 {
		t.Fatal(err, records)
	}
	h := records[0]
	if h.Algorithm != "torch_esmm" || !h.Hive || h.Rows != 813 || len(h.Metrics) != 4 ||
		h.Metrics["test/secondary/ece"] != .01 || h.Metrics["gpu_memory_mb"] != 42 {
		t.Fatal(h)
	}
}

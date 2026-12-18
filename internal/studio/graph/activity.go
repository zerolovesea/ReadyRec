package graph

import (
	"encoding/json"
	"net/http"
	"regexp"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/trainer"
)

// activityItem is deliberately a projection. Watching a task never needs
// launch configuration, logs, samples, receipts, or a new probe of the cluster.
type activityItem struct {
	ID        string               `json:"id"`
	Engine    string               `json:"engine"`
	Name      string               `json:"name"`
	Version   string               `json:"version"`
	Algorithm string               `json:"algorithm"`
	State     string               `json:"state"`
	Active    bool                 `json:"active"`
	Snapshot  bool                 `json:"snapshot,omitempty"`
	Updated   time.Time            `json:"updated_at"`
	Step      int                  `json:"step"`
	Total     int                  `json:"total"`
	Unit      string               `json:"unit,omitempty"`
	Series    map[string][]float64 `json:"series"`
}

var rankingMetric = regexp.MustCompile(`^(test|valid)/(recall|ndcg|hr|mrr|map)@[1-9][0-9]{0,2}$`)

var watchedMetrics = []string{
	"train/loss", "train/auc", "train/accuracy", "train/recall", "train/rmse",
	"valid/loss", "valid/auc", "valid/accuracy", "valid/rmse",
	"test/auc", "test/recall", "test/ndcg", "test/recall_at_k", "test/ndcg_at_k",
	"test/rmse", "test/accuracy", "test/coverage", "train/trees", "train/retention",
	"gpu_memory_mb", "rows_per_second", "result_rows", "fit_ms", "index/items",
}

func (a *activityItem) readLocal(run trainer.Run) {
	a.Engine, a.Name, a.Version, a.Algorithm = "local", run.Name, run.VersionName, run.Algorithm
	a.State = run.State
	for _, key := range watchedMetrics {
		if values := run.Metrics[key]; len(values) > 0 {
			a.Series[key] = values[max(0, len(values)-48):]
		}
	}
	for key, values := range run.Metrics {
		if rankingMetric.MatchString(key) && len(values) > 0 {
			a.Series[key] = values[max(0, len(values)-48):]
		}
	}
	switch {
	case run.Params.Search != nil:
		a.Total, a.Unit = len(run.Trials), "组"
		for _, trial := range run.Trials {
			if trial.State == "succeeded" || trial.State == "failed" {
				a.Step++
			}
		}
	case run.Params.Forest != nil:
		a.Total, a.Unit = run.Params.Forest.Trees, "棵"
		if trees := run.Metrics["train/trees"]; len(trees) > 0 {
			a.Step = int(trees[len(trees)-1])
		}
	case run.Params.Epochs > 0 && len(run.Metrics["train/loss"]) > 0:
		a.Step, a.Total, a.Unit = len(run.Metrics["train/loss"]), run.Params.Epochs, "轮"
	}
}

func (a *activityItem) readCluster(j Job) {
	cfg := j.Plan.Config
	a.Engine, a.Name, a.Version, a.Algorithm = "spark", cfg.Name, cfg.VersionName, cfg.Algorithm
	a.State, a.Snapshot = j.State, j.Plan.Snapshot != nil
	if a.Snapshot {
		j = j.snapshotView()
	}
	progress := j.Torch
	switch {
	case j.Phase == "benchmark" && !a.Snapshot:
		a.Step, a.Total, a.Unit = len(j.Benchmarks), 27, "轮"
	case len(j.NodeRuns) > 0 && !a.Snapshot && (j.Phase == "train" || j.Phase == "predict"):
		a.Total, a.Unit = len(j.NodeRuns), "节点"
		for _, node := range j.NodeRuns {
			if j.Phase == "train" && node.State == "trained" || j.Phase == "predict" && node.State == "predicted" {
				a.Step++
			}
			if node.State == "training" && node.Torch != nil {
				progress = node.Torch
			}
		}
	case j.Phase == "train" && progress != nil && len(progress.Epochs) > 0:
		a.Step, a.Total, a.Unit = int(progress.Epochs[len(progress.Epochs)-1]["epoch"]), cfg.Params.Epochs, "轮"
	}
	for _, key := range watchedMetrics {
		if progress != nil {
			for _, row := range progress.Epochs[max(0, len(progress.Epochs)-48):] {
				if v, ok := row[key]; ok {
					a.Series[key] = append(a.Series[key], v)
				}
			}
		}
		if v, ok := j.Metrics[key]; ok && len(a.Series[key]) == 0 {
			a.Series[key] = []float64{v}
		}
	}
}

func (s *service) activity(w http.ResponseWriter, r *http.Request) {
	// Include all active work even if newer jobs have since finished.
	const query = `WITH recent AS (
		SELECT rowid, row_number() OVER (ORDER BY updated_us DESC, id DESC) AS recency,
			json_extract(CAST(body AS TEXT),'$.state') IN
				('queued','preparing','running','validating','cancelling','training','predicting','writing','checking','benchmarking') AS active
		FROM resources WHERE project=? AND kind IN ('run','spark_graph')
	) SELECT kind,id,updated_us,active,body FROM recent JOIN resources ON resources.rowid=recent.rowid
	WHERE active OR recency <= 8 ORDER BY active DESC,recency`
	fail := func() { core.Error(w, 503, "READ", "暂时无法读取任务动态。") }
	rows, err := s.st.DB.QueryContext(r.Context(), query, r.PathValue("project_id"))
	if err != nil {
		fail()
		return
	}
	defer rows.Close()
	items := []activityItem{}
	for rows.Next() {
		a := activityItem{Series: map[string][]float64{}}
		var k string
		var updated int64
		var raw []byte
		if rows.Scan(&k, &a.ID, &updated, &a.Active, &raw) != nil {
			fail()
			return
		}
		a.Updated = time.UnixMicro(updated).UTC()
		if k == "run" {
			var run trainer.Run
			if json.Unmarshal(raw, &run) != nil {
				fail()
				return
			}
			a.readLocal(run)
		} else {
			var job Job
			if json.Unmarshal(raw, &job) != nil {
				fail()
				return
			}
			a.readCluster(job)
		}
		items = append(items, a)
	}
	if rows.Err() != nil {
		fail()
		return
	}
	core.JSON(w, 200, map[string]any{"items": items})
}

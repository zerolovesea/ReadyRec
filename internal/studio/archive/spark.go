package archive

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"time"

	"readyrec/internal/studio/trainer"
)

// SparkHistory contains evidence only. It is deliberately not a graph.Job:
// a restored workspace cannot resume, approve or resubmit this resource.
type SparkHistory struct {
	ID          string               `json:"id"`
	State       string               `json:"state"`
	Name        string               `json:"name"`
	VersionName string               `json:"version_name"`
	Algorithm   string               `json:"algorithm"`
	FeatureName string               `json:"feature_name"`
	Rows        int                  `json:"rows"`
	Hive        bool                 `json:"hive,omitempty"`
	Created     time.Time            `json:"created_at"`
	Updated     time.Time            `json:"updated_at"`
	Metrics     map[string]float64   `json:"metrics"`
	Benchmarks  []map[string]float64 `json:"benchmarks,omitempty"`
}

// Metric names are untrusted strings too. Only retain known numeric aggregates.
var sparkMeasure = regexp.MustCompile(`^(?:(?:check_|deliver_)?(?:rows|train_rows|valid_rows|test_rows|subjects|result_rows|short|empty|algorithm|round|` +
	`tasks|retries|peak_execution_memory_bytes|peak_heap_bytes|spill_bytes|shuffle_read_bytes|shuffle_write_bytes|executor_cpu_ms|max_task_ms|mean_task_ms|features_ms|fit_ms|predict_ms|total_ms)|` +
	`index/(?:items|subjects)|train/(?:dimensions|input_width|epochs|positives|negatives|parameters|trees|clusters|subsampling_rate|importance_(?:[0-9]|[12][0-9]|3[01]))|` +
	`(?:train|valid|test)/(?:weight|rows|loss|auc|logloss|accuracy|tp|fp|fn|tn|precision|recall|f1|mse|rmse|mae|r2|within_ss|mean_distance)|` +
	`(?:valid|test)/(?:subjects|coverage|excluded|(?:recall|hr|mrr|ndcg|map)@(?:[1-9]|1[0-9]|20)))$`)

var sparkAnomaly = regexp.MustCompile(`^(?:model/threshold|train/(?:samples|flag_rate|mean_score)|` +
	`(?:valid|test)/(?:mean_score|p50|p95|min_score|max_score|flag_rate|review_count|average_precision|(?:precision|recall)@(?:[1-9][0-9]{0,4}|100000)))$`)

var sparkSelection = regexp.MustCompile(`^train/(?:retention|selected(?:_(?:[0-9]|[12][0-9]|3[01]))?)$`)

// Only the final numeric aggregates are archived. A scene suffix is the
// dictionary ordinal (1 = unknown, 2–65 = training scenes), never a source key.
const torchBinary = `loss|logloss|auc|tp|fp|fn|tn|accuracy|precision|recall|f1|brier|ece`

var torchSummary = regexp.MustCompile(`^(?:epochs|best_epoch|parameters|gpu_memory_mb|predictions|` +
	`train/(?:pairs|empty_groups|actual_ratio)|` +
	`(?:valid|test)/(?:primary_loss|labeled|maturity|gauc|gauc_excluded|brier|ece|cold|no_positives|empty))$`)
var torchSecondary = regexp.MustCompile(`^(?:valid|test)/secondary/(?:labeled|maturity|gauc|gauc_excluded|` + torchBinary + `)$`)
var torchScene = regexp.MustCompile(`^(?:train/scene_(?:[2-9]|[1-5][0-9]|6[0-5])/rows|` +
	`(?:valid|test)/scene_(?:[1-9]|[1-5][0-9]|6[0-5])/(?:rows|` + torchBinary + `))$`)

func (h *SparkHistory) sanitize(project, id string) error {
	if !component.MatchString(project) || !component.MatchString(id) || h.ID != id ||
		!slices.Contains([]string{"trained", "approved", "predicted", "published", "delivered", "benchmarked", "rejected", "failed", "cancelled"}, h.State) {
		return errors.New("请先核对未结束或状态未知的 Spark 作业")
	}
	validSize := slices.Contains([]int{100000, 1000000, 1800000}, h.Rows) && len(h.Benchmarks) <= 27
	if h.Hive {
		validSize = h.Rows > 0 && h.Rows <= 100000 && len(h.Benchmarks) == 0 && h.State != "benchmarked"
	}
	torch := trainer.IsTorch(h.Algorithm)
	if torch {
		validSize = validSize && h.Rows <= 100000 && len(h.Benchmarks) == 0 && h.State != "benchmarked"
	}
	selection := h.Algorithm == "variance" || h.Algorithm == "correlation"
	if selection && (len(h.Benchmarks) != 0 || slices.Contains([]string{"predicted", "published", "delivered", "benchmarked"}, h.State)) {
		return errors.New("独立特征筛选不能包含预测、交付或容量验收结果")
	}
	if !validSize || !torch && !slices.Contains([]string{"popular", "content", "itemcf", "hybrid", "rank_lr", "logistic", "linear", "fm", "rank_fm", "mlp", "rank_mlp", "kmeans", "forest_classifier", "forest_regressor", "variance", "correlation", "isolation_forest"}, h.Algorithm) {
		return errors.New("无效的 Spark 历史记录")
	}
	if h.Metrics == nil {
		h.Metrics = map[string]float64{}
	}
	prune := func(m map[string]float64) {
		for name := range m {
			if sparkMeasure.MatchString(name) || h.Algorithm == "isolation_forest" && sparkAnomaly.MatchString(name) || selection && sparkSelection.MatchString(name) {
				continue
			}
			if torch && (torchSummary.MatchString(name) ||
				trainer.MultiTorch(h.Algorithm) && torchSecondary.MatchString(name) ||
				h.Algorithm == "torch_multiscene" && torchScene.MatchString(name)) {
				continue
			}
			delete(m, name)
		}
	}
	prune(h.Metrics)
	for _, m := range h.Benchmarks {
		prune(m)
	}
	return nil
}

// Read the locked source but only update the private copy. Preserve both the
// project and the original ordering; identifiers are never looked up globally.
func projectSpark(ctx context.Context, source, copyDB *sql.DB) error {
	rows, err := source.QueryContext(ctx, "SELECT project,id,body FROM resources WHERE kind='spark_graph'")
	if err != nil {
		return err
	}
	defer rows.Close()
	tx, err := copyDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for rows.Next() {
		var project, id string
		var body []byte
		var job struct {
			SparkHistory
			Plan struct {
				Config struct {
					Name      string `json:"name"`
					Version   string `json:"version_name"`
					Algorithm string `json:"algorithm"`
				} `json:"config"`
				Feature string `json:"feature_name"`
				Rows    int    `json:"rows"`
				Hive    bool   `json:"hive"`
			} `json:"plan"`
		}
		if rows.Scan(&project, &id, &body) != nil || json.Unmarshal(body, &job) != nil {
			return errors.New("无法读取 Spark 作业状态")
		}
		h, c := job.SparkHistory, job.Plan.Config
		h.Name, h.VersionName, h.Algorithm = c.Name, c.Version, c.Algorithm
		h.FeatureName, h.Rows, h.Hive = job.Plan.Feature, job.Plan.Rows, job.Plan.Hive
		if err = h.sanitize(project, id); err != nil {
			return err
		}
		raw, err := json.Marshal(h)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "UPDATE resources SET kind='spark_history', body=? WHERE project=? AND kind='spark_graph' AND id=?", raw, project, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.New("Spark 作业快照不一致")
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

// Validate both restored files and subsequent HTTP reads. Re-encoding rejects
// extra fields, unapproved metric names and duplicate JSON keys in an archive.
func scanSpark(rows *sql.Rows) (SparkHistory, error) {
	var project, kind, id string
	var raw []byte
	var h SparkHistory
	invalid := errors.New("历史副本不能包含可执行的 Spark 作业或私有回执")
	if rows.Scan(&project, &kind, &id, &raw) != nil || kind != "spark_history" ||
		json.Unmarshal(raw, &h) != nil || h.sanitize(project, id) != nil {
		return SparkHistory{}, invalid
	}
	b, err := json.Marshal(h)
	if err != nil || !bytes.Equal(raw, b) {
		return SparkHistory{}, invalid
	}
	return h, nil
}

func checkSparkHistory(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "SELECT project,kind,id,body FROM resources WHERE kind IN ('spark_history','spark_graph','spark_plan','spark_version','spark_draft') OR "+extensionRun)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if _, err = scanSpark(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// SparkEvidence returns only sealed evidence belonging to one historical project.
func SparkEvidence(ctx context.Context, db *sql.DB, project string) ([]SparkHistory, error) {
	rows, err := db.QueryContext(ctx, "SELECT project,kind,id,body FROM resources WHERE project=? AND kind='spark_history' ORDER BY created_us DESC,id DESC", project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]SparkHistory, 0)
	for rows.Next() {
		item, err := scanSpark(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

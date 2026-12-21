// Package graph drives immutable, project-bound Studio jobs on a trusted Spark gateway.
package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/trainer"
)

// Request specifies the training graph and requested executor resources.
type Request struct {
	Cascade   *Cascade       `json:"cascade,omitempty"`
	Config    trainer.Config `json:"config"`
	Rows      int            `json:"rows"`
	Executors int            `json:"executors"`
	Cores     int            `json:"cores"`
	Memory    int            `json:"memory_mb"`
}

// Plan seals a validated request, input and worker digests until its expiration.
type Plan struct {
	NodeGPUs map[string]*GPUInfo `json:"node_gpus,omitempty"`
	GPU      *GPUInfo            `json:"gpu,omitempty"`
	Snapshot *Snapshot           `json:"snapshot,omitempty"`
	Request
	ID          string         `json:"id"`
	Digest      string         `json:"digest"`
	FeatureName string         `json:"feature_name"`
	Columns     []string       `json:"columns"`
	Signature   string         `json:"signature"`
	Input       string         `json:"input_digest"`
	Worker      string         `json:"worker_digest"`
	Site        string         `json:"site_digest"`
	Expires     time.Time      `json:"expires"`
	Operators   []string       `json:"operators"`
	Folds       map[string]int `json:"folds,omitempty"`
	Hive        bool           `json:"hive,omitempty"`
}

// Target describes a permitted output schema and its partition keys.
type Target struct {
	Sink       string   `json:"sink"`
	Database   string   `json:"database"`
	Table      string   `json:"table"`
	Columns    []string `json:"columns"`
	Partitions []string `json:"partitions"`
}

// Destination selects the sink and partition for one delivery.
type Destination struct {
	Sink   string `json:"sink,omitempty"`
	Date   string `json:"date,omitempty"`
	Scene  string `json:"scene,omitempty"`
	Format string `json:"format,omitempty"`
}

// Action binds a state change to the reviewed revision and digest.
type Action struct {
	Revision int    `json:"revision"`
	Digest   string `json:"digest"`
	Reason   string `json:"reason,omitempty"`
	Destination
}

// Receipt records the verified output count and read-back evidence.
type Receipt struct {
	Destination
	DeliveryID string     `json:"delivery_id"`
	SQL        string     `json:"sql"`
	Count      int64      `json:"row_count"`
	Subjects   int64      `json:"subjects"`
	Rows       [][]string `json:"rows"`
	Verified   time.Time  `json:"verified_at"`
}
type metrics = map[string]float64

// Job exposes graph progress and delivery evidence without gateway credentials.
type Job struct {
	NodeRuns     []NodeRun      `json:"node_runs,omitempty"`
	Torch        *TorchProgress `json:"torch,omitempty"`
	ID           string         `json:"id"`
	Plan         Plan           `json:"plan"`
	State        string         `json:"state"`
	Stage        string         `json:"stage,omitempty"`
	Phase        string         `json:"phase"`
	Cancel       bool           `json:"cancel"`
	Revision     int            `json:"revision"`
	Digest       string         `json:"digest"`
	Created      time.Time      `json:"created_at"`
	Updated      time.Time      `json:"updated_at"`
	Error        string         `json:"error"`
	Logs         []string       `json:"logs"`
	Metrics      metrics        `json:"metrics"`
	Applications []string       `json:"applications"`
	Targets      []Target       `json:"targets"`
	Receipt      *Receipt       `json:"receipt,omitempty"`
	Preview      [][]string     `json:"preview,omitempty"`
	Benchmarks   []metrics      `json:"benchmarks,omitempty"`
	ModelDigest  string         `json:"model_digest,omitempty"`
	OutputDigest string         `json:"output_digest,omitempty"`
	Decision     string         `json:"decision,omitempty"`
	ApprovalTime *time.Time     `json:"approved_at,omitempty"`
	Generation   int            `json:"generation,omitempty"`
}
type record struct {
	Cursor          int            `json:"cursor,omitempty"`
	Artifacts       []nodeArtifact `json:"node_artifacts,omitempty"`
	candidates      *candidateStep
	candidateDigest string
	Job
	Attempt     string      `json:"attempt"`
	AttemptApp  string      `json:"attempt_app,omitempty"`
	RemoteSeen  bool        `json:"remote_seen,omitempty"`
	TrainID     string      `json:"train_id"`
	PredictID   string      `json:"predict_id"`
	DeliveryID  string      `json:"delivery_id"`
	Target      Target      `json:"target"`
	Destination Destination `json:"destination"`
	Started     time.Time   `json:"started_at"`
}

var (
	sceneRE = regexp.MustCompile("^[a-z][a-z0-9_]{0,31}$")
	hashRE  = regexp.MustCompile("^[a-f0-9]{64}$")
	idRE    = regexp.MustCompile("^[a-z]_[a-f0-9]{32}$")
	appRE   = regexp.MustCompile("^application_[0-9]+_[0-9]+$")
)

func hash(b []byte) string { d := sha256.Sum256(b); return hex.EncodeToString(d[:]) }
func digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return hash(b)
}
func (p Plan) sealed() string { p.Digest = ""; return digest(p) }
func (j *record) log(msg string) {
	j.Updated = time.Now().UTC()
	j.Logs = append(j.Logs, j.Updated.Format(time.RFC3339)+" · "+msg)
	if len(j.Logs) > 100 {
		j.Logs = j.Logs[len(j.Logs)-100:]
	}
}
func (j *record) active() bool {
	return slices.Contains([]string{"training", "predicting", "writing", "checking", "benchmarking", "unknown"}, j.State)
}
func (j *record) start(phase string) {
	retry := j.Phase == phase && (j.State == "failed" || j.State == "cancelled")
	j.Error = ""
	j.Attempt = core.ID("a")
	j.AttemptApp = ""
	j.Stage = ""
	if phase == "train" {
		j.Torch = nil
	}
	j.RemoteSeen = false
	if phase == "benchmark" {
		j.Benchmarks = nil
	}
	j.Phase = phase
	j.Started = time.Now().UTC()
	j.Cancel = false
	j.State = map[string]string{"train": "training", "predict": "predicting", "deliver": "writing", "check": "checking", "benchmark": "benchmarking"}[phase]
	if j.isNodePhase() {
		j.beginNodes(retry)
	} else if j.Plan.Snapshot != nil {
		j.log("已登记快照训练 · " + j.Attempt + " · PyTorch GPU")
	} else {
		j.log("已登记 " + phase + " · " + j.Attempt + " · YARN default")
	}
}
func validate(req Request) error {
	c := req.Config
	p := c.Params
	if (req.Rows < 1 || req.Rows > 100000 && req.Rows != 1000000 && req.Rows != 1800000) || req.Executors < 1 || req.Executors > 2 || req.Cores < 1 || req.Cores > 2 || (req.Memory != 1024 && req.Memory != 2048) {
		return errors.New("请选择登记的容量档和资源范围")
	}
	if !trainer.IsTorch(c.Algorithm) && !slices.Contains([]string{"popular", "content", "itemcf", "hybrid", "rank_lr", "logistic", "linear", "mlp", "rank_mlp", "fm", "rank_fm", "kmeans", "forest_classifier", "forest_regressor", "isolation_forest", "variance", "correlation"}, c.Algorithm) || p.Search != nil || p.Selector != "" || p.Epochs > 200 {
		return errors.New("此 Spark 执行器不支持所选算法、搜索或筛选器，迭代上限为 200")
	}
	if p.Timeout < 60 {
		return errors.New("Spark 训练时限至少为 60 秒，请预留排队时间")
	}
	return nil
}
func newJob(plan Plan, site site, benchmark bool) record {
	id := core.ID("g")
	now := time.Now().UTC()
	suffix := id[2:26]
	makeTarget := func(s string, cols []string, d string) Target {
		return Target{s, site.Database, site.Prefix + "_" + s + "_" + suffix, append(cols, "score", "reason", "model_id", "build_id", "generation"), []string{d, "scene", "delivery_id"}}
	}
	j := record{Job: Job{ID: id, Plan: plan, Digest: plan.Digest, Revision: 1, Created: now, Metrics: metrics{}, Applications: []string{}, Targets: []Target{}}}
	if plan.Snapshot == nil && !benchmark {
		j.Targets = []Target{
			makeTarget("user", []string{"user_id", "course_id", "ranking"}, "biz_date"),
			makeTarget("detail", []string{"seed_id", "item_id", "pos"}, "dt"),
		}
	}
	if benchmark && plan.Snapshot == nil {
		j.start("benchmark")
	} else {
		j.start("train")
	}
	return j
}

func (p Plan) selection() bool {
	return p.Config.Algorithm == "variance" || p.Config.Algorithm == "correlation"
}

func (j *record) apply(action string, a Action) error {
	if !j.boundNodes() {
		return errors.New("模型链路与封存的节点摘要不一致")
	}
	if j.Plan.Snapshot != nil && (j.Phase != "train" || action != "retry" && action != "cancel") {
		return errors.New("站点数值快照仅授权模型训练，不能审批、推理或发布")
	}
	if j.Plan.selection() && action != "retry" && action != "cancel" {
		return errors.New("独立特征筛选仅产出列清单，请在特征版本中选用后训练模型")
	}
	if a.Revision != j.Revision || a.Digest != j.Digest {
		return errors.New("版本或摘要已变化，请刷新后核对")
	}
	switch {
	case (action == "approve" || action == "reject") && j.State == "trained":
		opinion := strings.TrimSpace(a.Reason)
		if opinion == "" || len([]rune(opinion)) > 300 || strings.ContainsAny(opinion, "\r\n\x00") {
			return errors.New("审核意见应为 1–300 字的单行文本")
		}
		j.Decision = opinion
		j.State = "rejected"
		if action == "approve" {
			j.State = "approved"
			now := time.Now().UTC()
			j.ApprovalTime = &now
		}
		j.log("已完成模型审核 · " + j.State + " · " + j.ModelDigest)
	case action == "predict" && j.State == "approved":
		j.start("predict")
	case action == "publish" && j.State == "predicted" && j.Metrics["result_rows"] > 0:
		// Each public graph has an independent publication namespace.
		j.Generation = 1
		j.State = "published"
		j.log("已发布该回放的第 1 代名单 · " + j.OutputDigest)
	case action == "deliver" && j.State == "published":
		i := slices.IndexFunc(j.Targets, func(t Target) bool { return t.Sink == a.Sink })
		_, err := time.Parse("2006-01-02", a.Date)
		if i < 0 || err != nil || !sceneRE.MatchString(a.Scene) || (a.Format != "yyyy-MM-dd" && a.Format != "yyyyMMdd") {
			return errors.New("请核对授权表、业务日期、日期格式与场景")
		}
		j.Target = j.Targets[i]
		j.Destination = a.Destination
		j.DeliveryID = "delivery_" + digest([]any{j.ID, j.OutputDigest, j.Generation, j.Target, j.Destination})
		j.start("deliver")
	case action == "check" && j.State == "delivered":
		j.start("check")
	case action == "cancel" && j.active() && j.Phase != "deliver" && !j.Cancel:
		j.Cancel = true
		j.log("已请求取消，等待确认执行器终态")
	case action == "retry" && j.State == "unknown":
		j.log("仅按原尝试号对账")
	case action == "retry" && (j.State == "failed" || j.State == "cancelled"):
		j.start(j.Phase)
	default:
		return errors.New("当前状态不能执行此操作")
	}
	j.Revision++
	return nil
}

// previewSQL is generated independently from the sealed destination. Never
// offer a query received from the gateway unless every identifier matches.
func (j *record) previewSQL() string {
	t, d := j.Target, j.Destination
	if len(t.Columns) != 8 || len(t.Partitions) != 3 || t.Sink != d.Sink {
		return ""
	}
	date := d.Date
	if d.Format == "yyyyMMdd" {
		date = strings.ReplaceAll(date, "-", "")
	}
	where := make([]string, 3)
	for i, value := range []string{date, d.Scene, j.DeliveryID} {
		where[i] = "`" + t.Partitions[i] + "`='" + value + "'"
	}
	return "SELECT `" + strings.Join(t.Columns, "`, `") + "` FROM `" + t.Database + "`.`" + t.Table +
		"` WHERE " + strings.Join(where, " AND ") + " ORDER BY `" + t.Columns[0] + "`, `" + t.Columns[2] + "` LIMIT 10"
}

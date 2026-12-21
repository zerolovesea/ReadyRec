package trainer

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

const predictionPageSize = 50

type sampleScore struct {
	Row     string  `json:"row"`
	Subject string  `json:"subject"`
	Item    string  `json:"item,omitempty"`
	Time    string  `json:"time,omitempty"`
	Score   float64 `json:"score"`
}

func (v *service) replayPredictions(w http.ResponseWriter, r *http.Request) {
	run, ok := v.getRun(w, r)
	if !ok {
		return
	}
	if v.store.HistoryOnly || run.State != "succeeded" || !run.Approved || run.Approval != "approved" {
		core.Error(w, 409, "MODEL_UNAVAILABLE", "仅可查看已批准模型的预测明细")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(run.Params.Timeout)*time.Second)
	defer cancel()
	var input replay
	id := r.PathValue("replay_id")
	if v.store.Get(ctx, r.PathValue("project_id"), "replay", id, &input) != nil || input.ID != id || input.RunID != run.ID ||
		input.SnapshotID == "" || input.ModelDigest != run.Digest || input.InputSignature == "" {
		core.Error(w, 404, "REPLAY_NOT_FOUND", "未找到此版本的快照预测记录")
		return
	}
	v.scoreSnapshot(ctx, w, r, run, input)
}

// 明细按页重读授权快照、复核封存模型，控制库和幂等回执只存汇总。
// 无标签输入保留真实的空目标定义，既不参与拟合也不进入历史测试集。
func (v *service) scoreSnapshot(ctx context.Context, w http.ResponseWriter, r *http.Request, run Run, input replay) {
	p := r.PathValue("project_id")
	var trained data.FeatureVersion
	if (run.Task != "classification" && run.Task != "regression") || run.Task != taskFor(run.Algorithm) ||
		v.store.Get(ctx, p, "feature_version", run.FeatureVersion, &trained) != nil ||
		trained.ID != run.FeatureVersion || trained.SnapshotID != run.SnapshotID || trained.Signature != run.Signature {
		core.Error(w, 422, "MODEL_INPUT", "新快照预测需要本机二分类或回归模型及其原始特征版本")
		return
	}
	var supplied *data.FeatureVersion
	if input.FeatureVersion != "" {
		supplied = &data.FeatureVersion{}
		if v.store.Get(ctx, p, "feature_version", input.FeatureVersion, supplied) != nil || supplied.ID != input.FeatureVersion {
			core.Error(w, 422, "FEATURE_UNAVAILABLE", "找不到无标签特征版本")
			return
		}
	}
	d, err := data.LoadPrediction(ctx, v.store, p, trained, input.SnapshotID, supplied)
	if err != nil {
		core.Error(w, 422, "FEATURE_SIGNATURE_MISMATCH", err.Error())
		return
	}
	// 以原任务类型核对算法配置和回放预算，不覆盖预测输入的实际签名。
	projected := *d
	projected.LabelKind = trained.LabelKind
	if _, err = inspectInput(ctx, run.Config, &projected, false); err != nil {
		core.Error(w, 422, "REPLAY_UNAVAILABLE", err.Error())
		return
	}
	if strings.HasSuffix(r.URL.Path, "/compatibility") {
		core.JSON(w, 200, map[string]any{"compatible": true, "signature": run.Signature, "rows": len(d.Rows)})
		return
	}
	a, err := loadArtifact(v.store, p, run)
	if err != nil || a.Model.Config.Algorithm != run.Algorithm || (a.Model.Config.Params.Forest != nil && a.Model.checkForestBundle(d) != nil) {
		core.Error(w, 409, "MODEL_INVALID", "模型包或拟合参数与特征不匹配")
		return
	}
	detail := r.Method == http.MethodGet
	offset := 0
	if detail {
		if input.Rows != len(d.Rows) || input.InputSignature != d.Signature {
			core.Error(w, 409, "REPLAY_STALE", "快照或特征定义已变化，请重新预测")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/evaluation") {
			v.evaluateReplay(ctx, w, r, run, trained.Recipe, d.Rows, &a.Model)
			return
		}
		if q := r.URL.Query().Get("offset"); q != "" {
			offset, err = strconv.Atoi(q)
		}
		if err != nil || offset < 0 || offset >= len(d.Rows) {
			core.Error(w, 422, "INVALID_OFFSET", "请检查预测页起点")
			return
		}
		d.Rows = d.Rows[offset:min(offset+predictionPageSize, len(d.Rows))]
	}
	rows, _, err := predictNumeric(ctx, &a.Model, d, false)
	if err != nil || len(rows) != len(d.Rows) || len(rows) == 0 {
		core.Error(w, 422, "REPLAY_FAILED", "预测失败，请检查输入和时限")
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	latest, ok := v.getRun(w, r)
	if !ok {
		return
	}
	if latest.Revision != run.Revision || latest.Digest != run.Digest {
		core.Error(w, 409, "REPLAY_STALE", "模型状态已更新，请重新检查")
		return
	}
	if detail {
		v.predictionPage(ctx, w, p, trained.Recipe, input, offset, d.Rows, rows)
		return
	}
	var total float64
	users := map[string]bool{}
	for i, pred := range rows {
		users[d.Rows[i].User] = true
		total += pred.Score / float64(len(rows))
	}
	if !finite(total) {
		core.Error(w, 422, "REPLAY_FAILED", "预测均值超过范围")
		return
	}
	input.ID = core.ID("replay")
	input.CreatedAt = time.Now().UTC()
	input.ModelDigest, input.InputSignature = run.Digest, d.Signature
	input.Rows, input.Excluded = len(rows), d.Excluded
	if input.FeatureName == "" {
		input.FeatureName = trained.Name + " · 快照 " + input.SnapshotID[max(0, len(input.SnapshotID)-8):]
	}
	input.Metrics = metrics{"replay/outputs": float64(len(rows)), "replay/subjects": float64(len(users)), "replay/mean_score": total}
	if err := v.store.SaveResult(ctx, p, "replay", input.ID, input, 200); err != nil {
		internal(w)
		return
	}
	core.JSON(w, 200, input)
}

func (v *service) predictionPage(ctx context.Context, w http.ResponseWriter, p string, recipe data.Recipe, input replay, offset int, samples []data.Sample, rows []Prediction) {
	denied := v.withdrawals(ctx, p)
	if denied == nil {
		internal(w)
		return
	}
	scores := make([]sampleScore, 0, len(rows))
	for i, pred := range rows {
		s := samples[i]
		if denied("subject", s.User) || denied("subject", s.ID) || denied("item", s.Item) {
			continue
		}
		out := sampleScore{Row: s.ID, Subject: s.User, Item: s.Item, Score: pred.Score}
		if recipe.Time != "" {
			out.Time = time.UnixMicro(s.Time).UTC().Format(time.RFC3339Nano)
		}
		scores = append(scores, out)
	}
	core.JSON(w, 200, map[string]any{"items": scores, "offset": offset, "rows": input.Rows, "hidden": len(rows) - len(scores)})
}

func (v *service) withdrawals(ctx context.Context, p string) func(string, string) bool {
	var blocks []struct {
		Kind        string `json:"kind"`
		Fingerprint string `json:"fingerprint"`
	}
	if v.store.List(ctx, p, "block", &blocks) != nil {
		return nil
	}
	blocked := map[string]bool{}
	for _, b := range blocks {
		blocked[b.Kind+"_"+b.Fingerprint] = true
	}
	return func(kind, key string) bool {
		return len(blocked) > 0 && key != "" && blocked[fmt.Sprintf("%s_%x", kind, sha256.Sum256([]byte(key)))]
	}
}

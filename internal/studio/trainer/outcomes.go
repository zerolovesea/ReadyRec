package trainer

import (
	"context"
	"net/http"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

type outcomeKey struct {
	subject, item string
	at            int64
}

// Use the sealed scoring input for X, never the later snapshot. These metrics
// describe the matched predictions, not the training run's held-out test set.
func (v *service) evaluateReplay(ctx context.Context, w http.ResponseWriter, r *http.Request, run Run, recipe data.Recipe, original []data.Sample, m *model) {
	p, asOf := r.PathValue("project_id"), time.Now().UTC()
	labels, err := data.LoadOutcomes(ctx, v.store, p, r.URL.Query().Get("snapshot_id"), recipe, asOf)
	if err != nil {
		core.Error(w, 422, "LABEL_INPUT", err.Error())
		return
	}
	key := func(row data.Sample) outcomeKey {
		k := outcomeKey{subject: row.User, item: row.Item}
		if recipe.Time != "" {
			k.at = row.Time
		}
		return k
	}
	targets := make(map[outcomeKey]data.Sample, len(labels))
	for _, row := range labels {
		k := key(row)
		if _, dup := targets[k]; dup {
			core.Error(w, 422, "LABEL_KEY", "结果快照中主体、物品与时间的组合不唯一。")
			return
		}
		targets[k] = row
	}
	denied := v.withdrawals(ctx, p)
	if denied == nil {
		internal(w)
		return
	}
	seen := make(map[outcomeKey]bool, len(original))
	var matched []data.Sample
	for _, row := range original {
		if ctx.Err() != nil {
			internal(w)
			return
		}
		k := key(row)
		if seen[k] {
			core.Error(w, 422, "PREDICTION_KEY", "预测快照的业务键重复，不能唯一匹配标签。")
			return
		}
		seen[k] = true
		target, ok := targets[k]
		if !ok || denied("subject", row.User) || denied("subject", row.ID) || denied("item", row.Item) {
			continue
		}
		row.X = m.transform(row.X)
		row.Y, row.Weight = target.Y, target.Weight
		matched = append(matched, row)
	}
	if len(matched) == 0 {
		core.Error(w, 422, "NO_LABEL_MATCH", "没有匹配的成熟标签，请核对业务键、权重和标签完整时间。")
		return
	}
	summary := evaluateNumeric(m, matched)
	delete(summary, "logloss")
	for _, value := range summary {
		if !finite(value) {
			core.Error(w, 422, "INVALID_METRIC", "评估值超过范围。")
			return
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	latest, ok := v.getRun(w, r)
	if !ok {
		return
	}
	if !latest.Approved || latest.Revision != run.Revision || latest.Digest != run.Digest {
		core.Error(w, 409, "REPLAY_STALE", "模型状态已改变，请重新检查。")
		return
	}
	core.JSON(w, 200, map[string]any{"matched": len(matched), "rows": len(original), "as_of": asOf.Truncate(time.Microsecond), "metrics": summary})
}

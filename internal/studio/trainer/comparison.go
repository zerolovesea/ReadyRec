package trainer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

type comparison struct {
	ID        string    `json:"id"`
	Baseline  string    `json:"baseline_id"`
	Candidate string    `json:"candidate_id"`
	Metric    string    `json:"metric"`
	Direction string    `json:"direction"`
	Subjects  int       `json:"subjects"`
	Resamples int       `json:"resamples"`
	Base      float64   `json:"base"`
	Value     float64   `json:"value"`
	Delta     float64   `json:"delta"`
	Lower     float64   `json:"lower"`
	Upper     float64   `json:"upper"`
	At        time.Time `json:"at"`
}

type contribution struct{ weight, numerator float64 }

func metricFor(r Run) (string, string) {
	switch r.Task {
	case "recommendation":
		return fmt.Sprintf("test/mrr@%d", r.TopK), "higher"
	case "classification":
		return "test/accuracy", "higher"
	case "regression":
		return "test/mae", "lower"
	}
	return "", ""
}

func sameTargets(a, b data.Recipe) bool {
	return a.TargetSignature() == b.TargetSignature()
}

// v1 只对验证和测试样本取摘要，两个不同目标碰巧同值时也会落在一组。
func evaluationCohort(samples, targets string) string {
	if targets == "" {
		return samples
	}
	return "v2:" + sum([]byte(samples+"|"+targets))
}

// 老实验不改写原始账本；按当时封存的配方补齐口径。缺少配方的记录仅可单独查看。
func resolveCohorts(ctx context.Context, s *core.Store, project string, runs []Run) error {
	versions := map[string]data.FeatureVersion{}
	for i := range runs {
		r := &runs[i]
		if len(r.Cohort) != 64 {
			continue
		}
		f, ok := versions[r.FeatureVersion]
		if !ok {
			err := s.Get(ctx, project, "feature_version", r.FeatureVersion, &f)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			versions[r.FeatureVersion] = f
		}
		if f.ID == "" || f.ID != r.FeatureVersion || f.SnapshotID != r.SnapshotID || f.Signature != r.Signature {
			r.Cohort = "unknown:" + r.ID
			continue
		}
		r.Cohort = evaluationCohort(r.Cohort, f.Recipe.TargetSignature())
	}
	return nil
}

// comparisonData reconstructs the original test fold. Published recommendation
// candidates include later interactions and therefore cannot be used as test scores.
func comparisonData(ctx context.Context, s *core.Store, p string, r Run) (map[string]contribution, error) {
	a, err := loadArtifact(s, p, r)
	if err != nil {
		return nil, err
	}
	d, err := data.Load(ctx, s, p, r.FeatureVersion)
	if err != nil || d.Signature != r.Signature {
		return nil, errors.New("无法复核原始评估样本")
	}
	pl, err := preflight(ctx, r.Config, d)
	if err != nil || pl.Cohort != r.Cohort {
		return nil, errors.New("评估人群已变更，请重新训练")
	}
	values := map[string]contribution{}
	if r.Task == "recommendation" {
		rows := chronological(d.Rows)
		prior := append(split(rows, "train"), split(rows, "valid")...)
		_, err = evaluateRanking(ctx, &a.Model, prior, split(rows, "test"), values)
		return values, err
	}
	if len(a.Predictions) != len(d.Rows) {
		return nil, errors.New("模型预测行数不匹配")
	}
	for i, v := range d.Rows {
		if i%4096 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if v.Split != "test" || v.Weight == 0 {
			continue
		}
		row := a.Predictions[i]
		if row.Subject != v.ID {
			return nil, errors.New("测试键不匹配")
		}
		loss := math.Abs(row.Score - v.Y)
		if r.Task == "classification" {
			loss = 0
			if (row.Score >= r.Params.Threshold) == (v.Y == 1) {
				loss = 1
			}
		}
		sum := values[v.User]
		sum.weight += v.Weight
		sum.numerator += loss * v.Weight
		values[v.User] = sum
	}
	return values, nil
}

// Resample whole subjects. The weighted ratio is recomputed per draw; treating
// repeated events from the same subject as independent would understate uncertainty.
func paired(ctx context.Context, a, b map[string]contribution) (comparison, error) {
	const reps = 1000
	n := len(a)
	if n < 2 || n != len(b) {
		return comparison{}, errors.New("至少需要两个可配对主体，且两组评估人群必须一致")
	}
	if n > 100_000 {
		return comparison{}, errors.New("超过本机配对预算，请缩小测试范围")
	}
	type unit struct{ w, x, y float64 }
	pairs := make([]unit, 0, n)
	var x, y, w float64
	for _, key := range slices.Sorted(maps.Keys(a)) {
		av := a[key]
		bv, ok := b[key]
		if !ok || av.weight <= 0 || bv.weight != av.weight {
			return comparison{}, errors.New("主体或评价权重不同，不能计算配对差异")
		}
		pairs = append(pairs, unit{av.weight, av.numerator, bv.numerator})
		x += av.numerator
		y += bv.numerator
		w += av.weight
	}
	diffs := make([]float64, reps)
	rng := random(20261217)
	for i := range diffs {
		if ctx.Err() != nil {
			return comparison{}, ctx.Err()
		}
		var weight, diff float64
		for j := 0; j < n; j++ {
			u := pairs[rng.IntN(n)]
			weight += u.w
			diff += u.y - u.x
		}
		diffs[i] = diff / weight
	}
	slices.Sort(diffs)
	return comparison{Subjects: n, Resamples: reps, Base: x / w, Value: y / w, Delta: (y - x) / w, Lower: diffs[24], Upper: diffs[974]}, nil
}

func validForCompare(r Run) bool {
	return r.State == "succeeded" && r.Approval != "rejected" && r.Approval != "revoked"
}
func (v *service) compare(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Baseline  string `json:"baseline_id"`
		Candidate string `json:"candidate_id"`
	}
	if !core.Read(w, r, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	project := r.PathValue("project_id")
	reject := func(msg string) { core.Error(w, 422, "COHORT_MISMATCH", msg) }
	var a, b Run
	if v.store.Get(ctx, project, "run", input.Baseline, &a) != nil || v.store.Get(ctx, project, "run", input.Candidate, &b) != nil {
		core.Error(w, 404, "RUN_NOT_FOUND", "找不到对应模型版本")
		return
	}
	runs := []Run{a, b}
	if err := resolveCohorts(ctx, v.store, project, runs); err != nil {
		internal(w)
		return
	}
	a, b = runs[0], runs[1]
	name, direction := metricFor(a)
	if a.ID == b.ID || !validForCompare(a) || !validForCompare(b) || name == "" || a.Task != b.Task || a.Cohort == "" || a.Cohort != b.Cohort {
		reject("需要两个不同且可用的版本，任务、测试键、样本权重、K 和分组上限必须一致")
		return
	}
	var fa, fb data.FeatureVersion
	if v.store.Get(ctx, project, "feature_version", a.FeatureVersion, &fa) != nil || v.store.Get(ctx, project, "feature_version", b.FeatureVersion, &fb) != nil || !sameTargets(fa.Recipe, fb.Recipe) {
		reject("输入快照、标签成熟时间、观察窗口、样本切分或分组口径不一致")
		return
	}
	x, err := comparisonData(ctx, v.store, project, a)
	if err != nil {
		reject("无法核验基准版本与原始数据")
		return
	}
	y, err := comparisonData(ctx, v.store, project, b)
	if err != nil {
		reject("无法核验当前版本与原始数据")
		return
	}
	result, err := paired(ctx, x, y)
	if err != nil {
		reject(err.Error())
		return
	}
	matches := func(run Run, value float64) bool {
		series := run.Metrics[name]
		return len(series) > 0 && math.Abs(series[len(series)-1]-value) <= 1e-8*max(1, math.Abs(value))
	}
	if !matches(a, result.Base) || !matches(b, result.Value) {
		reject("重新计算的成绩与模型评估记录不同，请核查工件")
		return
	}
	result.ID = core.ID("compare")
	result.Metric = name
	result.Direction = direction
	result.At = time.Now().UTC()
	result.Baseline = a.ID
	result.Candidate = b.ID
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, item := range []Run{a, b} {
		var latest Run
		if v.store.Get(ctx, project, "run", item.ID, &latest) != nil || latest.Revision != item.Revision {
			core.Error(w, 409, "STALE_REVIEW", "模型状态已更新，请重新检查")
			return
		}
	}
	if v.store.SaveResult(ctx, project, "comparison", result.ID, result, 201) != nil {
		internal(w)
		return
	}
	core.JSON(w, 201, result)
}

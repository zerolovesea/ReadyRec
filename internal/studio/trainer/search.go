package trainer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

// SearchSpec expresses a bounded discrete space; every proposal is frozen
// before the first trial. Random selection is without replacement.
type SearchSpec struct {
	Method    string    `json:"method"`
	Metric    string    `json:"metric"`
	Budget    int       `json:"budget"`
	Seed      int       `json:"seed"`
	Rates     []float64 `json:"rates"`
	Penalties []float64 `json:"penalties"`
}

// Trial identifies a diagnostic-only child. It never receives an approval
// route, model ID or publication digest.
type Trial struct {
	ID     string   `json:"id"`
	Rate   float64  `json:"rate"`
	L2     float64  `json:"l2"`
	Metric string   `json:"metric"`
	Value  *float64 `json:"value"`
	State  string   `json:"state"`
}
type trialRecord struct {
	Trial
	ParentID string               `json:"parent_id"`
	Started  time.Time            `json:"started"`
	Finished time.Time            `json:"finished"`
	Metrics  map[string][]float64 `json:"metrics"`
	Elapsed  map[string][]int64   `json:"elapsed_us,omitempty"`
	Logs     []string             `json:"logs"`
}

func proposals(c Config) ([]Trial, error) {
	s := c.Params.Search
	if s == nil {
		return nil, nil
	}
	if !slices.Contains([]string{"logistic", "linear", "fm", "rank_lr", "rank_fm"}, c.Algorithm) {
		return nil, errors.New("该算法不支持学习率搜索")
	}
	if !slices.Contains([]string{"grid", "random"}, s.Method) || s.Seed < 0 || s.Seed > 2147483647 || s.Budget < 1 || s.Budget > 8 {
		return nil, errors.New("请选择网格或随机搜索，试验预算为 1–8 次")
	}
	if len(s.Rates) < 1 || len(s.Penalties) < 1 || len(s.Rates) > 8 || len(s.Penalties) > 8 {
		return nil, errors.New("请为学习率和 L2 各指定 1–8 个候选值")
	}
	if s.Metric != "loss" && !(c.Algorithm == "linear" && s.Metric == "rmse") && !(c.Algorithm != "linear" && s.Metric == "auc") {
		return nil, errors.New("当前任务不支持该选参指标")
	}
	var trials []Trial
	for i, lr := range s.Rates {
		if !finite(lr) || lr <= 0 || lr > 1 || slices.Contains(s.Rates[:i], lr) {
			return nil, errors.New("学习率需在 (0,1] 内且不重复")
		}
		for j, l2 := range s.Penalties {
			if !finite(l2) || l2 < 0 || l2 > 10 || slices.Contains(s.Penalties[:j], l2) {
				return nil, errors.New("L2 需在 [0,10] 内且不重复")
			}
			trials = append(trials, Trial{Rate: lr, L2: l2, Metric: "valid/" + s.Metric, State: "queued"})
		}
	}
	if len(trials) < 2 {
		return nil, errors.New("请至少提供两组参数")
	}
	if s.Method == "grid" && len(trials) > s.Budget {
		return nil, errors.New("网格组合超过试验预算，请减少候选值或切换随机搜索")
	}
	if s.Method == "random" {
		key := func(t Trial) string { return sum([]byte(fmt.Sprintf("%d:%g:%g", s.Seed, t.Rate, t.L2))) }
		slices.SortFunc(trials, func(a, b Trial) int { return cmp.Compare(key(a), key(b)) })
		trials = trials[:min(s.Budget, len(trials))]
	}
	return trials, nil
}

func fitModel(ctx context.Context, m *model, d *data.Dataset, emit report) error {
	switch taskFor(m.Config.Algorithm) {
	case "recommendation":
		return fitRecommendation(ctx, m, d, emit)
	case "clustering":
		return fitClusters(ctx, m, d, emit)
	default:
		return fitNumeric(ctx, m, d, emit)
	}
}

// tune uses a view excluding test rows entirely. Only the winning bundle reaches
// the full evaluator. Keep trial state separate from the parent's experiment curves.
func (v *service) tune(ctx context.Context, p string, r *Run, m *model, d *data.Dataset, emit report) error {
	trials, err := proposals(r.Config)
	if err != nil {
		return err
	}
	if len(trials) == 0 {
		return fitModel(ctx, m, d, emit)
	}
	input := *d
	input.Rows = append(split(d.Rows, "train"), split(d.Rows, "valid")...)
	maximize := r.Params.Search.Metric == "auc"
	best := math.Inf(1)
	r.Trials = trials
	for i := range r.Trials {
		r.Trials[i].ID = core.ID("trial")
	}
	if r.started.IsZero() {
		r.started = time.Now()
	}
	if r.Elapsed == nil {
		r.Elapsed = make(map[string][]int64)
	}
	var winningTimes map[string][]int64
	var winning map[string][]float64
	for i := range r.Trials {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		t := &r.Trials[i]
		t.State = "running"
		child := trialRecord{Elapsed: make(map[string][]int64), Trial: *t, ParentID: r.ID, Started: time.Now().UTC(), Metrics: map[string][]float64{}, Logs: []string{}}
		if err := v.store.Create(ctx, p, "tuning_trial", t.ID, child); err != nil {
			return errors.New("无法登记子试验")
		}
		if err := emit(nil, fmt.Sprintf("试验 %d / %d · 学习率 %g · L2 %g", i+1, len(trials), t.Rate, t.L2)); err != nil {
			return err
		}
		config := r.Config
		config.Params.Search = nil
		config.Params.LearningRate = t.Rate
		config.Params.L2 = t.L2
		next := model{Config: config, Format: 1, Signature: r.Signature}
		var lastFlush time.Time
		liveKey := fmt.Sprintf("trials/%02d_%s", i+1, r.Params.Search.Metric)
		endErr := fitModel(ctx, &next, &input, func(series metrics, note string) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			for _, val := range series {
				if !finite(val) {
					return errors.New("参数导致模型发散")
				}
			}
			elapsed := time.Since(r.started).Microseconds()
			for name, val := range series {
				child.Elapsed[name] = append(child.Elapsed[name], elapsed)
				child.Metrics[name] = append(child.Metrics[name], val)
			}
			if note != "" {
				child.Logs = append(child.Logs, note)
			}
			// Expose a distinct validation series per proposal. Never append
			// successive proposals to one curve or mix them with the winner.
			if value, ok := series[t.Metric]; ok && time.Since(lastFlush) >= 250*time.Millisecond {
				if err := v.store.Put(ctx, p, "tuning_trial", t.ID, child); err != nil {
					return errors.New("无法保存试验进度")
				}
				lastFlush = time.Now()
				return emit(metrics{liveKey: value}, "")
			}
			return nil
		})
		curve := child.Metrics[t.Metric]
		if endErr != nil || len(curve) == 0 {
			t.State = "failed"
			if ctx.Err() != nil {
				t.State = "cancelled"
			}
			child.Logs = append(child.Logs, "未获得有效验证指标")
		} else {
			val := curve[len(curve)-1]
			t.State = "succeeded"
			t.Value = &val
			cost := val
			if maximize {
				cost = -cost
			}
			if cost < best {
				best = cost
				*m = next
				r.BestTrial = t.ID
				winning = child.Metrics
				winningTimes = child.Elapsed
			}
		}
		child.Finished = time.Now().UTC()
		child.Trial = *t
		if err := v.store.Put(context.WithoutCancel(ctx), p, "tuning_trial", t.ID, child); err != nil {
			return errors.New("无法保存子试验结果")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if t.Value != nil {
			// Replace the transient sample with every actual observation and
			// its original monotonic elapsed time as soon as the trial closes.
			r.Metrics[liveKey] = child.Metrics[t.Metric]
			r.Elapsed[liveKey] = child.Elapsed[t.Metric]
			if err := emit(metrics{"search/" + r.Params.Search.Metric: *t.Value}, fmt.Sprintf("第 %d 次试验 · %s %.6g", i+1, t.Metric, *t.Value)); err != nil {
				return err
			}
		}
	}
	if r.BestTrial == "" {
		return errors.New("所有组合均未产生有效验证指标，请检查样本分布与参数")
	}
	for key, curve := range winning {
		r.Metrics[key] = curve
		r.Elapsed[key] = winningTimes[key]
	}
	r.Params.LearningRate = m.Config.Params.LearningRate
	r.Params.L2 = m.Config.Params.L2
	return emit(nil, fmt.Sprintf("按验证集选定学习率 %g、L2 %g，开始独立测试", r.Params.LearningRate, r.Params.L2))
}

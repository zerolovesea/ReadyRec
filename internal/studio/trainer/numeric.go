package trainer

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"

	"readyrec/internal/studio/data"
)

type model struct {
	Forest    *forest     `json:"forest,omitempty"`
	Centers   [][]float64 `json:"centers,omitempty"`
	Vectors   [][]float64 `json:"vectors,omitempty"`
	Format    int         `json:"format"`
	Config    Config      `json:"config"`
	Signature string      `json:"signature"`
	Indices   []int       `json:"indices"`
	Selected  []string    `json:"selected"`
	Mean      []float64   `json:"mean"`
	Scale     []float64   `json:"scale"`
	Beta      []float64   `json:"beta"`
	Index     *recIndex   `json:"index,omitempty"`
}

type metrics map[string]float64
type report func(metrics, string) error

func (dst metrics) add(prefix string, src metrics) {
	for key, v := range src {
		dst[prefix+"/"+key] = v
	}
}

func split(rows []data.Sample, fold string) []data.Sample {
	out := make([]data.Sample, 0)
	for _, r := range rows {
		if r.Split == fold && r.Weight > 0 {
			out = append(out, r)
		}
	}
	return out
}

// fitTransform never observes test or validation values. Ties in a correlated group
// are resolved by field name, then the original declared column order is restored.
func (m *model) fitTransform(ctx context.Context, cols []string, rows []data.Sample) error {
	if len(rows) == 0 || len(cols) == 0 {
		return errors.New("没有可用于拟合的正权重训练样本或字段")
	}
	n := len(cols)
	mean, variance := make([]float64, n), make([]float64, n)
	indices := make([]int, n)
	for j := range indices {
		indices[j] = j
	}
	var total float64
	for i, r := range rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if r.Weight == 0 {
			continue
		}
		total += r.Weight
		if !finite(total) || total <= 0 {
			return errors.New("训练权重总和必须为有限正数")
		}
		for j, x := range r.X {
			delta := x - mean[j]
			mean[j] += delta * (r.Weight / total)
			variance[j] += r.Weight * delta * (x - mean[j])
		}
	}
	if total == 0 {
		return errors.New("训练分区缺少正权重样本")
	}
	for j := range variance {
		variance[j] /= total
		if !finite(variance[j]) || !finite(mean[j]) {
			return errors.New("字段量级过大，统计值溢出")
		}
	}
	p := m.Config.Params
	selector := p.Selector
	if taskFor(m.Config.Algorithm) == "selection" {
		selector = m.Config.Algorithm
	}
	if selector == "correlation" {
		if int64(n)*int64(n)*int64(len(rows)) > 600_000_000 {
			return errors.New("相关矩阵超过本机运算预算，请减少列数")
		}
		slices.SortStableFunc(indices, func(a, b int) int { return cmp.Compare(cols[a], cols[b]) })
	}
	for _, j := range indices {
		if selector != "" && variance[j] <= p.Variance {
			continue
		}
		skip := false
		if selector == "correlation" {
			for _, k := range m.Indices {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				var cov float64
				for _, r := range rows {
					cov += r.Weight * (r.X[j] - mean[j]) * (r.X[k] - mean[k])
				}
				corr := cov / total / math.Sqrt(variance[j]) / math.Sqrt(variance[k])
				if math.Abs(corr) >= p.Correlation {
					skip = true
					break
				}
			}
		}
		if !skip {
			m.Indices = append(m.Indices, j)
		}
	}
	if len(m.Indices) == 0 {
		return errors.New("没有通过筛选的特征，请降低方差阈值或检查输入列")
	}
	slices.Sort(m.Indices)
	for _, j := range m.Indices {
		scale := math.Sqrt(variance[j])
		if scale == 0 {
			scale = 1
		}
		m.Mean = append(m.Mean, mean[j])
		m.Scale = append(m.Scale, scale)
		m.Selected = append(m.Selected, cols[j])
	}
	m.Beta = make([]float64, len(m.Indices)+1)
	return nil
}

func (m *model) transform(x []float64) []float64 {
	out := make([]float64, len(m.Indices))
	for i, j := range m.Indices {
		out[i] = (x[j] - m.Mean[i]) / m.Scale[i]
	}
	return out
}

func (m *model) score(x []float64) float64 {
	if m.Forest != nil {
		return m.Forest.score(x)
	}
	score := m.Beta[0] + m.interaction(x)
	for i, v := range x {
		score += m.Beta[i+1] * v
	}
	if m.Config.Params.Loss == "bce" {
		return 1 / (1 + math.Exp(-score))
	}
	return score
}

func loss(y, pred float64, p Params) (value, gradient float64) {
	delta := pred - y
	switch p.Loss {
	case "bce":
		v := min(max(pred, 1e-15), 1-1e-15)
		return -y*math.Log(v) - (1-y)*math.Log1p(-v), delta
	case "mae":
		return math.Abs(delta), float64(cmp.Compare(delta, 0))
	case "huber":
		if math.Abs(delta) <= p.Huber {
			return delta * delta / 2, delta
		}
		return (math.Abs(delta) - p.Huber/2) * p.Huber, math.Copysign(p.Huber, delta)
	default:
		return delta * delta, 2 * delta
	}
}

// sampleNegatives only caps observed low ratings, never invents unobserved negatives.
func sampleNegatives(rows []data.Sample, p Params) ([]data.Sample, error) {
	type draw struct {
		key [32]byte
		idx int
	}
	var negatives []draw
	for i, r := range rows {
		if r.Y == 0 {
			negatives = append(negatives, draw{sha256.Sum256([]byte(fmt.Sprintf("%d:%s", p.Seed, r.ID))), i})
		}
	}
	pos := len(rows) - len(negatives)
	if pos == 0 || len(negatives) == 0 {
		return nil, errors.New("二分类训练分区必须同时包含正样本和已观测负样本")
	}
	limit := p.NegativeRatio * pos
	if limit > 0 && limit < len(negatives) {
		slices.SortFunc(negatives, func(a, b draw) int { return slices.Compare(a.key[:], b.key[:]) })
		for _, d := range negatives[limit:] {
			rows[d.idx].Weight = 0
		}
		rows = slices.DeleteFunc(rows, func(r data.Sample) bool { return r.Weight == 0 })
	}
	for i, r := range rows {
		if r.Y == 1 {
			rows[i].Weight *= p.PositiveWeight
		}
	}
	return rows, nil
}

func fitNumeric(ctx context.Context, m *model, d *data.Dataset, emit report) error {
	train, valid := split(d.Rows, "train"), split(d.Rows, "valid")
	if err := m.fitTransform(ctx, d.Columns, train); err != nil {
		return err
	}
	if taskFor(m.Config.Algorithm) == "selection" {
		return emit(metrics{"train/retention": float64(len(m.Selected)) / float64(len(d.Columns)), "train/selected": float64(len(m.Selected))}, fmt.Sprintf("筛选完成，保留 %d / %d 个字段", len(m.Selected), len(d.Columns)))
	}
	p := m.Config.Params
	if p.Loss == "bce" {
		var err error
		train, err = sampleNegatives(train, p)
		if err != nil {
			return err
		}
	}
	var total float64
	for i := range train {
		total += train[i].Weight
		train[i].X = m.transform(train[i].X)
	}
	for i := range valid {
		valid[i].X = m.transform(valid[i].X)
	}
	if !finite(total) || total <= 0 {
		return errors.New("样本权重和必须是有限正数")
	}
	summary := fmt.Sprintf("使用 %d 条训练样本和 %d 条验证样本，输入 %d 列，训练权重总和 %.6g", len(train), len(valid), len(m.Selected), total)
	if p.Loss == "bce" {
		pos := 0
		for _, r := range train {
			if r.Y == 1 {
				pos++
			}
		}
		summary += fmt.Sprintf("，正例 %d，已观测负例 %d，实际负正比 %.4g", pos, len(train)-pos, float64(len(train)-pos)/float64(pos))
	}
	if err := emit(nil, summary); err != nil {
		return err
	}
	if p.Forest != nil {
		return fitForest(ctx, m, train, valid, emit)
	}
	if err := m.initVectors(); err != nil {
		return err
	}
	prev := math.Inf(1)
	for step := 1; step <= p.Epochs; step++ {
		grad := make([]float64, len(m.Beta))
		factorGrad := make([][]float64, len(m.Vectors))
		for i := range factorGrad {
			factorGrad[i] = make([]float64, len(m.Indices))
		}
		for i, r := range train {
			if i%1024 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			_, g := loss(r.Y, m.score(r.X), p)
			g *= r.Weight / total
			if p.Intercept {
				grad[0] += g
			}
			for j, x := range r.X {
				grad[j+1] += g * x
			}
			m.addInteractionGradient(r.X, g, factorGrad)
		}
		for k, v := range m.Vectors {
			for j, w := range v {
				v[j] -= p.LearningRate * (factorGrad[k][j] + p.L2*w)
				if !finite(v[j]) {
					return errors.New("FM 因子发散，请减小学习率")
				}
			}
		}
		for j := range m.Beta {
			if j > 0 {
				grad[j] += p.L2 * m.Beta[j]
			}
			m.Beta[j] -= p.LearningRate * grad[j]
			if !finite(m.Beta[j]) {
				return errors.New("模型发散，请检查学习率或样本权重")
			}
		}
		current := metrics{}
		current.add("train", evaluateNumeric(m, train))
		current.add("valid", evaluateNumeric(m, valid))
		val := current["train/loss"]
		done := math.Abs(prev-val) <= p.Tolerance
		note := ""
		if step == 1 || step%10 == 0 || done || step == p.Epochs {
			note = fmt.Sprintf("第 %d 轮，训练损失 %.6g", step, val)
		}
		if err := emit(current, note); err != nil {
			return err
		}
		if done {
			break
		}
		prev = val
	}
	return nil
}

// evaluateNumeric uses weighted ties in AUC. A single class and a constant regression
// target have no AUC or R² respectively; omitting the key distinguishes that from zero.
func evaluateNumeric(m *model, rows []data.Sample) metrics {
	p := m.Config.Params
	type point struct{ x, y, w float64 }
	var pts []point
	if p.Loss == "bce" {
		pts = make([]point, 0, len(rows))
	}
	var total, lossSum, ae, se, mean, centered, tp, fp, tn, fn float64
	for _, r := range rows {
		if r.Weight == 0 {
			continue
		}
		v := m.score(r.X)
		l, _ := loss(r.Y, v, p)
		total += r.Weight
		lossSum += r.Weight * l
		if p.Loss == "bce" {
			pts = append(pts, point{v, r.Y, r.Weight})
			switch {
			case v >= p.Threshold && r.Y == 1:
				tp += r.Weight
			case v >= p.Threshold:
				fp += r.Weight
			case r.Y == 1:
				fn += r.Weight
			default:
				tn += r.Weight
			}
		} else {
			e := r.Y - v
			ae += math.Abs(e) * r.Weight
			se += e * e * r.Weight
			// Computing sum(y²)-sum(y)²/sum(w) loses all precision for
			// nearly constant targets with large absolute values.
			diff := r.Y - mean
			mean += diff * (r.Weight / total)
			centered += r.Weight * diff * (r.Y - mean)
		}
	}
	if total == 0 {
		return nil
	}
	out := metrics{"loss": lossSum / total}
	if p.Loss != "bce" {
		out["mae"] = ae / total
		out["mse"] = se / total
		out["rmse"] = math.Sqrt(se / total)
		if centered > 0 {
			out["r2"] = 1 - se/centered
		}
		return out
	}
	out["tp"], out["fp"], out["tn"], out["fn"] = tp, fp, tn, fn
	out["logloss"] = out["loss"]
	out["accuracy"] = (tp + tn) / total
	if tp+fp > 0 {
		out["precision"] = tp / (tp + fp)
	}
	if tp+fn > 0 {
		out["recall"] = tp / (tp + fn)
	}
	if 2*tp+fp+fn > 0 {
		out["f1"] = 2 * tp / (2*tp + fp + fn)
	}
	if (tp+fn) > 0 && (fp+tn) > 0 {
		slices.SortFunc(pts, func(a, b point) int { return cmp.Compare(a.x, b.x) })
		var neg, pos, ks, auc float64
		for i := 0; i < len(pts); {
			j := i
			var posTie, negTie float64
			for j < len(pts) && pts[j].x == pts[i].x {
				if pts[j].y == 1 {
					posTie += pts[j].w
				} else {
					negTie += pts[j].w
				}
				j++
			}
			auc += posTie * (neg + negTie*.5)
			neg += negTie
			pos += posTie
			ks = max(ks, math.Abs(pos/(tp+fn)-neg/(tn+fp)))
			i = j
		}
		out["ks"] = ks
		out["auc"] = auc / (tn + fp) / (tp + fn)
	}
	return out
}

func predictNumeric(ctx context.Context, m *model, d *data.Dataset, assess bool) ([]Prediction, metrics, error) {
	if taskFor(m.Config.Algorithm) == "selection" {
		return nil, metrics{"train/selected": float64(len(m.Selected))}, nil
	}
	rows := make([]Prediction, 0, len(d.Rows))
	var test []data.Sample
	for i, r := range d.Rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		r.X = m.transform(r.X)
		score := m.score(r.X)
		if !finite(score) {
			return nil, nil, errors.New("预测值不是有限数")
		}
		rows = append(rows, Prediction{Subject: r.ID, Rank: 1, Score: score})
		if assess && r.Split == "test" && r.Weight > 0 {
			test = append(test, r)
		}
	}
	out := metrics{}
	out.add("test", evaluateNumeric(m, test))
	return rows, out, nil
}

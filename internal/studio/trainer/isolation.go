package trainer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"readyrec/internal/studio/data"
)

// PRPoint keeps tied scores together. The compact curve is diagnostic only.
// Average precision is integrated over all observed score boundaries.
type PRPoint struct {
	Threshold float64 `json:"threshold"`
	Precision float64 `json:"precision"`
	Recall    float64 `json:"recall"`
}

func isolationThreshold(f *forest, p *ForestOptions, sums []float64, out metrics) error {
	for i, v := range sums {
		sums[i] = f.aggregate(v)
	}
	slices.Sort(sums)
	if sums[0] == sums[len(sums)-1] {
		return errors.New("训练异常分没有差异，请增加有效特征或调整树数与采样量")
	}
	// A strict comparison never arbitrarily separates tied scores at the quantile.
	idx := max(0, int(math.Ceil(float64(len(sums))*(1-p.Contamination)))-1)
	f.Report.Cutoff = sums[idx]
	flagged := 0
	for _, value := range sums {
		if value > f.Report.Cutoff {
			flagged++
		}
	}
	out["model/threshold"] = f.Report.Cutoff
	out["train/flag_rate"] = float64(flagged) / float64(len(sums))
	return nil
}

type anomalyPoint struct {
	id       string
	score    float64
	positive bool
}

func evaluateAnomaly(rows []anomalyPoint, cut float64, budget int) (metrics, []PRPoint) {
	n := len(rows)
	if n == 0 {
		return nil, nil
	}
	slices.SortFunc(rows, func(a, b anomalyPoint) int { return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.id, b.id)) })
	flagged, positives, hits, found := 0, 0, 0, 0
	var total float64
	for i, r := range rows {
		total += r.score
		if r.score > cut {
			flagged++
		}
		if r.positive {
			positives++
			if r.score > cut {
				found++
			}
			if i < budget {
				hits++
			}
		}
	}
	quantile := func(q float64) float64 { return rows[n-int(math.Ceil(q*float64(n)))].score }
	out := metrics{"mean_score": total / float64(n), "p50": quantile(.5), "p95": quantile(.95), "max_score": rows[0].score, "min_score": rows[n-1].score, "flag_rate": float64(flagged) / float64(n)}
	if budget == 0 {
		return out, nil
	}
	out["review_count"] = float64(min(n, budget))
	out[fmt.Sprintf("precision@%d", budget)] = float64(hits) / float64(min(n, budget))
	if flagged > 0 {
		out["precision"] = float64(found) / float64(flagged)
	}
	if positives == 0 {
		return out, nil
	}
	out[fmt.Sprintf("recall@%d", budget)] = float64(hits) / float64(positives)
	out["recall"] = float64(found) / float64(positives)
	var curve []PRPoint
	tp, last := 0, 0
	for i := 0; i < n; {
		prev := tp
		j := i
		for j < n && rows[j].score == rows[i].score {
			if rows[j].positive {
				tp++
			}
			j++
		}
		precision := float64(tp) / float64(j)
		out["average_precision"] += precision * float64(tp-prev) / float64(positives)
		if j == n || i == 0 || j-last >= (n+63)/64 {
			curve = append(curve, PRPoint{rows[i].score, precision, float64(tp) / float64(positives)})
			last = j
		}
		i = j
	}
	return out, curve
}

func predictAnomalies(ctx context.Context, m *model, d *data.Dataset, assess bool) ([]Prediction, metrics, error) {
	rows := make([]Prediction, 0, len(d.Rows))
	samples := map[string][]anomalyPoint{}
	for i, v := range d.Rows {
		if i%256 == 0 && ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		score := m.score(m.transform(v.X))
		if !finite(score) || score < 0 || score > 1 {
			return nil, nil, errors.New("异常分超出范围")
		}
		rows = append(rows, Prediction{Subject: v.ID, Rank: 1, Score: score})
		if assess && v.Split != "train" && v.Weight > 0 {
			samples[v.Split] = append(samples[v.Split], anomalyPoint{v.ID, score, v.Y == 1})
		}
	}
	out := metrics{}
	for _, name := range []string{"valid", "test"} {
		measures, curve := evaluateAnomaly(samples[name], m.Forest.Report.Cutoff, m.Config.Params.Forest.ReviewBudget)
		if name == "valid" {
			delete(measures, "mean_score")
		}
		out.add(name, measures)
		if assess && name == "test" {
			m.Forest.Report.PR = curve
		}
	}
	return rows, out, nil
}

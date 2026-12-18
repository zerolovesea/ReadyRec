package trainer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"

	"readyrec/internal/studio/data"
)

func distance(a, b []float64) float64 {
	var d float64
	for j, y := range a {
		v := y - b[j]
		d += v * v
	}
	return d
}

func nearest(x []float64, centers [][]float64) (int, float64) {
	best, mindist := 0, math.Inf(1)
	for i, c := range centers {
		if d := distance(x, c); d < mindist {
			best = i
			mindist = d
		}
	}
	return best, mindist
}

func random(seed int) *rand.Rand {
	return rand.New(rand.NewPCG(uint64(seed), 0x7164ef3778))
}

// Use weighted K-Means++ seeding and reject unidentifiable groups rather than
// silently returning duplicate centers.
func initialize(ctx context.Context, p Params, train []data.Sample) ([][]float64, error) {
	rng := random(p.Seed)
	centers := make([][]float64, 0, p.Clusters)
	dist := make([]float64, len(train))
	for len(centers) < p.Clusters {
		var total float64
		for i, r := range train {
			if i%1024 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if len(centers) == 0 {
				dist[i] = r.Weight
			} else {
				d := distance(r.X, centers[len(centers)-1]) * r.Weight
				if len(centers) == 1 || d < dist[i] {
					dist[i] = d
				}
			}
			total += dist[i]
		}
		if !finite(total) || total <= 0 {
			return nil, errors.New("不同训练样本不足，请减少簇数或增加有效特征")
		}
		threshold := total * rng.Float64()
		idx := -1
		for i, w := range dist {
			if w <= 0 {
				continue
			}
			idx = i
			threshold -= w
			if threshold <= 0 {
				break
			}
		}
		centers = append(centers, slices.Clone(train[idx].X))
	}
	return centers, nil
}

func fitClusters(ctx context.Context, m *model, d *data.Dataset, emit report) error {
	train := split(d.Rows, "train")
	if err := m.fitTransform(ctx, d.Columns, train); err != nil {
		return err
	}
	for i := range train {
		train[i].X = m.transform(train[i].X)
	}
	p := m.Config.Params
	centers, err := initialize(ctx, p, train)
	if err != nil {
		return err
	}
	for step := 1; step <= p.Epochs; step++ {
		sums := make([][]float64, p.Clusters)
		weights := make([]float64, p.Clusters)
		for i := range sums {
			sums[i] = make([]float64, len(m.Selected))
		}
		var cost, shift float64
		for i, r := range train {
			if i%512 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			idx, _ := nearest(r.X, centers)
			weights[idx] += r.Weight
			for j, val := range r.X {
				sums[idx][j] += r.Weight * val
			}
		}
		for i, w := range weights {
			if w == 0 {
				return errors.New("出现空簇，请减少簇数或更换随机种子")
			}
			for j := range sums[i] {
				sums[i][j] /= w
			}
			shift = max(shift, math.Sqrt(distance(centers[i], sums[i])))
		}
		centers = sums
		// Inertia must describe the centers emitted at this step, including
		// the last update retained by a run with only one iteration.
		for i, r := range train {
			if i%512 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			_, dist := nearest(r.X, centers)
			cost += dist * r.Weight
		}
		if err = emit(metrics{"train/inertia": cost, "train/shift": shift}, fmt.Sprintf("第 %d 轮，中心最大位移 %.5g", step, shift)); err != nil {
			return err
		}
		if shift <= p.Tolerance {
			break
		}
	}
	m.Centers = centers
	return nil
}

// The silhouette sample is deterministic, bounded to 512 rows and never
// contains training observations. Singleton clusters contribute zero.
func silhouette(ctx context.Context, m *model, sample [][]float64) (metrics, error) {
	ids := make([]int, len(sample))
	counts := make([]int, len(m.Centers))
	for i, x := range sample {
		ids[i], _ = nearest(x, m.Centers)
		counts[ids[i]]++
	}
	var active int
	for _, n := range counts {
		if n > 0 {
			active++
		}
	}
	out := metrics{"observed_clusters": float64(active), "silhouette_rows": float64(len(sample))}
	if active < 2 || active >= len(sample) {
		return out, nil
	}
	var total float64
	for i, x := range sample {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		own := ids[i]
		if counts[own] == 1 {
			continue
		}
		dist := make([]float64, len(m.Centers))
		for j, y := range sample {
			if i != j {
				dist[ids[j]] += math.Sqrt(distance(x, y))
			}
		}
		a, b := dist[own]/float64(counts[own]-1), math.Inf(1)
		for k, n := range counts {
			if k != own && n > 0 {
				b = min(b, dist[k]/float64(n))
			}
		}
		if max(a, b) > 0 {
			total += (b - a) / max(a, b)
		}
	}
	out["silhouette"] = total / float64(len(sample))
	return out, nil
}
func predictClusters(ctx context.Context, m *model, d *data.Dataset) ([]Prediction, metrics, error) {
	pred := make([]Prediction, 0, len(d.Rows))
	out := metrics{}
	samples := map[string][][]float64{}
	for i, r := range d.Rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		x := m.transform(r.X)
		cluster, dist := nearest(x, m.Centers)
		if !finite(dist) {
			return nil, nil, errors.New("聚类距离溢出，请检查输入量级")
		}
		pred = append(pred, Prediction{Subject: r.ID, Rank: 1, Score: float64(cluster + 1)})
		if r.Split != "train" && len(samples[r.Split]) < 512 && r.Weight > 0 {
			samples[r.Split] = append(samples[r.Split], x)
		}
	}
	for fold, x := range samples {
		measures, err := silhouette(ctx, m, x)
		if err != nil {
			return nil, nil, err
		}
		out.add(fold, measures)
	}
	return pred, out, nil
}

package course

import (
	"math"
	"slices"
	"strconv"

	"readyrec/internal/dataset/history"
)

// Report 只含聚合指标。没有分母的比率不出现在报告中。
type Report struct {
	Eligible      int                `json:"eligible"`
	Unreachable   int                `json:"unreachable"`
	Unknown       int                `json:"unknown"`
	Immature      int                `json:"immature"`
	Ambiguous     int                `json:"ambiguous"`
	WithoutTarget int                `json:"without_target"`
	Metrics       map[string]float64 `json:"metrics"`
}

// Evaluation 的答案仅在名单固定后读取。每个主体每个时间窗最多一个目标。
type Evaluation struct {
	Report
	rank       map[string]totals
	items      set
	n, covered int
}
type totals struct {
	hits, rr, ndcg float64
	denom          int
}

func (e *Evaluation) add(prefix string, items []string, target string, k int) {
	score := e.rank[prefix]
	score.denom++
	if position := slices.Index(items, target); position >= 0 && position < k {
		score.hits++
		score.rr += 1 / float64(position+1)
		score.ndcg += 1 / math.Log2(float64(position+2))
	}
	e.rank[prefix] = score
}

// Observe 统计第一门未学的答案，未知或不可达时不继续查找第二门。
func (e *Evaluation) Observe(p history.Prepare, scene string, k int, at int64, prior, answers []history.Event,
	catalog map[string]history.Version, blocked map[string]bool, out Result) {
	if e.rank == nil {
		e.rank = map[string]totals{}
		e.items = set{}
	}
	e.n++
	if len(out.Items) > 0 {
		e.covered++
	}
	for _, id := range out.Items {
		e.items[id] = true
	}
	seen := set{}
	for _, v := range prior {
		if slices.Contains(p.Samples.Exclude, v.Scene) {
			seen[v.Item] = true
		}
	}
	for _, v := range answers {
		if v.At < at || v.Scene != scene || seen[v.Item] {
			continue
		}
		item, ok := catalog[v.Item]
		if !ok {
			e.Unknown++
			return
		}
		if !item.Active || blocked[v.Item] {
			e.Unreachable++
			return
		}
		e.Eligible++
		e.add("", out.Items, v.Item, k)
		for route, items := range out.Routes {
			e.add(route+"_", items, v.Item, k)
		}
		e.add("fused_", out.Main, v.Item, k)
		e.add("fallback_", out.Backup, v.Item, k)
		if out.Cold {
			e.add("cold_", out.Items, v.Item, k)
		} else {
			e.add("warm_", out.Items, v.Item, k)
		}
		return
	}
	e.WithoutTarget++
}

// Finish 分母为有可达目标的主体数。all_hit 额外纳入不可达和未知目标。
func (e *Evaluation) Finish(k int) Report {
	e.Metrics = map[string]float64{"queries": float64(e.n), "distinct_items": float64(len(e.items))}
	if e.n > 0 {
		e.Metrics["coverage"] = float64(e.covered) / float64(e.n)
	}
	suffix := "_at_" + strconv.Itoa(k)
	for prefix, v := range e.rank {
		d := float64(v.denom)
		e.Metrics[prefix+"recall"+suffix] = v.hits / d
		e.Metrics[prefix+"mrr"+suffix] = v.rr / d
		e.Metrics[prefix+"ndcg"+suffix] = v.ndcg / d
	}
	if denom := e.Eligible + e.Unknown + e.Unreachable; denom > 0 {
		e.Metrics["all_hit"+suffix] = e.rank[""].hits / float64(denom)
	}
	return e.Report
}

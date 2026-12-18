package course

import (
	"slices"
	"strings"

	"readyrec/internal/dataset/history"
)

// Index 只为当前时点的合法课程建立倒排，历史种子允许已下架。
type Index struct {
	tags          map[string][]string
	sizes         map[string]int
	group         map[string]string
	edges         map[string][]Weight
	userSeparator string
}

func split(value, sep string) set {
	out := set{}
	if sep != "" {
		for _, v := range strings.Split(value, sep) {
			if t := strings.TrimSpace(v); t != "" {
				out[t] = true
			}
		}
	}
	return out
}

// NewIndex 绑定当天目录、停荐和已冻结的单场景权重。
func NewIndex(items map[string]history.Version, blocked map[string]bool, weights []Weight, seps map[string]string) *Index {
	x := &Index{map[string][]string{}, map[string]int{}, map[string]string{}, map[string][]Weight{}, seps["subjects"]}
	for id, v := range items {
		if !v.Active || blocked[id] {
			continue
		}
		tags := split(v.Tags, seps["catalog"])
		x.group[id] = v.Group
		x.sizes[id] = len(tags)
		for tag := range tags {
			x.tags[tag] = append(x.tags[tag], id)
		}
	}
	for _, w := range weights {
		if _, ok := x.group[w.Item]; ok {
			x.edges[w.Seed] = append(x.edges[w.Seed], w)
		}
	}
	return x
}

// Result 保存各阶段候选，最终名单理由按贡献最大路、配置顺序裁决。
type Result struct {
	Routes  map[string][]string
	Main    []string
	Backup  []string
	Items   []string
	Reasons []string
	Cold    bool
}

func visible(p history.Prepare, f Fit, events []history.Event) (set, []string) {
	excluded, used := set{}, set{}
	sessions := map[[2]string]int{}
	var seeds []string
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if slices.Contains(p.Samples.Exclude, e.Scene) {
			excluded[e.Item] = true
		}
		if !slices.Contains(p.Samples.History, e.Scene) {
			continue
		}
		key := [2]string{e.Scene, e.Session}
		if sessions[key] == 0 && len(sessions) >= f.Plan.History.Sessions {
			continue
		}
		sessions[key]++
		if sessions[key] <= f.Plan.History.Items && !used[e.Item] {
			seeds = append(seeds, e.Item)
			used[e.Item] = true
		}
	}
	return excluded, seeds
}

func (x *Index) route(name string, limit int, excluded set, seeds []string, tags string) []string {
	v := scores{}
	switch name {
	case "item_cf":
		for i, seed := range seeds {
			for _, w := range x.edges[seed] {
				if !excluded[w.Item] {
					v[w.Item] += w.Score / float64(i+1)
				}
			}
		}
	case "content":
		terms := split(tags, x.userSeparator)
		for tag := range terms {
			for _, item := range x.tags[tag] {
				if !excluded[item] {
					v[item]++
				}
			}
		}
		for id, n := range v {
			v[id] = n / (float64(len(terms)+x.sizes[id]) - n)
		}
	case "popular":
		var out []string
		for _, w := range x.edges[""] {
			if excluded[w.Item] {
				continue
			}
			out = append(out, w.Item)
			if len(out) == limit {
				break
			}
		}
		return out
	}
	return ordered(v, nil, limit)
}

var reason = map[string]string{"item_cf": "ITEM_CF", "content": "INTEREST_MATCH", "popular": "POPULAR"}

// Resolve 仅接收一人的可见正向历史。RRF 按声明顺序累加，保底不参与主路加分。
func (x *Index) Resolve(p history.Prepare, f Fit, scene, tags string, events []history.Event, k int) Result {
	s := f.Plan.Scenes[scene]
	excluded, seeds := visible(p, f, events)
	out := Result{Routes: map[string][]string{}, Cold: len(seeds) == 0}
	combined, best, source := scores{}, map[string]int{}, map[string]string{}
	for i, r := range s.Recall {
		limit := s.Pool
		if len(s.Limits) != 0 {
			limit = s.Limits[i]
		}
		ids := x.route(r.Name, limit, excluded, seeds, tags)
		out.Routes[r.Name] = ids
		for j, id := range ids {
			combined[id] += 1 / float64(61+j)
			if best[id] == 0 || j+1 < best[id] {
				best[id] = j + 1
				source[id] = r.Name
			}
		}
	}
	out.Main = ordered(combined, best, s.Pool)
	if s.Fallback != "empty" {
		limit := s.FallbackLimit
		if limit == 0 {
			limit = s.Pool
		}
		out.Backup = x.route(s.Fallback, limit, excluded, seeds, tags)
	}
	used, groups := set{}, map[string]int{}
	for _, pool := range [][]string{out.Main, out.Backup} {
		for _, id := range pool {
			g, ok := x.group[id]
			if !ok || used[id] || excluded[id] || s.MaxGroup > 0 && groups[g] >= s.MaxGroup {
				continue
			}
			used[id] = true
			groups[g]++
			out.Items = append(out.Items, id)
			via := source[id]
			if via == "" {
				via = s.Fallback
			}
			out.Reasons = append(out.Reasons, reason[via])
			if len(out.Items) == k {
				return out
			}
		}
	}
	return out
}

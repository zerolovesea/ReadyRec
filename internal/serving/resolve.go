package serving

import (
	"fmt"
	"slices"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/engine"
)

type pool struct {
	seed       string
	candidates []engine.Candidate
}

func (r *Result) note(code, detail string) {
	if code != "" && !slices.Contains(r.ReasonCodes, code) {
		r.ReasonCodes = append(r.ReasonCodes, code)
	}
	if len(r.Details) < 256 && detail != "" {
		r.Details = append(r.Details, detail)
	}
}

func (r *Result) shortfall(reason string) (Result, error) {
	r.ShortfallReason = &reason
	if reason == "POOL_EXHAUSTED" || reason == "NO_MATCH" {
		r.note(reason, "")
	}
	return *r, nil
}

func (v View) available(id string, r *Result) bool {
	if v.Blocked[id] {
		r.note("BLOCKED", id+" 已停荐")
		return false
	}
	if !v.Policy[id].Active || !v.Catalog[id].Active {
		r.note("INACTIVE", id+" 不在两版共同上架的目录中")
		return false
	}
	return true
}

// Resolve 在给定代次和时点执行唯一的最终筛选。近期入口排除全部输入种子，
// 每个池每轮最多贡献一个合法结果。结果不携带调用方需要复核的原始兴趣。
func Resolve(v View, q Query, now time.Time) (Result, error) {
	if !v.Enabled || v.Build == nil || !now.Before(v.ValidUntil) {
		return Result{}, dataset.Problem("UNAVAILABLE", "当前版本未启用或已过期，请重新确认发布状态")
	}
	if q.Scene == "" {
		q.Scene = "default"
	}
	if q.TopK == 0 {
		q.TopK = 6
	}
	s, ok := v.Build.Strategies[q.Scene]
	if !ok {
		return Result{}, dataset.Problem("UNKNOWN_SCENE", "请选择该版本已配置的场景")
	}
	if q.TopK < 1 || q.TopK > 20 || len(q.RecentItemIDs) > 5 || len(q.InterestTags) > 64 {
		return Result{}, dataset.Problem("INVALID_QUERY", "请缩小查询范围")
	}
	result := Result{Items: []Entry{}, Scene: q.Scene, BuildID: v.BuildID, Generation: v.Generation, Details: []string{}, ReasonCodes: []string{}}
	skip := map[string]bool{}
	pools := []pool{}
	if q.SubjectID != "" || len(q.InterestTags) > 0 {
		if s.InterestFeature == "" {
			return Result{}, dataset.Problem("ENTRY_UNAVAILABLE", "该场景未配置兴趣标签入口")
		}
		var list []engine.Candidate
		if q.SubjectID != "" {
			if v.SubjectDenied {
				return result.shortfall("NO_MATCH")
			}
			if len(v.Build.Subjects) == 0 && v.Interests == nil {
				return Result{}, dataset.Problem("ENTRY_UNAVAILABLE", "未配置该场景的主体兴趣投影")
			}
			if tags, exists := v.Interests[q.SubjectID]; exists && len(tags) == 0 {
				result.note("EMPTY_INTEREST", "主体没有可用兴趣词")
			}
			list = v.Build.Subjects[q.SubjectID][q.Scene]
		} else {
			list = v.Build.MatchTerms(v.Policy, s.InterestFeature, q.InterestTags)
		}
		if len(list) == 0 {
			return result.shortfall("NO_MATCH")
		}
		pools = append(pools, pool{candidates: list})
	} else {
		seeds := q.RecentItemIDs
		if q.SeedItemID != "" {
			seeds = []string{q.SeedItemID}
		}
		for _, id := range seeds {
			skip[id] = true
			if !v.available(id, &result) {
				continue
			}
			pools = append(pools, pool{id, v.Build.Items[id][q.Scene]})
		}
		if len(pools) == 0 {
			return result.shortfall("SEED_UNAVAILABLE")
		}
	}
	groups := map[string]int{}
	for len(result.Items) < q.TopK {
		before := len(result.Items)
		for i := range pools {
			p := &pools[i]
			for len(p.candidates) > 0 {
				c := p.candidates[0]
				p.candidates = p.candidates[1:]
				id := c.ItemID
				if skip[id] || !v.available(id, &result) {
					continue
				}
				group := v.Policy[id].GroupID
				if group != "" && s.MaxPerGroup > 0 {
					if groups[group] >= s.MaxPerGroup {
						result.note("GROUP_LIMIT", id+" 已达同组上限")
						continue
					}
					groups[group]++
				}
				skip[id] = true
				result.Items = append(result.Items, Entry{ItemID: id, Reason: c.Reason, Rank: len(result.Items) + 1})
				detail := engine.Explain(v.Policy[p.seed], v.Policy[id], c, s, v.ObservedAt)
				result.note("", fmt.Sprintf("第 %d 位 %s，%s", len(result.Items), id, detail))
				break
			}
			if len(result.Items) >= q.TopK {
				break
			}
		}
		if before == len(result.Items) {
			return result.shortfall("POOL_EXHAUSTED")
		}
	}
	return result, nil
}

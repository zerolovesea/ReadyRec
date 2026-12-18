package engine

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"

	"readyrec/internal/dataset"
)

// Build 在所有场景完成后一次返回不可变结果。共享训练签名只拟合一次，失败不返回部分结果。
func Build(ctx context.Context, d *dataset.Snapshot, strategy, scenes json.RawMessage, previous map[string]dataset.Item, trainers ...Trainer) (*BuildResult, error) {
	models := fits{cache: map[string]*fitted{}}
	if len(trainers) > 0 {
		models.trainer = trainers[0]
	}
	return build(ctx, d, strategy, scenes, previous, models)
}

func build(ctx context.Context, d *dataset.Snapshot, strategy, scenes json.RawMessage, previous map[string]dataset.Item, models fits) (*BuildResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d == nil || len(d.Items) == 0 {
		return nil, dataset.Problem("CATALOG_REQUIRED", "请先物化一份完整目录")
	}
	var mapping dataset.Mapping
	if json.Unmarshal(d.Mapping, &mapping) != nil {
		return nil, dataset.Problem("INVALID_MAPPING", "无法读取目录映射")
	}
	all, err := ParseStrategies(strategy, scenes)
	if err != nil {
		return nil, err
	}
	active := activeItems(d.Items)
	features := map[string]dataset.Feature{}
	for _, f := range mapping.Features {
		features[f.Key] = f
	}
	names := []string{"default"}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		if name != "default" {
			names = append(names, name)
		}
	}
	for _, name := range names {
		if err := validate(name, all[name], mapping, features); err != nil {
			return nil, err
		}
	}
	b := &BuildResult{Strategies: all, Items: map[string]Pools{}, Subjects: map[string]Pools{}, Behavior: map[string]Pools{}, Weights: map[string][]byte{}}
	for id := range d.Items {
		b.Items[id] = Pools{}
	}
	nonempty := 0
	for id, tags := range d.Subjects {
		b.Subjects[id] = Pools{}
		if len(tags) > 0 {
			nonempty++
		}
	}
	b.Report = map[string]any{"catalog_digest": d.CatalogDigest, "catalog_complete": true, "active_count": len(active), "subject_count": len(d.Subjects), "nonempty_subjects": nonempty, "changes": changes(d.Items, previous), "feature_stats": featureStats(mapping, d.Items, all)}
	reports := []map[string]any{}

	for _, name := range names {
		report, err := b.scene(ctx, d, name, features, active, &models)
		if err != nil {
			return nil, err
		}
		reports = append(reports, report)
		if name == "default" {
			for _, field := range []string{"covered_count", "limited_count", "matched_subjects", "training"} {
				if v, ok := report[field]; ok {
					b.Report[field] = v
				}
			}
			b.examples(active)
		}
	}
	if models.samples != nil {
		b.EventStats = models.samples.stats
	}
	b.Report["scene_reports"] = reports
	return b, ctx.Err()
}

func validate(name string, s Strategy, m dataset.Mapping, features map[string]dataset.Feature) error {
	reject := func(code, msg string) error { return dataset.Problem(code, msg, dataset.Issue{Scene: name}) }
	if len(s.Recall) == 0 || len(s.Recall) > 3 || len(s.Rank) > 3 || s.MaxPerGroup < 0 || s.MaxPerGroup > 20 || (s.Merge != "priority" && s.Merge != "round_robin") {
		return reject("INVALID_RECIPE", "请检查场景召回、合并方式和组限")
	}
	if s.MaxPerGroup > 0 && m.GroupID == "" {
		return reject("INVALID_MAPPING", "组限需要先绑定分组列")
	}
	behavior := 0
	seen := map[Branch]bool{}
	for _, branch := range s.Recall {
		if seen[branch] {
			return reject("INVALID_RECIPE", "召回方式不能重复")
		}
		seen[branch] = true
		switch branch.Name {
		case "title":
			if m.Title == "" {
				return reject("INVALID_MAPPING", "请先选择标题列")
			}
		case "category":
			if m.CategoryID == "" {
				return reject("INVALID_MAPPING", "请先选择栏目列")
			}
		case "next_item_v1", "transition_count":
			behavior++
		case "":
			f, ok := features[branch.Feature]
			if !ok {
				return reject("UNKNOWN_FEATURE", "请先绑定召回特征")
			}
			if !slices.Contains([]string{"category", "tags", "vector"}, f.Kind) {
				return reject("FEATURE_TYPE_MISMATCH", "召回只支持类别、标签或向量")
			}
		default:
			return reject("INVALID_RECIPE", "所选算法未登记")
		}
	}
	if behavior > 1 || behavior == len(s.Recall) {
		return reject("INVALID_RECIPE", "行为召回最多一路，并须选择至少一种内容召回")
	}
	if s.InterestFeature != "" && features[s.InterestFeature].Kind != "tags" {
		return reject("FEATURE_TYPE_MISMATCH", "兴趣匹配只能绑定目录标签")
	}
	used := map[string]bool{}
	for _, r := range s.Rank {
		f, ok := features[r.Feature]
		if !ok {
			return reject("UNKNOWN_FEATURE", "请先绑定排序特征")
		}
		if used[r.Feature] || r.Weight <= 0 || r.Weight > 5 {
			return reject("INVALID_RECIPE", "排序特征不能重复且权重须在 (0,5] 内")
		}
		used[r.Feature] = true
		switch r.Mode {
		case "higher", "lower":
			if f.Kind != "number" || r.Max <= r.Min || math.IsInf(r.Max-r.Min, 0) {
				return reject("FEATURE_TYPE_MISMATCH", "请指定数值特征和有效的最小值、最大值")
			}
		case "closer":
			if f.Kind != "number" || r.Span <= 0 {
				return reject("FEATURE_TYPE_MISMATCH", "请指定数值特征和正跨度")
			}
		case "newer":
			if f.Kind != "time" || r.Days <= 0 {
				return reject("FEATURE_TYPE_MISMATCH", "请指定时间特征和正天数")
			}
		default:
			return reject("INVALID_RECIPE", "请指定有效的排序方式")
		}
	}
	return nil
}

type scorer struct {
	index    index
	vectors  []top
	reason   string
	behavior *fitted
}

func (b *BuildResult) scene(ctx context.Context, d *dataset.Snapshot, name string, features map[string]dataset.Feature, active []dataset.Item, models *fits) (map[string]any, error) {
	s := b.Strategies[name]
	report := map[string]any{"scene": name}
	branches := make([]scorer, len(s.Recall))
	for i, branch := range s.Recall {
		sc := &branches[i]
		switch branch.Name {
		case "title":
			sc.reason = "TITLE_SIMILAR"
		case "category":
			sc.reason = "SAME_CATEGORY"
		case "transition_count", "next_item_v1":
			trained, err := models.fit(ctx, d, branch.Name, s)
			if err != nil {
				return nil, err
			}
			sc.behavior = trained
			sc.reason = "OFTEN_NEXT"
			if branch.Name == "next_item_v1" {
				sc.reason = "LEARNED_NEXT"
				b.Weights[trained.digest] = trained.weights
			}
			report["training"] = trained.report
			report["training_digest"] = trained.digest
			continue
		default:
			f := features[branch.Feature]
			switch f.Kind {
			case "vector":
				pools, err := vectors(ctx, active, f, s.Rank, d.ObservedAt)
				if err != nil {
					return nil, err
				}
				sc.vectors = pools
				sc.reason = "VECTOR_SIMILAR"
				continue
			case "category":
				sc.reason = "SAME_VALUE"
			case "tags":
				sc.reason = "SHARED_TAGS"
			}
		}
		sc.index = termIndex(active, branch)
	}
	work := newScratch(len(active))
	covered, limited, matched := 0, 0, 0
	for i, q := range active {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lists := make([][]Candidate, len(branches))
		for j, sc := range branches {
			var candidates top
			switch sc.reason {
			case "SAME_CATEGORY", "SAME_VALUE":
				candidates = sc.index.category(i, s.Rank, d.ObservedAt)
			case "VECTOR_SIMILAR":
				candidates = sc.vectors[i]
			case "OFTEN_NEXT", "LEARNED_NEXT":
				for _, id := range sc.behavior.ids[q.ID] {
					lists[j] = append(lists[j], Candidate{ItemID: id, Reason: sc.reason, Branch: j})
				}
				if b.Behavior[q.ID] == nil {
					b.Behavior[q.ID] = Pools{}
				}
				b.Behavior[q.ID][sc.behavior.digest] = lists[j]
				continue
			default:
				var hitLimit bool
				candidates, hitLimit = sc.index.match(sc.index.terms[i], i, work, s.Rank, d.ObservedAt)
				if hitLimit {
					limited++
				}
			}
			lists[j] = candidates.ordered(sc.reason, j)
		}
		pool := merge(lists, s.Merge)
		if len(pool) > 0 {
			covered++
		}
		b.Items[q.ID][name] = pool
	}
	entries := []string{"seed_item_id", "recent_item_ids"}
	if s.InterestFeature != "" {
		idx := termIndex(active, Branch{Feature: s.InterestFeature})
		b.interestIndexes.Store(s.InterestFeature, idx)
		entries = append(entries, "interest_tags")
		if len(d.Subjects) > 0 {
			entries = append(entries, "subject_id")
		}
		for key, terms := range d.Subjects {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			ranked, hitLimit := idx.match(terms, -1, work, nil, d.ObservedAt)
			if hitLimit {
				limited++
			}
			if len(ranked) > 0 {
				matched++
			}
			b.Subjects[key][name] = ranked.ordered("INTEREST_MATCH", 0)
		}
	}
	report["entries"] = entries
	report["matched_subjects"] = matched
	report["covered_count"] = covered
	report["limited_count"] = limited
	return report, nil
}

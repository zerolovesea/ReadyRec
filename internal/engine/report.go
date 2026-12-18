package engine

import (
	"maps"
	"slices"

	"readyrec/internal/dataset"
)

func (b *BuildResult) examples(active []dataset.Item) {
	samples, empty := []string{}, []string{}
	for _, item := range active {
		if len(b.Items[item.ID]["default"]) == 0 {
			if len(empty) < 10 {
				empty = append(empty, item.ID)
			}
		} else if len(samples) < 10 {
			samples = append(samples, item.ID)
		}
	}
	b.Report["sample_ids"] = samples
	b.Report["empty_examples"] = empty
}

func changes(current, previous map[string]dataset.Item) []map[string]any {
	kinds := map[string][]string{}
	for id, item := range current {
		old, ok := previous[id]
		if !ok {
			kinds["added"] = append(kinds["added"], id)
		} else if old.Active != item.Active {
			kinds["status_changed"] = append(kinds["status_changed"], id)
		}
	}
	for id := range previous {
		if _, exists := current[id]; !exists {
			kinds["removed"] = append(kinds["removed"], id)
		}
	}
	result := []map[string]any{}
	for _, kind := range slices.Sorted(maps.Keys(kinds)) {
		ids := kinds[kind]
		slices.Sort(ids)
		result = append(result, map[string]any{"kind": kind, "count": len(ids), "sample_ids": ids[:min(10, len(ids))]})
	}
	return result
}

func featureStats(m dataset.Mapping, items map[string]dataset.Item, scenes map[string]Strategy) []map[string]any {
	result := []map[string]any{}
	for _, f := range m.Features {
		uses := map[string]bool{}
		if m.GroupID == f.Column {
			uses["group"] = true
		}
		var ranges []RankRule
		for _, s := range scenes {
			if s.InterestFeature == f.Key {
				uses["recall"] = true
			}
			for _, r := range s.Recall {
				if r.Feature == f.Key {
					uses["recall"] = true
				}
			}
			for _, r := range s.Rank {
				if r.Feature == f.Key {
					uses["rank"] = true
					if r.Mode == "higher" || r.Mode == "lower" {
						ranges = append(ranges, r)
					}
				}
			}
		}
		var low, high float64
		valid, clipped := 0, 0
		for _, item := range items {
			v, ok := item.Features[f.Key]
			if !ok {
				continue
			}
			if valid == 0 || v.Number < low {
				low = v.Number
			}
			if valid == 0 || v.Number > high {
				high = v.Number
			}
			valid++
			for _, rule := range ranges {
				if v.Number < rule.Min || v.Number > rule.Max {
					clipped++
					break
				}
			}
		}
		entry := map[string]any{"key": f.Key, "valid": valid, "missing": len(items) - valid, "clipped": clipped, "uses": append([]string{}, slices.Sorted(maps.Keys(uses))...)}
		if valid > 0 && f.Kind == "number" {
			entry["numeric_range"] = []float64{low, high}
		}
		result = append(result, entry)
	}
	return result
}

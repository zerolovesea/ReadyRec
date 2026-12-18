package engine

import (
	"maps"
	"slices"
	"time"

	"readyrec/internal/dataset"
)

func activeItems(items map[string]dataset.Item) []dataset.Item {
	result := make([]dataset.Item, 0, len(items))
	for _, id := range slices.Sorted(maps.Keys(items)) {
		if item := items[id]; item.Active {
			result = append(result, item)
		}
	}
	return result
}

// MatchTerms 在固定场景目录索引上查询临时兴趣。首次读取恢复后的版本时惰性建索引。
// 调用者须保证同一 BuildResult 的 items 始终为该策略完整目录。
func (b *BuildResult) MatchTerms(items map[string]dataset.Item, feature string, terms []string) []Candidate {
	cached, exists := b.interestIndexes.Load(feature)
	if !exists {
		cached, _ = b.interestIndexes.LoadOrStore(feature, termIndex(activeItems(items), Branch{Feature: feature}))
	}
	idx := cached.(index)
	words := slices.Clone(terms)
	slices.Sort(words)
	results, _ := idx.match(slices.Compact(words), -1, newScratch(len(idx.active)), nil, time.Time{})
	return results.ordered("INTEREST_MATCH", 0)
}

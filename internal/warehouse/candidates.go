package warehouse

import (
	"cmp"
	"context"
	"slices"
)

// JVM 按主体、召回路和路内位置排序。每次仅保留一人的三路候选，最大 180 行。
type candidateRow struct {
	ID    string `parquet:"sample_id"`
	Item  string `parquet:"item_id"`
	Route string `parquet:"route"`
	Pos   int32  `parquet:"pos"`
}

type positions struct{ cf, interest, popular int }
type scoredItem struct {
	item  string
	score float64
	best  int
}

func (p positions) reason() string {
	switch {
	case p.cf == 0 && p.interest == 0:
		return "POPULAR"
	case p.cf == 0 || p.interest > 0 && p.interest < p.cf:
		return "INTEREST_MATCH"
	default:
		return "ITEM_CF"
	}
}

type routes struct {
	positions map[string]positions
	next      positions
	backup    []string
	main      []scoredItem
	counts    map[string]int
}

func (r *routes) reset() {
	clear(r.positions)
	clear(r.counts)
	r.next = positions{}
	r.main, r.backup = r.main[:0], r.backup[:0]
}

// 下标从一开始，每路单独连续且同物品只能出现一次。不同路允许召回相同物品。
func (r *routes) add(s Strategy, row candidateRow) bool {
	p := r.positions[row.Item]
	n := int(row.Pos)
	switch row.Route {
	case "cf":
		if n != r.next.cf+1 || n > s.CFLimit || p.cf != 0 {
			return false
		}
		r.next.cf, p.cf = n, n
	case "interest":
		if n != r.next.interest+1 || n > s.ContentLimit || p.interest != 0 {
			return false
		}
		r.next.interest, p.interest = n, n
	case "popular":
		if n != r.next.popular+1 || n > s.FallbackLimit || p.popular != 0 {
			return false
		}
		r.next.popular, p.popular = n, n
		r.backup = append(r.backup, row.Item)
	default:
		return false
	}
	r.positions[row.Item] = p
	return true
}

// 用候选重算 RRF、主池截断、热门补位、组限和首路理由，逐名次比对最终输出。
func (r *routes) matches(s Strategy, active map[string]string, row *subjectRows) bool {
	if row == nil || !row.covered {
		return false
	}
	if s.CFLimit > 0 || s.ContentLimit > 0 {
		for id, p := range r.positions {
			if p.cf == 0 && p.interest == 0 {
				continue
			}
			item := scoredItem{item: id, best: 101}
			for _, pos := range []int{p.cf, p.interest} {
				if pos > 0 {
					item.score += 1 / float64(60+pos)
					item.best = min(item.best, pos)
				}
			}
			r.main = append(r.main, item)
		}
		slices.SortFunc(r.main, func(a, b scoredItem) int {
			return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.best, b.best), cmp.Compare(a.item, b.item))
		})
	}
	n := 0
	accept := func(item string) bool {
		if n == s.TopK || slices.Contains(row.items[:n], item) {
			return true
		}
		if group := active[item]; group != "" {
			if r.counts[group] >= s.MaxPerGroup {
				return true
			}
			r.counts[group]++
		}
		if n >= len(row.items) || row.items[n] != item || row.reasons[n] != r.positions[item].reason() {
			return false
		}
		n++
		return true
	}
	for _, item := range r.main[:min(len(r.main), s.PoolSize)] {
		if !accept(item.item) {
			return false
		}
	}
	for _, item := range r.backup {
		if !accept(item) {
			return false
		}
	}
	return n == len(row.items)
}

func verifyRoutes(ctx context.Context, root string, part Part, s Strategy, active map[string]string, rows map[string]*subjectRows, excluded map[exclusionRow]bool) error {
	if part.Rows > int64(len(rows))*int64(s.CFLimit+s.ContentLimit+s.FallbackLimit) {
		return ErrCoverage
	}
	r := routes{positions: make(map[string]positions), counts: make(map[string]int)}
	last := ""
	var matched int
	finish := func() error {
		if last == "" {
			return nil
		}
		if !r.matches(s, active, rows[last]) {
			return ErrCoverage
		}
		matched += len(rows[last].items)
		return nil
	}
	if err := scan(ctx, root, part, func(row candidateRow) error {
		if _, ok := active[row.Item]; !ok || row.Item == "" || rows[row.ID] == nil || excluded[exclusionRow{row.ID, row.Item}] {
			return ErrCoverage
		}
		if row.ID != last {
			if last > row.ID || finish() != nil {
				return ErrCoverage
			}
			r.reset()
			last = row.ID
		}
		if !r.add(s, row) {
			return ErrCoverage
		}
		return nil
	}); err != nil {
		return err
	}
	if err := finish(); err != nil {
		return err
	}
	for _, row := range rows {
		matched -= len(row.items)
	}
	if matched != 0 {
		return ErrCoverage
	}
	return nil
}

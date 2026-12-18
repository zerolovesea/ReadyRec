package engine

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	"readyrec/internal/dataset"
)

func titleTerms(display string) []string {
	normalized := cases.Fold().String(norm.NFKC.String(display))
	terms := []string{}
	run := []rune{}
	han := false
	flush := func() {
		if len(run) == 0 {
			return
		}
		if han && len(run) > 1 {
			for i := 1; i < len(run); i++ {
				terms = append(terms, string(run[i-1:i+1]))
			}
		} else {
			terms = append(terms, string(run))
		}
		run = run[:0]
	}
	for _, r := range normalized {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			flush()
			continue
		}
		current := unicode.Is(unicode.Han, r)
		if current != han {
			flush()
		}
		han = current
		run = append(run, r)
	}
	flush()
	slices.Sort(terms)
	return slices.Compact(terms)
}

func overlap(a, b []string) (int, int) {
	common := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch cmp.Compare(a[i], b[j]) {
		case -1:
			i++
		case 1:
			j++
		default:
			common++
			i++
			j++
		}
	}
	return common, len(a) + len(b) - common
}

func jaccard(a, b []string) float64 {
	common, union := overlap(a, b)
	if union == 0 {
		return 0
	}
	return float64(common) / float64(union)
}

func cosine(a, b []float64) float64 {
	if len(a) != len(b) {
		return 0
	}
	dot := 0.0
	for i, x := range a {
		dot += x * b[i]
	}
	return min(1, dot)
}

type index struct {
	active []dataset.Item
	terms  [][]string
	lists  map[string][]int
}

func termIndex(active []dataset.Item, branch Branch) index {
	idx := index{active: active, terms: make([][]string, len(active)), lists: map[string][]int{}}
	for i, item := range active {
		var terms []string
		switch branch.Name {
		case "title":
			terms = titleTerms(item.Title)
		case "category":
			terms = []string{item.CategoryID}
		default:
			v := item.Features[branch.Feature]
			terms = v.Tags
			if v.Category != "" {
				terms = []string{v.Category}
			}
		}
		idx.terms[i] = terms
		for _, word := range terms {
			if word != "" {
				idx.lists[word] = append(idx.lists[word], i)
			}
		}
	}
	return idx
}

// 每次构建和每个并发请求独占一份临时缓冲，不能放入共享索引。
// touched 只记录实际访问过的候选，检索后清除标记再复用容量。
type scratch struct {
	visited []bool
	touched []int
	words   []string
}

func newScratch(n int) *scratch { return &scratch{visited: make([]bool, n)} }

func (idx index) match(query []string, seed int, work *scratch, rules []RankRule, observed time.Time) (top, bool) {
	work.words = append(work.words[:0], query...)
	words := work.words
	slices.SortFunc(words, func(a, b string) int {
		if n := cmp.Compare(len(idx.lists[a]), len(idx.lists[b])); n != 0 {
			return n
		}
		return cmp.Compare(a, b)
	})
	touched := work.touched[:0]
	visited := work.visited
	remaining := 20000
	limited := false
search:
	for _, word := range words {
		for _, i := range idx.lists[word] {
			if remaining == 0 {
				limited = true
				break search
			}
			remaining--
			if i == seed || visited[i] {
				continue
			}
			visited[i] = true
			touched = append(touched, i)
		}
	}
	var result top
	work.touched = touched
	for _, i := range touched {
		visited[i] = false
		similarity := jaccard(query, idx.terms[i])
		if similarity <= 0 {
			continue
		}
		candidate := idx.active[i]
		score := similarity
		if seed >= 0 && len(rules) > 0 {
			score = weighted(idx.active[seed], candidate, similarity, rules, observed)
		}
		result.add(scored{candidate.ID, score, similarity})
	}
	return result, limited
}

func (idx index) category(seed int, rules []RankRule, observed time.Time) top {
	var result top
	if len(idx.terms[seed]) == 0 {
		return nil
	}
	for _, i := range idx.lists[idx.terms[seed][0]] {
		if i == seed {
			continue
		}
		candidate := idx.active[i]
		score := weighted(idx.active[seed], candidate, 1, rules, observed)
		result.add(scored{candidate.ID, score, 1})
		if len(rules) == 0 && len(result) == poolSize {
			break
		}
	}
	return result
}

// 只累加一次对称余弦，两端排名分别使用另一项的业务分。
func vectors(ctx context.Context, items []dataset.Item, feature dataset.Feature, rules []RankRule, observed time.Time) ([]top, error) {
	available := []int{}
	for i, v := range items {
		if len(v.Features[feature.Key].Vector) > 0 {
			available = append(available, i)
		}
	}
	n := int64(len(available))
	if n*(n-1)*int64(feature.Dimension)/2 > 20000000 {
		return nil, dataset.Problem("VECTOR_BUDGET_EXCEEDED", "请缩小候选目录或降低向量维度", dataset.Issue{Column: feature.Column})
	}
	pools := make([]top, len(items))
	for pos, i := range available {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a := items[i]
		for _, j := range available[pos+1:] {
			b := items[j]
			sim := cosine(a.Features[feature.Key].Vector, b.Features[feature.Key].Vector)
			if sim <= 0 {
				continue
			}
			pools[i].add(scored{b.ID, weighted(a, b, sim, rules, observed), sim})
			pools[j].add(scored{a.ID, weighted(b, a, sim, rules, observed), sim})
		}
	}
	return pools, nil
}

func contribution(q, x dataset.Item, r RankRule, observed time.Time) float64 {
	v, exists := x.Features[r.Feature]
	if !exists {
		return 0
	}
	switch r.Mode {
	case "higher", "lower":
		u := max(0, min(1, (v.Number-r.Min)/(r.Max-r.Min)))
		if r.Mode == "lower" {
			return 1 - u
		}
		return u
	case "closer":
		if base, ok := q.Features[r.Feature]; ok {
			return math.Max(0, 1-math.Abs(base.Number-v.Number)/r.Span)
		}
	case "newer":
		age := float64(observed.UnixMicro() - v.TimeUS)
		return max(0, 1-age/(float64(r.Days)*86400e6))
	}
	return 0
}

func weighted(q, x dataset.Item, similarity float64, rules []RankRule, observed time.Time) float64 {
	value, total := similarity, 1.0
	for _, r := range rules {
		total += r.Weight
		value += r.Weight * contribution(q, x, r, observed)
	}
	return value / total
}

// Explain 以冻结的原策略特征重算管理端贡献，不返回向量、原始标签或主体身份。
func Explain(q, x dataset.Item, c Candidate, strategy Strategy, observed time.Time) string {
	if c.Reason == "INTEREST_MATCH" {
		return "兴趣与目录标签匹配"
	}
	if c.Reason == "OFTEN_NEXT" {
		return "来自训练段的相邻转移次数"
	}
	if c.Reason == "LEARNED_NEXT" {
		return "来自单步预测模型"
	}
	if c.Branch < 0 || c.Branch >= len(strategy.Recall) {
		return c.Reason
	}
	key := strategy.Recall[c.Branch].Feature
	s := 1.0
	label := "属于同一栏目"
	switch c.Reason {
	case "TITLE_SIMILAR":
		common, union := overlap(titleTerms(q.Title), titleTerms(x.Title))
		if union > 0 {
			s = float64(common) / float64(union)
		} else {
			s = 0
		}
		label = fmt.Sprintf("标题有 %d 个相同词，共 %d 个不同词", common, union)
	case "SAME_VALUE":
		label = "所选类别相同"
	case "SHARED_TAGS":
		label = "包含相同标签"
		s = jaccard(q.Features[key].Tags, x.Features[key].Tags)
	case "VECTOR_SIMILAR":
		label = "向量相近"
		s = cosine(q.Features[key].Vector, x.Features[key].Vector)
	}
	var details strings.Builder
	fmt.Fprintf(&details, "%s，相似度 %.4f", label, s)
	for _, r := range strategy.Rank {
		fmt.Fprintf(&details, "，%s 贡献 %.4f × %.2f", r.Feature, contribution(q, x, r, observed), r.Weight)
	}
	if len(strategy.Rank) > 0 {
		fmt.Fprintf(&details, "，加权分 %.4f", weighted(q, x, s, strategy.Rank, observed))
	}
	return details.String()
}

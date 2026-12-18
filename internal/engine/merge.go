package engine

import (
	"cmp"
	"slices"
)

const poolSize = 50

type scored struct {
	id                string
	score, similarity float64
}

// 比较结果小于零时 a 应排在 b 之前。堆顶始终是最差的一项。
func compare(a, b scored) int {
	if n := cmp.Compare(b.score, a.score); n != 0 {
		return n
	}
	if n := cmp.Compare(b.similarity, a.similarity); n != 0 {
		return n
	}
	return cmp.Compare(a.id, b.id)
}

type top []scored

func (h *top) add(v scored) {
	if len(*h) < poolSize {
		*h = append(*h, v)
		for i := len(*h) - 1; i > 0; {
			p := (i - 1) / 2
			if compare((*h)[p], (*h)[i]) >= 0 {
				break
			}
			(*h)[p], (*h)[i] = (*h)[i], (*h)[p]
			i = p
		}
		return
	}
	if compare(v, (*h)[0]) >= 0 {
		return
	}
	i := 0
	for i*2+1 < len(*h) {
		j := 2*i + 1
		if j+1 < len(*h) && compare((*h)[j+1], (*h)[j]) > 0 {
			j++
		}
		if compare(v, (*h)[j]) >= 0 {
			break
		}
		(*h)[i] = (*h)[j]
		i = j
	}
	(*h)[i] = v
}

func (h top) ordered(reason string, branch int) []Candidate {
	slices.SortFunc(h, compare)
	result := make([]Candidate, len(h))
	for i, item := range h {
		result[i] = Candidate{ItemID: item.id, Reason: reason, Branch: branch}
	}
	return result
}

// priority 耗尽一路再读下一路，轮流时跳过重复项不占名额。记录第一次贡献的分支。
func merge(lists [][]Candidate, method string) []Candidate {
	used := map[string]bool{}
	cursor := make([]int, len(lists))
	result := []Candidate{}
	for len(result) < poolSize {
		start := len(result)
		for i, list := range lists {
			for cursor[i] < len(list) && len(result) < poolSize {
				c := list[cursor[i]]
				cursor[i]++
				if used[c.ItemID] {
					continue
				}
				result = append(result, c)
				used[c.ItemID] = true
				if method == "round_robin" {
					break
				}
			}
		}
		if start == len(result) {
			break
		}
	}
	return result
}

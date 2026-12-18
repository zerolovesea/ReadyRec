package dataset

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
)

type step struct {
	Op, Name, Left, Right, Value, As, Missing string
	LeftOn                                    []string `json:"left_on"`
	RightOn                                   []string `json:"right_on"`
}

type joinStats struct {
	Name          string `json:"name"`
	LeftRows      int    `json:"left_rows"`
	MatchedRows   int    `json:"matched_rows"`
	MultiRows     int    `json:"multi_rows"`
	OrphanRows    int    `json:"orphan_rows"`
	DuplicateKeys int    `json:"duplicate_keys"`
	ExpandedRows  int    `json:"expanded_rows"`
	OutputRows    int    `json:"output_rows"`
}

func (t *Table) indexes(names ...string) ([]int, error) {
	result := make([]int, len(names))
	for i, col := range names {
		result[i] = slices.Index(t.Columns, col)
		if result[i] < 0 {
			return nil, Problem("INVALID_MAPPING", "请重新绑定缺失的列", Issue{Column: col})
		}
	}
	return result, nil
}

func appendRows(ctx context.Context, left, right *Table) (*Table, error) {
	ids, err := right.indexes(left.Columns...)
	if err != nil || len(left.Columns) != len(right.Columns) {
		return nil, Problem("SCHEMA_CHANGED", "追加前请确认两表列名与含义一致")
	}
	out := &Table{Columns: left.Columns, Rows: slices.Clone(left.Rows)}
	if len(left.Rows)+len(right.Rows) > 10000 {
		return nil, Problem("BUDGET_EXCEEDED", "追加后超过单表行数限制")
	}
	for _, r := range right.Rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		values := make([]Cell, len(ids))
		for i, id := range ids {
			values[i] = r.Values[id]
		}
		out.Rows = append(out.Rows, Row{Number: r.Number, Values: values})
	}
	return out, out.Check()
}

// 使用定长元组，避免分隔符拼接造成碰撞。含空分量的键不参与关联。
func tuple(r Row, ids []int) ([3]string, bool) {
	var key [3]string
	for i, col := range ids {
		c := r.Values[col]
		if c.Null || c.Value == "" {
			return key, false
		}
		key[i] = c.Value
	}
	return key, true
}

type aggregate struct {
	count   int
	values  []string
	value   Cell
	matched bool
}

func join(ctx context.Context, left, right *Table, s step) (*Table, joinStats, error) {
	stats := joinStats{Name: s.Name, LeftRows: len(left.Rows), OrphanRows: len(right.Rows)}
	if len(s.LeftOn) < 1 || len(s.LeftOn) > 3 || len(s.LeftOn) != len(s.RightOn) || slices.Contains(left.Columns, s.As) || (s.Op != "lookup" && s.Op != "collect_set") {
		return nil, stats, Problem("INVALID_RECIPE", "请检查关联方式、键数以及新增列是否重名", Issue{Step: s.Name})
	}
	li, err := left.indexes(s.LeftOn...)
	if err != nil {
		return nil, stats, err
	}
	ri, err := right.indexes(s.RightOn...)
	if err != nil {
		return nil, stats, err
	}
	vi, err := right.indexes(s.Value)
	if err != nil {
		return nil, stats, err
	}
	groups := map[[3]string]*aggregate{}
	for _, r := range right.Rows {
		if err := ctx.Err(); err != nil {
			return nil, stats, err
		}
		k, ok := tuple(r, ri)
		g := groups[k]
		if s.Op == "lookup" && (!ok || g != nil) {
			return nil, stats, Problem("JOIN_NOT_UNIQUE", "请清除右表空键或重复键，明细表请改为归集", Issue{Step: s.Name, Row: r.Number, Column: s.RightOn[0]})
		}
		if !ok {
			continue
		}
		if g == nil {
			g = &aggregate{}
			groups[k] = g
		}
		g.count++
		if g.count == 2 {
			stats.DuplicateKeys++
		}
		g.value = r.Values[vi[0]]
		if !g.value.Null && g.value.Value != "" {
			g.values = append(g.values, g.value.Value)
		}
	}
	if s.Op == "collect_set" {
		for _, g := range groups {
			sort.Strings(g.values)
			b, _ := json.Marshal(slices.Compact(append([]string{}, g.values...)))
			g.value = Cell{Value: string(b)}
		}
	}
	out := &Table{Columns: append(slices.Clone(left.Columns), s.As)}
	for _, r := range left.Rows {
		if err := ctx.Err(); err != nil {
			return nil, stats, err
		}
		k, ok := tuple(r, li)
		g := groups[k]
		value := Cell{Null: true}
		if ok && g != nil {
			if !g.matched {
				stats.OrphanRows -= g.count
				g.matched = true
			}
			stats.MatchedRows++
			stats.ExpandedRows += g.count
			if g.count > 1 {
				stats.MultiRows++
			}
			value = g.value
		} else {
			if s.Missing != "keep" {
				return nil, stats, Problem("JOIN_MISSING", "请补齐右表键，或将未命中策略改为保留", Issue{Step: s.Name, Row: r.Number, Column: s.LeftOn[0]})
			}
			if s.Op == "collect_set" {
				value = Cell{Value: "[]"}
			}
			stats.ExpandedRows++
		}
		out.Rows = append(out.Rows, Row{Number: r.Number, Values: append(slices.Clone(r.Values), value)})
	}
	stats.OutputRows = len(out.Rows)
	return out, stats, out.Check()
}

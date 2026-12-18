package data

import (
	"context"
	"readyrec/internal/studio/core"
	"slices"
	"sort"
)

type joinCheck struct {
	// The resolved output name may have acquired a table qualifier. Record it
	// rather than comparing the source column name with the chosen target.
	boundKey       string
	Input          int `json:"input"`
	Matched        int `json:"matched"`
	NullKeys       int `json:"null_keys"`
	LeftDuplicates int `json:"left_duplicates"`
	RightNullKeys  int `json:"right_null_keys"`
	Output         int `json:"output"`
}
type stats struct {
	Name     string  `json:"name"`
	Missing  int     `json:"missing"`
	Distinct int     `json:"distinct"`
	Numeric  bool    `json:"numeric"`
	Mean     float64 `json:"mean"`
	Min      float64 `json:"min"`
	P50      float64 `json:"p50"`
	P95      float64 `json:"p95"`
	Max      float64 `json:"max"`
}
type preview struct {
	matrix
	Total  int         `json:"total"`
	Stats  []stats     `json:"stats"`
	Checks []joinCheck `json:"checks"`
}

func (s Snapshot) find(name string) int {
	return slices.IndexFunc(s.Tables, func(t Table) bool { return t.Name == name })
}

func describe(name string, values []string) stats {
	st := stats{Name: name, Numeric: !isID(name)}
	uniq := map[string]bool{}
	numbers := make([]float64, 0, len(values))
	for _, v := range values {
		if v == "" {
			st.Missing++
			continue
		}
		uniq[v] = true
		if st.Numeric {
			n, ok := number(v)
			if !ok {
				st.Numeric = false
				continue
			}
			numbers = append(numbers, n)
		}
	}
	st.Distinct = len(uniq)
	if st.Numeric && len(numbers) > 0 {
		sort.Float64s(numbers)
		st.Min = numbers[0]
		st.Max = numbers[len(numbers)-1]
		st.P50 = numbers[(len(numbers)-1)/2]
		st.P95 = numbers[(len(numbers)-1)*95/100]
		for _, x := range numbers {
			st.Mean += x / float64(len(numbers))
		}
	} else {
		st.Numeric = false
	}
	return st
}

func sample(ctx context.Context, m matrix, checks []joinCheck) (preview, error) {
	result := preview{matrix: matrix{Columns: m.Columns, Rows: m.Rows[:min(50, len(m.Rows))]}, Total: len(m.Rows), Checks: checks}
	values := make([]string, len(m.Rows))
	for j, name := range m.Columns {
		if err := ctx.Err(); err != nil {
			return preview{}, err
		}
		for i, row := range m.Rows {
			values[i] = row[j]
		}
		result.Stats = append(result.Stats, describe(name, values))
	}
	return result, nil
}

// Each join must consume one previously bound relation and one new dimension.
// Retaining source-to-output indexes keeps duplicate column names unambiguous.
func assemble(ctx context.Context, s *core.Store, p string, snap Snapshot, flow Flow) (matrix, []joinCheck, error) {
	if hasHive(snap) {
		if err := validateHiveSet(snap); err != nil {
			return matrix{}, nil, err
		}
	}
	base := snap.find(flow.Base)
	if base < 0 {
		return matrix{}, nil, invalid("请选择有效的主表")
	}
	m, err := readTable(ctx, s, p, snap.Tables[base])
	if err != nil {
		return matrix{}, nil, err
	}
	bound := map[string]map[string]int{flow.Base: {}}
	for i, c := range m.Columns {
		bound[flow.Base][c] = i
	}
	checks := []joinCheck{}
	for edge, j := range flow.Joins {
		if err := ctx.Err(); err != nil {
			return matrix{}, nil, err
		}
		index := snap.find(j.Right)
		left, ok := bound[j.Left][j.Key]
		if !ok || index < 0 || bound[j.Right] != nil {
			return matrix{}, nil, invalid("关联 %s → %s 不可达或成环，请从主表逐级连接", j.Left, j.Right)
		}
		if j.Kind != "left" && j.Kind != "inner" {
			return matrix{}, nil, invalid("仅支持左连接或内连接")
		}
		right := snap.Tables[index]
		key := slices.Index(right.Columns, j.Foreign)
		if key < 0 {
			return matrix{}, nil, invalid("未找到 %s.%s", j.Right, j.Foreign)
		}
		src := snap.Tables[snap.find(j.Left)]
		leftType, rightType := src.Kinds[slices.Index(src.Columns, j.Key)], right.Kinds[key]
		if leftType != rightType {
			return matrix{}, nil, invalid("关联键 %s.%s（%s）与 %s.%s（%s）类型不同，请先统一字段类型", j.Left, j.Key, leftType, j.Right, j.Foreign, rightType)
		}
		dim, err := readTable(ctx, s, p, right)
		if err != nil {
			return matrix{}, nil, err
		}
		records := map[string][]string{}
		check := joinCheck{Input: len(m.Rows), boundKey: m.Columns[left]}
		for _, row := range dim.Rows {
			if row[key] == "" {
				check.RightNullKeys++
				continue
			}
			if records[row[key]] != nil {
				return matrix{}, nil, invalid("%s.%s 有重复键，多对一关联会增加行数，请先去重或聚合", j.Right, j.Foreign)
			}
			records[row[key]] = row
		}
		// A chained join from a dimension's key must use that dimension's
		// nullable value. Substituting the original fact key here would
		// resurrect an unmatched row in a later join.
		retainKey := slices.ContainsFunc(flow.Joins[edge+1:], func(next Join) bool {
			return next.Left == j.Right && next.Key == j.Foreign
		})
		mapping := map[string]int{}
		for k, c := range dim.Columns {
			if k == key && !retainKey {
				continue
			}
			mapping[c] = len(m.Columns)
			if slices.Contains(m.Columns, c) {
				c = j.Right + "." + c
				// Registered HTTP projections may already contain dotted
				// names. Never let a second column shadow a selected target.
				if slices.Contains(m.Columns, c) {
					return matrix{}, nil, invalid("关联产生重名列 %s，请修改来源列名或表名", c)
				}
			}
			m.Columns = append(m.Columns, c)
		}
		if len(m.Columns)*len(m.Rows) > cellLimit || len(m.Columns) > 128 {
			return matrix{}, nil, invalid("关联超过本机 180 万单元格或 128 列预算，请减少输入列")
		}
		bound[j.Right] = mapping
		joined := make([][]string, 0, len(m.Rows))
		seen := map[string]int{}
		for _, row := range m.Rows {
			k := row[left]
			if k == "" {
				check.NullKeys++
			} else {
				seen[k]++
				if seen[k] == 2 {
					check.LeftDuplicates++
				}
			}
			v := records[k]
			if v != nil {
				check.Matched++
			} else if j.Kind == "inner" {
				continue
			}
			out := make([]string, len(m.Columns))
			copy(out, row)
			if v != nil {
				for c, name := range dim.Columns {
					if c != key || retainKey {
						out[mapping[name]] = v[c]
					}
				}
			}
			joined = append(joined, out)
		}
		check.Output = len(joined)
		checks = append(checks, check)
		m.Rows = joined
	}
	if len(m.Rows) == 0 {
		return matrix{}, nil, invalid("关联后没有记录，请检查键映射或改为左连接")
	}
	return m, checks, nil
}

// Relation resolves a sealed local snapshot in the current project. Registered
// inputs are reauthorized by readTable. An empty table selects the sealed join.
func Relation(ctx context.Context, s *core.Store, project, snapshotID, table string) (columns []string, rows [][]string, err error) {
	var snap Snapshot
	if err = s.Get(ctx, project, "snapshot", snapshotID, &snap); err != nil {
		return nil, nil, err
	}
	var m matrix
	if table == "" {
		m, _, err = assemble(ctx, s, project, snap, Flow{snap.ID, snap.Base, snap.Joins})
	} else if idx := snap.find(table); idx >= 0 {
		m, err = readTable(ctx, s, project, snap.Tables[idx])
	} else {
		return nil, nil, invalid("表不属于该快照")
	}
	if err != nil {
		return nil, nil, err
	}
	return m.Columns, m.Rows, nil
}

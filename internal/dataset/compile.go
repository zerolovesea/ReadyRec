package dataset

import (
	"context"
	"encoding/json"
	"slices"
	"time"
)

type recipe struct {
	Mode       string
	Inputs     []struct{ Name string }
	Steps      []step
	Outputs    map[string]output
	ObservedAt time.Time `json:"observed_at"`
}

type output struct {
	From      string
	ParentID  string `json:"from_dataset_id"`
	Mapping   json.RawMessage
	SubjectID string `json:"subject_id"`
	Column    string
	Extract   TagRule
}

type compiled struct {
	tables  map[string]*Table
	digests map[string]string
	report  map[string]any
}

// 编译时只保留已声明别名。每个算子同时生成投影摘要，关联表的改变也使目录确认失效。
func compile(ctx context.Context, s recipe, tables map[string]*Table) (compiled, error) {
	c := compiled{tables: map[string]*Table{}, digests: map[string]string{}, report: map[string]any{}}
	if len(s.Inputs) == 0 || len(s.Inputs) > 8 || len(s.Steps) > 16 {
		return c, Problem("INVALID_RECIPE", "请提供 1 至 8 份输入，最多 16 个处理步骤")
	}
	columns := []map[string]any{}
	inputs := []map[string]any{}
	joins := []joinStats{}
	var total int64
	exact := true
	for _, input := range s.Inputs {
		if err := ctx.Err(); err != nil {
			return c, err
		}
		name := input.Name
		t := tables[name]
		if name == "" || c.tables[name] != nil || t == nil {
			return c, Problem("INVALID_RECIPE", "请确认输入名称唯一且对应的表已提供", Issue{Input: name})
		}
		if err := t.Check(); err != nil {
			return c, err
		}
		total += t.Bytes
		if total > 4*MaxBytes {
			return c, Problem("BUDGET_EXCEEDED", "请将输入总量减少至 40 MiB 以内")
		}
		if s.Mode == "profile" && len(t.Rows) > 1000 {
			copyTable := *t
			copyTable.Rows = t.Rows[:1000]
			t = &copyTable
			exact = false
		}
		c.tables[name] = t
		if s.Mode != "profile" {
			c.digests[name] = Digest([]any{t.Columns, t.Rows})
		}
		evidence := map[string]any{"name": name, "rows_read": len(t.Rows), "bytes_read": t.Bytes, "schema_digest": Digest(t.Columns)}
		if !t.ObservedAt.IsZero() {
			evidence["observed_at"] = t.ObservedAt.UTC()
			if t.ObservedAt.Before(s.ObservedAt) {
				return c, Problem("STALE_INPUT", "请将观察时间调整为不晚于各源完整水位", Issue{Input: name})
			}
		}
		inputs = append(inputs, evidence)
		for _, col := range t.Profile("table") {
			info := map[string]any{"input": name, "column": col.Name, "logical_type": col.ValueType, "evidence": col.HintReason, "missing": col.Missing, "distinct_count": len(t.Rows) - col.Missing - col.Duplicates}
			if col.Suggested != nil {
				info["suggested_role"] = *col.Suggested
			} else if col.FeatureHint != nil {
				info["suggested_role"] = *col.FeatureHint
			}
			columns = append(columns, info)
		}
	}
	for _, op := range s.Steps {
		l, r := c.tables[op.Left], c.tables[op.Right]
		if l == nil || r == nil || op.Name == "" || c.tables[op.Name] != nil {
			return c, Problem("INVALID_RECIPE", "请检查步骤名称与引用顺序，只能引用已存在的表", Issue{Step: op.Name})
		}
		if s.Mode == "profile" {
			c.tables[op.Name] = l
			continue
		}
		var out *Table
		var err error
		if op.Op == "append" {
			out, err = appendRows(ctx, l, r)
		} else {
			var stats joinStats
			out, stats, err = join(ctx, l, r, op)
			joins = append(joins, stats)
		}
		if err != nil {
			return c, err
		}
		total += out.Bytes
		if total > 8*MaxBytes {
			return c, Problem("BUDGET_EXCEEDED", "中间结果过大，请减少关联层数或缩减输入")
		}
		c.tables[op.Name] = out
		c.digests[op.Name] = Digest([]any{op, c.digests[op.Left], c.digests[op.Right]})
	}
	c.report = map[string]any{"exact": exact, "columns": columns, "inputs": inputs, "joins": joins}
	return c, nil
}

// Materialize 只处理已经授权的输入与父版本。父映射和行保持只读，不反向解析或续期。
// profile 和 preview 仅返回报告，只有 materialize 的精确输出可持久化。
func Materialize(ctx context.Context, spec json.RawMessage, tables map[string]*Table, parents map[string]*Snapshot) (*Snapshot, error) {
	var s recipe
	if json.Unmarshal(spec, &s) != nil || !slices.Contains([]string{"profile", "preview", "materialize"}, s.Mode) || (s.Mode != "profile" && len(s.Outputs) == 0) {
		return nil, Problem("INVALID_RECIPE", "请检查模式、输入表和输出角色")
	}
	if s.Mode == "profile" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	c, err := compile(ctx, s, tables)
	if err != nil {
		return nil, err
	}
	d := &Snapshot{Report: c.report, ObservedAt: s.ObservedAt.UTC().Truncate(time.Microsecond)}
	if s.Mode == "profile" {
		return d, ctx.Err()
	}
	for _, role := range []string{"catalog", "subjects", "events"} {
		out, exists := s.Outputs[role]
		if !exists {
			continue
		}
		if out.ParentID != "" {
			parent := parents[out.ParentID]
			if parent == nil || (role == "catalog" && parent.Items == nil) || (role == "subjects" && parent.Subjects == nil) || (role == "events" && parent.Events == nil) {
				return nil, Problem("INVALID_RECIPE", "请选用已物化且包含同一输出角色的父版本")
			}
			switch role {
			case "catalog":
				d.Items, d.Mapping, d.CatalogDigest = parent.Items, parent.Mapping, parent.CatalogDigest
			case "subjects":
				d.Subjects = parent.Subjects
			case "events":
				d.Events = parent.Events
			}
			continue
		}
		t := c.tables[out.From]
		if t == nil {
			return nil, Problem("INVALID_RECIPE", "输出引用了不存在的输入或步骤", Issue{Input: out.From})
		}
		switch role {
		case "catalog":
			err = d.catalog(ctx, out, t, s.Mode == "preview")
			if err == nil {
				var mapping Mapping
				if json.Unmarshal(out.Mapping, &mapping) != nil {
					return nil, Problem("INVALID_MAPPING", "目录映射无效")
				}
				d.CatalogDigest = Digest([]any{"catalog.v1", c.digests[out.From], mapping, d.Items})
			}
		case "subjects":
			err = d.subjects(ctx, out, t)
		case "events":
			err = d.events(ctx, out, t)
		}
		if err != nil {
			return nil, err
		}
	}
	if d.Subjects != nil {
		empty := 0
		for _, terms := range d.Subjects {
			if len(terms) == 0 {
				empty++
			}
		}
		d.Report["subjects"] = len(d.Subjects)
		d.Report["empty_subjects"] = empty
	}
	if s.Mode == "preview" {
		return &Snapshot{Report: d.Report}, ctx.Err()
	}
	d.Report["digest"] = Digest([]any{"dataset.v1", d.CatalogDigest, d.Subjects, d.Events, d.ObservedAt})
	return d, ctx.Err()
}

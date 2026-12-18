package dataset

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"
)

func columns(t *Table, names ...string) (map[string]int, error) {
	c := map[string]int{}
	for i, name := range t.Columns {
		c[name] = i
	}
	c[""] = -1
	for _, name := range names {
		if _, ok := c[name]; !ok {
			return nil, Problem("INVALID_MAPPING", "请重新绑定缺失的列", Issue{Column: name})
		}
	}
	return c, nil
}

func (r Row) text(i int) string {
	if i < 0 || r.Values[i].Null {
		return ""
	}
	return r.Values[i].Value
}

func (r Row) id(i int) (string, bool) {
	id := r.text(i)
	return id, ValidID(id) && !r.Values[i].Numeric
}

func (d *Snapshot) catalog(ctx context.Context, out output, t *Table, preview bool) error {
	var m Mapping
	if json.Unmarshal(out.Mapping, &m) != nil || m.ItemID == "" || (!m.Availability.AllPublic && (m.Availability.Column == "" || m.Availability.Active == m.Availability.Inactive)) {
		return Problem("INVALID_MAPPING", "请指定目录编号和两个不同的上架状态，或确认全部公开")
	}
	d.Mapping = out.Mapping
	names := []string{m.ItemID, m.Title, m.CategoryID, m.GroupID, m.Availability.Column}
	rules := map[string]TagRule{}
	keys := map[string]bool{}
	stats := map[string]*tagStats{}
	for _, f := range m.Features {
		if keys[f.Key] || f.Column == "" {
			return Problem("INVALID_MAPPING", "请为每个特征选择列和唯一键", Issue{Column: f.Column})
		}
		keys[f.Key] = true
		names = append(names, f.Column)
		if f.Kind == "tags" {
			rule, err := f.rule()
			if err != nil {
				return err
			}
			rules[f.Key] = rule
			stats[f.Key] = &tagStats{Key: f.Key}
		}
	}
	idx, err := columns(t, names...)
	if err != nil {
		return err
	}
	d.Items = make(map[string]Item, len(t.Rows))
	var review []Issue
	for _, r := range t.Rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		id, ok := r.id(idx[m.ItemID])
		at := Issue{Input: out.From, Row: r.Number, Column: m.ItemID}
		if !ok {
			return Problem("INVALID_ID", "请使用 1 至 128 字符的文本编号，不含控制字符或首尾空白", at)
		}
		if _, exists := d.Items[id]; exists {
			return Problem("DUPLICATE_ID", "目录编号重复，请保证每个编号只有一行", at)
		}
		item := Item{ID: id, Title: r.text(idx[m.Title]), CategoryID: strings.TrimSpace(r.text(idx[m.CategoryID])), GroupID: r.text(idx[m.GroupID]), Active: true, Features: map[string]Value{}}
		if !m.Availability.AllPublic {
			switch r.text(idx[m.Availability.Column]) {
			case m.Availability.Active:
			case m.Availability.Inactive:
				item.Active = false
			default:
				at.Column = m.Availability.Column
				return Problem("INVALID_AVAILABILITY", "存在未确认的状态，请补齐所有行的上架或下架值", at)
			}
		}
		for _, f := range m.Features {
			raw := r.text(idx[f.Column])
			at.Column = f.Column
			if f.Kind == "tags" {
				terms, bad := stats[f.Key].parse(raw, rules[f.Key])
				if bad {
					review = append(review, at)
				}
				if len(terms) > 0 {
					item.Features[f.Key] = Value{Tags: terms}
				}
			} else if strings.TrimSpace(raw) != "" {
				value, ok := parseFeature(f, raw, d.ObservedAt)
				if !ok {
					return Problem("INVALID_FEATURE_VALUE", "请检查数字、带时区且不晚于观察时间的日期，或等维非零向量", at)
				}
				item.Features[f.Key] = value
			}
		}
		d.Items[id] = item
	}
	if len(stats) > 0 {
		list := []*tagStats{}
		for _, f := range m.Features {
			if st := stats[f.Key]; st != nil {
				list = append(list, st)
			}
		}
		d.Report["tag_stats"] = list
	}
	if len(review) > 0 && !preview {
		return Problem("TAG_REVIEW_REQUIRED", "请确认标签字典、层级与格式", review...)
	}
	return nil
}

func parseFeature(f Feature, raw string, observed time.Time) (Value, bool) {
	switch f.Kind {
	case "category":
		return Value{Category: strings.TrimSpace(raw)}, true
	case "number":
		n, ok := number(raw)
		return Value{Number: n}, ok
	case "time":
		at, err := time.Parse(time.RFC3339Nano, raw)
		return Value{TimeUS: at.UnixMicro()}, err == nil && (observed.IsZero() || !at.After(observed))
	case "vector":
		var vector []float64
		if strings.Contains(raw, "null") || json.Unmarshal([]byte(raw), &vector) != nil || len(vector) != f.Dimension || f.Dimension < 1 || f.Dimension > 2048 || f.Encoder == "" {
			return Value{}, false
		}
		norm := 0.0
		for _, x := range vector {
			norm = math.Hypot(norm, x)
		}
		if norm == 0 || math.IsInf(norm, 0) {
			return Value{}, false
		}
		for i := range vector {
			vector[i] /= norm
		}
		return Value{Vector: vector}, true
	}
	return Value{}, false
}

func (d *Snapshot) subjects(ctx context.Context, out output, t *Table) error {
	ids, err := t.indexes(out.SubjectID, out.Column)
	if err != nil {
		return err
	}
	rule, err := (Feature{Column: out.Column, Extract: out.Extract}).rule()
	if err != nil {
		return err
	}
	d.Subjects = map[string][]string{}
	stats := tagStats{}
	for _, r := range t.Rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		id, ok := r.id(ids[0])
		at := Issue{Input: out.From, Row: r.Number, Column: out.SubjectID}
		if !ok {
			return Problem("INVALID_ID", "请使用非空文本主体编号", at)
		}
		terms, bad := stats.parse(r.text(ids[1]), rule)
		at.Column = out.Column
		if bad {
			return Problem("TAG_REVIEW_REQUIRED", "请复核兴趣词、层级与格式", at)
		}
		existing := append(d.Subjects[id], terms...)
		slices.Sort(existing)
		unique := slices.Compact(existing)
		stats.duplicates += len(existing) - len(unique)
		if len(unique) > 64 {
			return Problem("BUDGET_EXCEEDED", "每个主体最多保留 64 个不同兴趣词", at)
		}
		if unique == nil {
			unique = []string{}
		}
		d.Subjects[id] = unique
	}
	d.Report["duplicates_removed"] = stats.duplicates
	return nil
}

func (d *Snapshot) events(ctx context.Context, out output, t *Table) error {
	var m struct {
		EventID   string `json:"event_id"`
		SessionID string `json:"session_id"`
		ItemID    string `json:"item_id"`
		EventTime string `json:"event_time"`
	}
	if json.Unmarshal(out.Mapping, &m) != nil {
		return Problem("INVALID_MAPPING", "请确认四列匿名行为映射")
	}
	ids, err := t.indexes(m.EventID, m.SessionID, m.ItemID, m.EventTime)
	if err != nil {
		return err
	}
	d.Events = map[string]Event{}
	type instant struct {
		session string
		us      int64
	}
	order := map[instant]string{}
	for _, r := range t.Rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		at := Issue{Input: out.From, Row: r.Number}
		for _, i := range ids[:3] {
			if _, ok := r.id(i); !ok {
				at.Column = t.Columns[i]
				return Problem("INVALID_ID", "请检查事件、会话与物品编号是否为非空文本", at)
			}
		}
		ts, err := time.Parse(time.RFC3339Nano, r.text(ids[3]))
		if err != nil || (!d.ObservedAt.IsZero() && ts.After(d.ObservedAt)) {
			at.Column = m.EventTime
			return Problem("INVALID_EVENT_TIME", "请提供带时区且不晚于截止的事件时间", at)
		}
		id := r.text(ids[0])
		event := Event{SessionID: r.text(ids[1]), ItemID: r.text(ids[2]), TimeUS: ts.UnixMicro()}
		if old, exists := d.Events[id]; exists && old != event {
			return Problem("DUPLICATE_ID", "同一事件编号内容不一致", at)
		}
		key := instant{event.SessionID, event.TimeUS}
		if target, exists := order[key]; exists && target != event.ItemID {
			return Problem("EVENT_ORDER_CONFLICT", "同一会话同一时刻出现不同物品，请提供可靠时间顺序", at)
		}
		order[key] = event.ItemID
		d.Events[id] = event
	}
	return nil
}

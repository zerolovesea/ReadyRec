package history

import (
	"errors"
	"slices"
	"time"
)

// Counts 在同一决策时点聚合已授权且全局去重后的原始事件。未归并多次学习。
type Counts struct {
	features      []Feature
	subjectColumn string
	allowed       []string
	at            int64
	n             int
	totals        map[[2]string]int64
	distinct      map[[3]string]bool
}

// NewCounts 按给定截止建立窗口。源完整性的证据由调用方先验证。
func NewCounts(p Prepare, at int64) *Counts {
	c := &Counts{subjectColumn: p.Source.Roles["interactions"]["subject"], allowed: p.Samples.History, at: at, totals: map[[2]string]int64{}, distinct: map[[3]string]bool{}}
	for _, f := range p.Features {
		if f.Op == "count" || f.Op == "count_distinct" {
			c.features = append(c.features, f)
		}
	}
	return c
}

// Add 使用左闭右开时间窗和当时已知的事实。按号码统计时已经完成实体归属。
func (c *Counts) Add(e Event) error {
	if e.At >= c.at || e.Known > c.at || e.Replaced != 0 && c.at >= e.Replaced || !slices.Contains(c.allowed, e.Scene) {
		return nil
	}
	for _, f := range c.features {
		if e.Action != f.Action || e.At < c.at-int64(f.Days)*24*time.Hour.Microseconds() {
			continue
		}
		id := e.Subject
		if f.By[0] != c.subjectColumn {
			id = e.Item
		}
		if f.Op == "count_distinct" {
			value := e.Subject
			if f.Column != c.subjectColumn {
				value = e.Item
			}
			key := [3]string{f.Name, id, value}
			if c.distinct[key] {
				continue
			}
			c.distinct[key] = true
		}
		c.n++
		if c.n > 50_000_000 || len(c.distinct) > 2_000_000 || len(c.totals) > 2_000_000 {
			return errors.New("BUDGET_EXCEEDED")
		}
		c.totals[[2]string{f.Name, id}]++
	}
	return nil
}

// Values 仅在源完整时调用。没有命中的实体也输出确切零值。
func (c *Counts) Values(subject bool, key string) []Measure {
	var out []Measure
	for _, f := range c.features {
		if (f.By[0] == c.subjectColumn) != subject {
			continue
		}
		out = append(out, Measure{Subject: subject, Key: key, Feature: f.Name, At: c.at, Count: c.totals[[2]string{f.Name, key}]})
	}
	return out
}

// Measure 表示一键一特征的诊断值。时点为 UTC 微秒，观测缺失独立于数值零。
type Measure struct {
	Key      string `parquet:"entity_key"`
	Subject  bool   `parquet:"is_subject"`
	Feature  string `parquet:"feature_key"`
	At       int64  `parquet:"decision_us"`
	Count    int64  `parquet:"count_value"`
	Value    string `parquet:"observation"`
	Missing  bool   `parquet:"missing"`
	Known    int64  `parquet:"known_us"`
	Observed int64  `parquet:"observed_us"`
}

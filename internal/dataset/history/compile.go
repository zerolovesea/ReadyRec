// Package history 定义课程数据配方和双时点查询，不读取外部数据。
package history

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"maps"
	"slices"
	"time"
)

// Source 是由批次登记确认的投影，表名不能用于构造文件路径。
type Source struct {
	Driver    string                       `json:"driver"`
	Roles     map[string]map[string]string `json:"relations"`
	Days      int                          `json:"window_days"`
	At        time.Time                    `json:"as_of"`
	Until     time.Time                    `json:"valid_until"`
	Batch     string                       `json:"batch_id"`
	Domain    string                       `json:"domain"`
	Entity    string                       `json:"entity"`
	Key       string                       `json:"event_key"`
	Evidence  string                       `json:"evidence"`
	Grant     string                       `json:"grant_ref"`
	Watermark string                       `json:"watermark_ref"`
}

// Feature 描述声明顺序中的一个算子。
type Feature struct {
	Name      string   `json:"name"`
	Op        string   `json:"op"`
	Source    string   `json:"source,omitempty"`
	Column    string   `json:"column,omitempty"`
	Separator string   `json:"separator,omitempty"`
	By        []string `json:"by,omitempty"`
	Action    string   `json:"action,omitempty"`
	Days      int      `json:"days,omitempty"`
	Time      string   `json:"time,omitempty"`
	Inputs    []string `json:"inputs,omitempty"`
	Feature   string   `json:"feature,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	TTL       int64    `json:"ttl_s,omitempty"`
	Missing   string   `json:"missing,omitempty"`
}

// Prepare 在任务登记时冻结原始正动作、历史与排除范围。
type Prepare struct {
	Source   Source    `json:"source"`
	Features []Feature `json:"features"`
	Samples  struct {
		Positive []string `json:"positive"`
		Dedup    []string `json:"dedup"`
		Keep     string   `json:"keep"`
		Anchor   string   `json:"anchor"`
		History  []string `json:"history_scenes"`
		Exclude  []string `json:"exclude_scenes"`
	} `json:"samples"`
	Execution struct {
		Features string `json:"features"`
		Fit      string `json:"fit"`
		Score    string `json:"score"`
		Buckets  int    `json:"buckets"`
		Budget   string `json:"budget_ref"`
	} `json:"execution"`
}

// Bucket 对带四字节长度前缀的 UTF-8 字段做无符号分桶，跨语言使用同一规则。
func (p Prepare) Bucket(key string) int {
	h := sha256.New()
	for _, v := range []string{p.Source.Domain, p.Source.Entity, key} {
		h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(v))))
		h.Write([]byte(v))
	}
	return int(binary.BigEndian.Uint64(h.Sum(nil)) % uint64(p.Execution.Buckets))
}

// Separators 从首个跨实体 Jaccard 查找两侧拆词符。没有匹配时不开放内容路。
func (p Prepare) Separators() map[string]string {
	sets := map[string]Feature{}
	for _, f := range p.Features {
		if f.Op == "split_set" {
			sets[f.Name] = f
		}
		if f.Op == "jaccard" && len(f.Inputs) == 2 {
			a, b := sets[f.Inputs[0]], sets[f.Inputs[1]]
			if a.Source != b.Source {
				return map[string]string{a.Source: a.Separator, b.Source: b.Separator}
			}
		}
	}
	return nil
}

// Validate 拒绝错误粒度、未声明的列和向前引用，避免静默跨期取值。
func (p Prepare) Validate() error {
	s := p.Source
	roles := s.Roles
	e := roles["interactions"]
	if !s.At.Before(s.Until) || s.Days < 1 {
		return errors.New("INVALID_WINDOW")
	}
	if (s.Entity == "number_instance" || s.Key == "number") && (s.Key != "number" || roles["bindings"] == nil) {
		return errors.New("MISSING_BINDING")
	}
	if s.Evidence == "historical" && (e["available_at"] == "" || roles["catalog_history"] == nil || roles["subject_history"] == nil) {
		return errors.New("HISTORY_UNPROVEN")
	}
	session := e["session"]
	if session == "" {
		session = "session_id"
	}
	if !slices.Equal(p.Samples.Dedup, []string{e["subject"], session, e["item"]}) {
		return errors.New("INVALID_GRAIN")
	}
	seen := map[string]string{}
	for _, f := range p.Features {
		if seen[f.Name] != "" {
			return errors.New("DUPLICATE_FEATURE")
		}
		if f.Op == "jaccard" {
			if len(f.Inputs) != 2 || seen[f.Inputs[0]] != "split_set" || seen[f.Inputs[1]] != "split_set" {
				return errors.New("MISSING_FEATURE")
			}
		} else {
			fields := maps.Clone(roles[f.Source])
			if fields == nil {
				return errors.New("MISSING_SOURCE")
			}
			delete(fields, "table")
			delete(fields, "active")
			if f.Op == "sequence" {
				fields["session"] = session
			}
			for _, n := range append([]string{f.Column, f.Time}, f.By...) {
				if n != "" && !slices.Contains(slices.Collect(maps.Values(fields)), n) {
					return errors.New("UNKNOWN_COLUMN")
				}
			}
			if f.Days > s.Days {
				return errors.New("INVALID_WINDOW")
			}
			switch f.Op {
			case "split_set":
				if f.Column != fields["tags"] || f.Separator == "" {
					return errors.New("INVALID_GRAIN")
				}
			case "sequence":
				if !slices.Equal(f.By, []string{e["subject"], session}) || f.Column != e["item"] || f.Time != e["time"] {
					return errors.New("INVALID_GRAIN")
				}
			case "count", "count_distinct":
				if len(f.By) != 1 || (f.By[0] != e["subject"] && f.By[0] != e["item"]) || f.Op == "count_distinct" && f.Column != e["subject"] && f.Column != e["item"] {
					return errors.New("INVALID_GRAIN")
				}
			case "as_of":
				if f.Mode == "state" && fields["stop"] == "" {
					return errors.New("UNKNOWN_COLUMN")
				}
			default:
				return errors.New("UNKNOWN_FEATURE")
			}
		}
		seen[f.Name] = f.Op
	}
	return nil
}

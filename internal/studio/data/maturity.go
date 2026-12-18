package data

import (
	"math"
	"time"
)

// A bound is the first excluded decision time and the latest permitted
// label-ready time. Without explicit windows the legacy input is a complete
// static snapshot; an opted-in maturity policy always requires a fixed bound.
func (r Recipe) watermark() (int64, error) {
	if r.LabelWindowHours < 0 || r.LabelWindowHours > 3650*24 {
		return 0, invalid("标签成熟窗口应为 0–87600 小时")
	}
	if r.LabelReady != "" || r.LabelWindowHours > 0 {
		if r.Label == "" || r.Time == "" || r.AsOf == "" {
			return 0, invalid("成熟规则需要已有标签、事件时间与固定截止水位")
		}
		if r.LabelReady != "" && (r.LabelReady == r.User || r.LabelReady == r.Item || r.LabelReady == r.Group || r.LabelReady == r.Weight) {
			return 0, invalid("标签完整时间不能复用为键、权重或分组")
		}
	}
	if r.AsOf == "" {
		return math.MaxInt64, nil
	}
	bound, ok := timestamp(r.AsOf)
	if !ok || r.Time == "" {
		return 0, invalid("截止水位需要事件时间和带时区时间或 Unix 时间戳")
	}
	return bound, nil
}

// The source supplies a row-aligned target and (optionally) the instant it
// first declared the observation complete. A missing declaration is unknown,
// including when the outcome is already positive.
func (r Recipe) readiness(at func(string) string, event, known int64, line int) (int64, string, error) {
	if r.Label == "" {
		return known, "", nil
	}
	if at(r.Label) == "" {
		return math.MaxInt64, "missing_label", nil
	}
	ready := max(known, event+int64(r.LabelWindowHours)*3600e6)
	if r.LabelReady != "" {
		v := at(r.LabelReady)
		if v == "" {
			return math.MaxInt64, "missing_ready", nil
		}
		declared, ok := timestamp(v)
		if !ok || declared < event {
			return 0, "", invalid("第 %d 行标签完整时间无效或早于事件时间", line)
		}
		ready = max(ready, declared)
	}
	return ready, "", nil
}

// A current-row feature cannot depend on payload arriving after the decision.
// The event may still contribute to another row's history after it arrives.
func (r Recipe) needsPayload() bool {
	if r.Group != "" || r.Weight != "" {
		return true
	}
	direct := func(col string, previous bool) bool {
		return !previous && col != r.Time && col != r.User && col != r.Item
	}
	for _, n := range r.Nodes {
		switch n.Op {
		case "mean", "sum", "count":
			continue
		}
		if direct(n.Column, n.FromFeature) || (n.Op == "cross" || n.Op == "sql" && n.Other != "") && direct(n.Other, n.OtherFeature) {
			return true
		}
	}
	return false
}

func (d *Dataset) cutoff(key string, value int64) {
	if value != math.MaxInt64 {
		d.Cutoffs[key] = time.UnixMicro(value).UTC().Format(time.RFC3339Nano)
	}
}

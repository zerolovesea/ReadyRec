package data

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"slices"
	"sort"
	"strconv"
	"time"

	"readyrec/internal/dataset"
	"readyrec/internal/studio/core"
)

func timestamp(v string) (int64, bool) {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err == nil {
		return t.UnixMicro(), t.Nanosecond()%1000 == 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	switch {
	case n < 1e11:
		return n * 1e6, true
	case n < 1e14:
		return n * 1e3, true
	case n < 1e17:
		return n, true
	default:
		return 0, false
	}
}

type timed struct {
	row      Sample
	values   []string
	known    int64
	excluded string
}
type featureSummary struct {
	Plans          []scalarPlan      `json:"sql_plans,omitempty"`
	Excluded       map[string]int    `json:"excluded"`
	Cutoffs        map[string]string `json:"cutoffs"`
	Stats          []stats           `json:"stats"`
	Counts         map[string]int    `json:"counts"`
	Positive       int               `json:"positive"`
	Columns        []string          `json:"columns"`
	Values         [][]float64       `json:"values"`
	Rows           int               `json:"rows"`
	Recommendation bool              `json:"recommendation"`
}

func summarize(d *Dataset) featureSummary {
	r := featureSummary{Plans: d.plans, Excluded: d.Excluded, Cutoffs: d.Cutoffs, Counts: map[string]int{}, Columns: d.Columns, Rows: len(d.Rows), Recommendation: d.Recommendation}
	for _, sample := range d.Rows {
		r.Counts[sample.Split]++
		if sample.Y == 1 && sample.Split == "train" {
			r.Positive++
		}
		if sample.Split == "train" && len(r.Values) < 20 {
			r.Values = append(r.Values, sample.X)
		}
	}
	for j, c := range d.Columns {
		values := make([]string, 0, r.Counts["train"])
		for _, row := range d.Rows {
			if row.Split == "train" {
				values = append(values, strconv.FormatFloat(row.X[j], 'g', -1, 64))
			}
		}
		r.Stats = append(r.Stats, describe(c, values))
	}
	return r
}

func evaluate(ctx context.Context, s *core.Store, p string, r Recipe) (*Dataset, error) {
	return evaluateWithBudget(ctx, s, p, r, false)
}
func evaluateWithBudget(ctx context.Context, s *core.Store, p string, r Recipe, preview bool) (*Dataset, error) {
	var snap Snapshot
	if err := s.Get(ctx, p, "snapshot", r.SnapshotID, &snap); err != nil {
		return nil, err
	}
	return evaluateSnapshot(ctx, s, p, snap, r, preview)
}

// An exporter must evaluate the exact snapshot it authorized. Fetching it
// again by id could switch the source of the sampled comparison rows.
func evaluateSnapshot(ctx context.Context, s *core.Store, p string, snap Snapshot, r Recipe, preview bool) (*Dataset, error) {
	if snap.ID != r.SnapshotID {
		return nil, invalid("快照身份与特征配置不一致")
	}
	run := func(ctx context.Context) (*Dataset, error) {
		m, checks, err := assemble(ctx, s, p, snap, Flow{snap.ID, snap.Base, snap.Joins})
		if err != nil {
			return nil, err
		}
		// An outcome-keyed lookup can encode the target in any returned
		// dimension value. Even ignoring the returned columns would let an
		// inner join select the cohort by a future outcome.
		for i, check := range checks {
			if check.boundKey == r.Label || check.boundKey == r.LabelReady {
				edge := snap.Joins[i]
				return nil, invalid("第 %d 个关联 %s.%s → %s.%s 使用标签或标签完整时间作为键，请改用决策时可知的字段", i+1, edge.Left, edge.Key, edge.Right, edge.Foreign)
			}
		}
		return transform(ctx, m, snap, r)
	}
	if !r.hasSQL() {
		return run(ctx)
	}
	return r.evaluateSQLBounded(ctx, run, preview)
}

func transform(ctx context.Context, m matrix, snap Snapshot, r Recipe) (*Dataset, error) {
	if len(r.Nodes) < 1 || len(r.Nodes) > 32 || len(r.Nodes)*len(m.Rows) > cellLimit {
		return nil, invalid("请选择 1–32 个特征，最多 180 万个输出值")
	}
	if !slices.Contains([]string{"none", "binary", "regression"}, r.LabelKind) {
		return nil, invalid("请选择标签类型")
	}
	if (r.LabelKind == "none") != (r.Label == "") {
		return nil, invalid("请检查标签列和任务类型")
	}
	watermark, err := r.watermark()
	if err != nil {
		return nil, err
	}
	if r.Available != "" && r.Time == "" {
		return nil, invalid("设置到达时间前请指定事件时间")
	}
	if r.User != "" && r.Item == r.User {
		return nil, invalid("主体和物品不能使用同一列")
	}
	for _, c := range []string{r.User, r.Item, r.Weight, r.Group, r.Time, r.Available, r.LabelReady} {
		if c != "" && c == r.Label {
			return nil, invalid("标签列不能复用作键、时间、权重或分组")
		}
	}
	index := map[string]int{}
	for i, c := range m.Columns {
		index[c] = i
	}
	for _, c := range []string{r.User, r.Item, r.Weight, r.Group, r.Time, r.Available, r.LabelReady, r.Label} {
		if _, ok := index[c]; c != "" && !ok {
			return nil, invalid("未找到列 %s", c)
		}
	}
	train, valid := r.TrainPercent, r.ValidPercent
	if train == 0 && valid == 0 {
		train, valid = 80, 10
	}
	if train <= 0 || train >= 99 || valid <= 0 || valid >= 99 || train+valid >= 100 {
		return nil, invalid("训练、验证和测试分区都应至少保留 1%%")
	}
	excluded := map[string]int{}
	rows, err := readEvents(ctx, m, r, watermark, index, excluded)
	if err != nil {
		return nil, err
	}
	out := &Dataset{Excluded: excluded, Cutoffs: map[string]string{}, Name: r.Name, SnapshotID: snap.ID, LabelKind: r.LabelKind, Recommendation: r.User != "" && r.Item != "" && r.Time != "" && r.LabelKind == "binary"}
	out.Hive = hasHive(snap)
	for i, n := range r.Nodes {
		if !dataset.ValidID(n.Name) || slices.Contains(out.Columns, n.Name) {
			return nil, invalid("第 %d 个特征名称重复或无效", i+1)
		}
		out.Columns = append(out.Columns, n.Name)
		if err := operator(ctx, rows, index, r, n, i, out); err != nil {
			return nil, err
		}
	}
	// Equal event timestamps stay together. Labels arriving after a boundary
	// are absent from that fold, even when their events were known earlier.
	a, b := max(1, len(rows)*train/100), max(2, len(rows)*(train+valid)/100)
	if len(rows) < 10 {
		a = max(1, len(rows)-2)
		b = min(len(rows), a+1)
	}
	for a < len(rows) && a > 0 && rows[a].row.Time == rows[a-1].row.Time {
		a++
	}
	b = max(b, a)
	for b < len(rows) && b > 0 && rows[b].row.Time == rows[b-1].row.Time {
		b++
	}
	trainUntil, validUntil := watermark, watermark
	if a < len(rows) {
		trainUntil = rows[a].row.Time
	}
	if b < len(rows) {
		validUntil = rows[b].row.Time
	}
	if r.Time != "" {
		out.cutoff("train", trainUntil)
		out.cutoff("valid", validUntil)
		out.cutoff("test", watermark)
	}
	for i, v := range rows {
		sample := v.row
		bound := watermark
		switch {
		case i < a:
			sample.Split = "train"
			bound = trainUntil
		case i < b:
			sample.Split = "valid"
			bound = validUntil
		default:
			sample.Split = "test"
		}
		if v.excluded != "" {
			excluded[v.excluded]++
			continue
		}
		if sample.Known > bound {
			excluded["immature_"+sample.Split]++
			continue
		}
		out.Rows = append(out.Rows, sample)
	}
	if len(out.Rows) == 0 || out.Rows[0].Split != "train" {
		return nil, invalid("没有已成熟的训练样本")
	}
	out.TargetSignature = r.TargetSignature()
	out.Signature = featureSignature(snap, r)
	return out, nil
}

func featureSignature(snap Snapshot, r Recipe) string {
	r.Name = ""
	r.SnapshotID = ""
	if r.TrainPercent == 80 && r.ValidPercent == 10 {
		r.TrainPercent = 0
		r.ValidPercent = 0
	}
	schema := "local-v1"
	if r.hasSQL() {
		schema += "+" + scalarDialect
	}
	return dataset.Digest(struct {
		Schema, Base string
		Joins        []Join
		Recipe       Recipe
	}{schema, snap.Base, snap.Joins, r})
}

// A feature port can read only a preceding output. This permits arbitrary
// acyclic compositions while rejecting a self-reference or a forward edge.
type operand func(timed) string

func resolve(index map[string]int, prior []Node, name string, computed bool) (operand, bool) {
	if computed {
		slot := slices.IndexFunc(prior, func(n Node) bool { return n.Name == name })
		if slot < 0 {
			return nil, false
		}
		return func(v timed) string { return strconv.FormatFloat(v.row.X[slot], 'g', -1, 64) }, true
	}
	j, ok := index[name]
	if !ok {
		return nil, false
	}
	return func(v timed) string { return v.values[j] }, true
}

func operator(ctx context.Context, rows []timed, index map[string]int, r Recipe, n Node, out int, d *Dataset) error {
	if n.Op != "sql" && (n.Expression != "" || len(n.Parameters) > 0) {
		return invalid("请移除非 SQL 特征上的表达式和参数")
	}
	usesOther := n.Op == "cross" || n.Op == "sql" && (n.Other != "" || n.OtherFeature)
	left, found := resolve(index, r.Nodes[:out], n.Column, n.FromFeature)
	right, other := resolve(index, r.Nodes[:out], n.Other, n.OtherFeature)
	if n.Op != "count" && !found || usesOther && !other {
		return invalid("特征 %s 缺少输入列，或上游特征不在当前节点之前", n.Name)
	}
	if n.Op == "count" || n.Op == "sum" || n.Op == "mean" {
		if r.User == "" || r.Time == "" || n.Days < 1 || n.Days > 3650 {
			return invalid("窗口特征 %s 需要主体、时间列和 1–3650 天的窗口", n.Name)
		}
		if !n.FromFeature && n.Op != "count" && r.LabelReady != "" && n.Column == r.LabelReady {
			return invalid("标签完整时间不可用作特征")
		}
		return window(ctx, rows, n, left, out, !n.FromFeature && n.Op != "count" && r.Label != "" && n.Column == r.Label)
	}
	if !n.FromFeature && n.Column == r.Label || usesOther && !n.OtherFeature && n.Other == r.Label {
		return invalid("特征 %s 引用了本行标签，请改用历史窗口", n.Name)
	}
	if r.LabelReady != "" && (!n.FromFeature && n.Column == r.LabelReady || usesOther && !n.OtherFeature && n.Other == r.LabelReady) {
		return invalid("标签完整时间不可用作特征")
	}
	if n.Op == "sql" {
		if !n.FromFeature && isID(n.Column) || usesOther && !n.OtherFeature && isID(n.Other) {
			return invalid("编号列应保留文本语义，请先做哈希编码")
		}
		return runScalar(ctx, rows, n, out, d, left, right)
	}
	if n.Op == "bucket" && n.Width <= 0 {
		return invalid("分桶宽度必须大于零")
	}
	for i, row := range rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		raw := left(row)
		value := 0.0
		switch n.Op {
		case "missing":
			if raw == "" {
				value = 1
			}
		case "hash", "cross":
			if n.Op == "cross" {
				raw = raw + "\x00" + right(row)
			}
			hash := sha256.Sum256([]byte(raw))
			value = float64(binary.BigEndian.Uint32(hash[:4])) / (1 << 32)
		case "number", "log", "bucket":
			numberValue, ok := number(raw)
			if !ok {
				return invalid("第 %d 个样本的 %s 非有限数值，请改为哈希编码或修复空值", i+1, n.Column)
			}
			value = numberValue
			if n.Op == "log" {
				value = math.Copysign(math.Log1p(math.Abs(value)), value)
			}
			if n.Op == "bucket" {
				value = math.Floor(value / n.Width)
				if math.IsInf(value, 0) {
					return invalid("分桶后数值溢出")
				}
			}
		default:
			return invalid("未注册的算子 %s", n.Op)
		}
		row.row.X[out] = value
	}
	return nil
}

// Each subject has an event-time prefix tree. Activate only known events;
// querying [t-window,t) excludes every peer at the current timestamp.
func window(ctx context.Context, rows []timed, n Node, read operand, out int, target bool) error {
	known := func(i int) int64 {
		if target {
			return rows[i].row.Known
		}
		return rows[i].known
	}
	users := map[string][]int{}
	for i, s := range rows {
		users[s.row.User] = append(users[s.row.User], i)
	}
	type totals struct {
		count int
		sum   float64
	}
	for _, ids := range users {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		tree := make([]totals, len(ids)+1)
		ordered := make([]int, len(ids))
		for i := range ids {
			ordered[i] = i
		}
		slices.SortStableFunc(ordered, func(a, b int) int { return cmp.Compare(known(ids[a]), known(ids[b])) })
		prefix := func(i int) totals {
			var result totals
			for ; i > 0; i -= i & -i {
				result.count += tree[i].count
				result.sum += tree[i].sum
			}
			return result
		}
		processed := 0
		for _, id := range ids {
			t := rows[id].row.Time
			for processed < len(ids) && known(ids[ordered[processed]]) <= t {
				pos := ordered[processed]
				val := 0.0
				if n.Op != "count" {
					num, ok := number(read(rows[ids[pos]]))
					if !ok {
						return invalid("%s 需要有限的数字输入", n.Name)
					}
					val = num
				}
				for k := pos + 1; k < len(tree); k += k & -k {
					tree[k].count++
					tree[k].sum += val
				}
				processed++
			}
			bound := func(when int64) totals {
				return prefix(sort.Search(len(ids), func(i int) bool { return rows[ids[i]].row.Time >= when }))
			}
			a, b := bound(t-int64(n.Days)*86400e6), bound(t)
			value := b.sum - a.sum
			switch n.Op {
			case "count":
				value = float64(b.count - a.count)
			case "mean":
				if b.count == a.count {
					value = 0
				} else {
					value /= float64(b.count - a.count)
				}
			}
			rows[id].row.X[out] = value
		}
	}
	return nil
}

// readEvents applies the same key parsing, label threshold and maturity rules
// to training inputs and to labels that arrive after a prediction.
func readEvents(ctx context.Context, m matrix, r Recipe, watermark int64, index map[string]int, excluded map[string]int) ([]timed, error) {
	rows := make([]timed, 0, len(m.Rows))
	needsPayload := r.needsPayload()
	for i, values := range m.Rows {
		if i%1024 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		at := func(c string) string {
			if c == "" {
				return ""
			}
			return values[index[c]]
		}
		id := strconv.Itoa(i + 1)
		sample := Sample{ID: id, User: at(r.User), Item: at(r.Item), Group: at(r.Group), X: make([]float64, len(r.Nodes)), Weight: 1, Time: int64(i)}
		if r.User == "" {
			sample.User = id
		}
		var ok bool
		if r.Time != "" {
			sample.Time, ok = timestamp(at(r.Time))
			if !ok {
				return nil, invalid("第 %d 行事件时间应为 Unix 时间戳或带时区时间", i+2)
			}
		}
		if sample.Time >= watermark {
			excluded["outside_cutoff"]++
			continue
		}
		if !dataset.ValidID(sample.User) || r.Item != "" && !dataset.ValidID(sample.Item) {
			return nil, invalid("第 %d 行主体或物品键为空或非法", i+2)
		}
		known := sample.Time
		if r.Available != "" && at(r.Available) == "" {
			known = math.MaxInt64
		} else if r.Available != "" {
			known, ok = timestamp(at(r.Available))
			if !ok || known < sample.Time {
				return nil, invalid("第 %d 行可知时间无效或早于事件时间", i+2)
			}
		}
		if r.Weight != "" {
			sample.Weight, ok = number(at(r.Weight))
			if !ok || sample.Weight < 0 {
				return nil, invalid("第 %d 行样本权重必须是非负有限数值", i+2)
			}
		}
		ready, reason, err := r.readiness(at, sample.Time, known, i+2)
		if err != nil {
			return nil, err
		}
		if r.Label != "" && reason == "" && ready <= watermark {
			value, valid := number(at(r.Label))
			if !valid {
				return nil, invalid("第 %d 行标签必须是已知数值", i+2)
			}
			sample.Y = value
			if r.LabelKind == "binary" {
				sample.Y = 0
				if value >= r.Threshold {
					sample.Y = 1
				}
			}
		}
		sample.Known = ready
		if known == math.MaxInt64 {
			reason = "missing_arrival"
		} else if known > sample.Time && needsPayload {
			reason = "late_payload"
		}
		rows = append(rows, timed{sample, values, known, reason})
	}
	if len(rows) == 0 {
		return nil, invalid("截止水位前没有可用事件")
	}
	slices.SortStableFunc(rows, func(a, b timed) int { return cmp.Compare(a.row.Time, b.row.Time) })
	return rows, nil
}

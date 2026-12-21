package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"

	"readyrec/internal/dataset"
	"readyrec/internal/studio/core"
)

// SparkInput is the local binding. Only the four digest-addressed files are
// intended for the approved external processing domain. User-defined display
// names, project IDs, credentials and SQL source text stay in the workstation.
type SparkInput struct {
	Version FeatureVersion    `json:"version"`
	Files   map[string]string `json:"files"`
	Digest  string            `json:"digest"`
	Rows    int               `json:"rows"`
	Counts  map[string]int    `json:"counts"`
}

type sparkOperator struct {
	Op    string     `json:"op"`
	Left  string     `json:"x"`
	Right string     `json:"y"`
	Days  int        `json:"days,omitempty"`
	Width float64    `json:"width,omitempty"`
	Expr  *sparkExpr `json:"expr,omitempty"`
}
type sparkExpr struct {
	Op    string      `json:"op"`
	Value float64     `json:"value,omitempty"`
	Args  []sparkExpr `json:"args,omitempty"`
}

// No strings from user-entered SQL or identifiers appear in this tree.
func scalarTree(e *sqlExpr) sparkExpr {
	x := sparkExpr{Op: e.op, Value: e.value}
	for _, a := range e.args {
		x.Args = append(x.Args, scalarTree(a))
	}
	return x
}

type sparkManifest struct {
	Format     int               `json:"format"`
	Signature  string            `json:"signature"`
	Sources    map[string]string `json:"sources,omitempty"`
	Joins      []Join            `json:"joins"`
	Nodes      []sparkOperator   `json:"nodes"`
	Group      string            `json:"group"`
	Weight     string            `json:"weight"`
	LabelKind  string            `json:"label_kind"`
	Threshold  float64           `json:"threshold"`
	Window     int               `json:"label_window_hours"`
	AsOf       int64             `json:"as_of_us"`
	Train      int               `json:"train_percent"`
	Valid      int               `json:"valid_percent"`
	Counts     map[string]int    `json:"counts"`
	References []sparkReference  `json:"references"`
}
type sparkReference struct {
	ID     string    `json:"id"`
	User   string    `json:"user"`
	Item   string    `json:"item"`
	Group  string    `json:"group"`
	Split  string    `json:"split"`
	Time   int64     `json:"time"`
	Known  int64     `json:"known"`
	Weight float64   `json:"weight"`
	Label  float64   `json:"label"`
	X      []float64 `json:"x"`
}

func sparkProgram(v FeatureVersion, snap Snapshot) (sparkManifest, error) {
	r := v.Recipe
	m := sparkManifest{Format: 1, Signature: v.Signature, Sources: map[string]string{}, Joins: slices.Clone(snap.Joins), Counts: map[string]int{"train": 0, "valid": 0, "test": 0},
		Group: r.Group, Weight: r.Weight, LabelKind: r.LabelKind, Threshold: r.Threshold, Window: r.LabelWindowHours, Train: r.TrainPercent, Valid: r.ValidPercent}
	if m.Joins == nil {
		m.Joins = []Join{}
	}
	if snap.Base != "ratings" || r.User != "user_id" || r.Item != "movie_id" || r.Time != "timestamp" || (r.Available != "" && r.Available != "timestamp") || (r.LabelReady != "" && r.LabelReady != "timestamp") {
		return m, invalid("公开 Spark 回放需要 ratings 主表、user_id 主体、movie_id 物品和 timestamp 事件时间。可知时间与完整时间仅支持事件时间")
	}
	if !slices.Contains([]string{"", "genre", "tags", "title", "movie_id"}, r.Group) ||
		!slices.Contains([]string{"", "rating", "timestamp"}, r.Weight) ||
		(r.LabelKind == "none" && r.Label != "") || (r.LabelKind != "none" && (r.Label != "rating" || r.Weight == "rating")) {
		return m, invalid("公开 Spark 回放仅支持物品维度分组、评分标签和原始数值权重")
	}
	if !slices.Contains([]string{"binary", "regression", "none"}, r.LabelKind) {
		return m, invalid("不支持此 Spark 标签类型")
	}
	// Keep the compiler's available columns in sync with the selected joins.
	// A verified source table alone does not make its fields bound to a row.
	fields := map[string]bool{"user_id": true, "movie_id": true, "timestamp": true, "rating": true}
	dimensions := map[string]string{"movies": "movie_id", "users": "user_id"}
	for _, j := range snap.Joins {
		key, available := dimensions[j.Right]
		if !available || j.Left != "ratings" || (j.Kind != "left" && j.Kind != "inner") || j.Key != key || j.Foreign != key {
			return m, invalid("Spark 公开回放只允许评分按 movie_id、user_id 连接相应公开维表")
		}
		delete(dimensions, j.Right)
		if j.Right == "movies" {
			fields["title"], fields["tags"], fields["genre"] = true, true, true
		} else {
			fields["interest_a"], fields["interest_b"] = true, true
		}
	}
	if r.Group != "" && !fields[r.Group] {
		return m, invalid("分组列未关联到评分表")
	}
	return compileOperators(r, m, fields)
}

func compileOperators(r Recipe, m sparkManifest, fields map[string]bool) (sparkManifest, error) {
	watermark, err := r.watermark()
	if err != nil {
		return m, err
	}
	m.AsOf = watermark
	if m.Train == 0 && m.Valid == 0 {
		m.Train = 80
		m.Valid = 10
	}
	for i, n := range r.Nodes {
		port := func(name string, computed bool) (string, error) {
			if computed {
				k := slices.IndexFunc(r.Nodes[:i], func(prev Node) bool { return prev.Name == name })
				if k < 0 {
					return "", invalid("集群版本包含无效特征依赖")
				}
				return "@" + strconv.Itoa(k), nil
			}
			if !fields[name] {
				return "", invalid("集群版本只能连接已关联的核准列")
			}
			if name == r.LabelReady || name == r.Label && n.Op != "mean" && n.Op != "sum" {
				return "", invalid("集群版本禁止将本行标签或完整时间用作特征")
			}
			return name, nil
		}
		op := sparkOperator{Op: n.Op}
		switch n.Op {
		case "count", "mean", "sum":
			op.Days = n.Days
		case "bucket":
			op.Width = n.Width
		case "hash", "cross", "log", "number", "missing":
		case "sql":
			tree, e := compileSQL(n)
			if e != nil {
				return m, e
			}
			expr := scalarTree(tree)
			op.Expr = &expr
		default:
			return m, invalid("特征算子未获 Spark 回放支持")
		}
		if n.Op != "count" {
			op.Left, err = port(n.Column, n.FromFeature)
			if err != nil {
				return m, err
			}
		}
		if n.Op == "cross" || n.Op == "sql" && n.Other != "" {
			op.Right, err = port(n.Other, n.OtherFeature)
			if err != nil {
				return m, err
			}
		}
		m.Nodes = append(m.Nodes, op)
	}
	return m, nil
}

// InspectSpark performs the exact export checks without creating any files.
func InspectSpark(ctx context.Context, s *core.Store, project, versionID, movieZip string) (SparkInput, error) {
	return ExportSpark(ctx, s, project, versionID, movieZip, "")
}

// ExportSpark validates a frozen feature version and optionally stages its inputs in dir.
func ExportSpark(ctx context.Context, s *core.Store, project, versionID, movieZip, dir string) (SparkInput, error) {
	var result SparkInput
	var v FeatureVersion
	if err := s.Get(ctx, project, "feature_version", versionID, &v); err != nil {
		return result, err
	}
	var snap Snapshot
	if err := s.Get(ctx, project, "snapshot", v.SnapshotID, &snap); err != nil {
		return result, err
	}
	if v.Hive || v.ID != versionID || v.Recipe.SnapshotID != snap.ID || v.SnapshotID != snap.ID || len(snap.Tables) != 3 {
		return result, invalid("仅可导出已核验的 MovieLens 100K 原始三表")
	}
	for _, t := range snap.Tables {
		if t.Source != "movielens" || t.Hive != nil || t.Grant != nil || t.Sheet != "" {
			return result, invalid("该版本包含普通文件或数据库投影，不允许导出至集群")
		}
	}
	m, err := sparkProgram(v, snap)
	if err != nil {
		return result, err
	}
	approved, err := movieTables(ctx, movieZip)
	if err != nil {
		return result, err
	}
	for name, relation := range approved {
		i := snap.find(name)
		if i < 0 {
			return result, invalid("缺少公开原始表")
		}
		t := snap.Tables[i]
		// Recompute the contents from the SHA-pinned archive independently of
		// local metadata. A name or provenance flag alone never permits export.
		if t.Rows != len(relation.Rows) || !slices.Equal(t.Columns, relation.Columns) || !slices.Equal(t.Kinds, relation.kinds()) || t.Digest != dataset.Digest(relation) {
			return result, invalid("公开数据摘要不一致，拒绝向集群导出")
		}
		// Spark reads all three files, including an unused dimension. The
		// regular assembly below only checks the tables actually joined.
		if name != snap.Base && !slices.ContainsFunc(snap.Joins, func(j Join) bool { return j.Right == name }) {
			if _, err := readTable(ctx, s, project, t); err != nil {
				return result, err
			}
		}
	}
	d, err := loadVersion(ctx, s, project, versionID, v, snap)
	if err != nil {
		return result, err
	}
	folds := map[string][]int{}
	for i, row := range d.Rows {
		folds[row.Split] = append(folds[row.Split], i)
		m.Counts[row.Split]++
	}
	for _, split := range []string{"train", "valid", "test"} {
		indexes := folds[split]
		if len(indexes) == 0 {
			return result, invalid("Spark 训练、验证与测试折均需包含成熟样本")
		}
		for k := 0; k < min(5, len(indexes)); k++ {
			pos := k * (len(indexes) - 1) / max(1, min(5, len(indexes))-1)
			row := d.Rows[indexes[pos]]
			m.References = append(m.References, sparkReference{row.ID, row.User, row.Item, row.Group, row.Split, row.Time, row.Known, row.Weight, row.Y, row.X})
		}
	}
	files := map[string][]byte{}
	for name, relation := range approved {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		record := map[string]any{}
		for i, row := range relation.Rows {
			if i%1024 == 0 && ctx.Err() != nil {
				return result, ctx.Err()
			}
			if name == "ratings" {
				record["rid"] = i + 1
			}
			for k, col := range relation.Columns {
				record[col] = row[k]
			}
			if err := enc.Encode(record); err != nil {
				return result, err
			}
		}
		filename := name + ".jsonl"
		files[filename] = buf.Bytes()
		m.Sources[filename] = digest(files[filename])
	}
	files["feature.json"], err = json.Marshal(m)
	if err != nil {
		return result, err
	}
	if dir != "" {
		if err := writeSparkInput(ctx, dir, files); err != nil {
			return result, err
		}
	}
	result = SparkInput{Version: v, Files: map[string]string{}, Rows: len(d.Rows), Counts: m.Counts, Digest: digest(files["feature.json"])}
	for name, b := range files {
		result.Files[name] = digest(b)
	}
	return result, nil
}

func writeSparkInput(ctx context.Context, dir string, files map[string][]byte) error {
	return writeInputFiles(ctx, dir, files, []string{"ratings.jsonl", "movies.jsonl", "users.jsonl", "feature.json"})
}
func writeInputFiles(ctx context.Context, dir string, files map[string][]byte, names []string) (err error) {
	if e := os.Mkdir(dir, 0700); e != nil && !errors.Is(e, os.ErrExist) {
		return e
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return invalid("Spark 输入需要权限为 0700 的独占目录")
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	defer root.Close()
	var created []string
	defer func() {
		if err != nil {
			for _, name := range created {
				_ = root.Remove(name)
			}
		}
	}()
	for _, name := range names {
		if err = ctx.Err(); err != nil {
			return err
		}
		f, e := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		created = append(created, name)
		_, err = f.Write(files[name])
		if err == nil {
			err = f.Sync()
		}
		if e = f.Close(); err == nil {
			err = e
		}
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

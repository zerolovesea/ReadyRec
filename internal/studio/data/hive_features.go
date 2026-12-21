package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"

	"readyrec/internal/studio/core"
)

type hiveBinding struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Kinds   []string `json:"kinds"`
	Rows    int      `json:"rows"`
	Digest  string   `json:"digest"`
	Path    string   `json:"path"`
}

type hiveReference struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
}

type hiveManifest struct {
	sparkManifest
	Base       string          `json:"base"`
	Tables     []hiveBinding   `json:"tables"`
	User       string          `json:"user"`
	Item       string          `json:"item"`
	Time       string          `json:"time"`
	Label      string          `json:"label"`
	Available  string          `json:"available"`
	LabelReady string          `json:"label_ready"`
	References []hiveReference `json:"references"`
}

func referenceDigest(row Sample) string {
	h := sha256.New()
	for _, text := range []string{row.ID, row.User, row.Item, row.Group, row.Split, strconv.FormatInt(row.Time, 10), strconv.FormatInt(row.Known, 10)} {
		hashField(h, text)
	}
	// The comparison tolerates low-order math-library differences without
	// transmitting the local sample, label, weight or feature values.
	number := func(v float64) {
		bits := math.Float64bits(v) &^ uint64(0xfffff)
		if v == 0 {
			bits = 0
		}
		hashField(h, fmt.Sprintf("%016x", bits))
	}
	number(row.Weight)
	number(row.Y)
	for _, v := range row.X {
		number(v)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// InspectHive validates the frozen Hive projection without writing export files.
func InspectHive(ctx context.Context, st *core.Store, project, versionID string) (SparkInput, error) {
	return ExportHive(ctx, st, project, versionID, "")
}

// ExportHive only emits the compiled program and comparison digests. The
// cluster already holds the original, ordered Parquet projections.
func ExportHive(ctx context.Context, st *core.Store, project, versionID, dir string) (SparkInput, error) {
	var empty SparkInput
	var v FeatureVersion
	if err := st.Get(ctx, project, "feature_version", versionID, &v); err != nil {
		return empty, err
	}
	if !v.Hive || v.ID != versionID || v.SnapshotID != v.Recipe.SnapshotID {
		return empty, invalid("请选择当前项目已封存的 Hive 特征版本")
	}
	var snap Snapshot
	if err := st.Get(ctx, project, "snapshot", v.SnapshotID, &snap); err != nil {
		return empty, err
	}
	if snap.ID != v.SnapshotID {
		return empty, invalid("Hive 版本与输入快照不一致")
	}
	if err := validateHiveSet(snap); err != nil {
		return empty, err
	}
	r := v.Recipe
	m := hiveManifest{Base: snap.Base, User: r.User, Item: r.Item, Time: r.Time, Label: r.Label, Available: r.Available, LabelReady: r.LabelReady}
	fields := map[string]bool{}
	for _, t := range snap.Tables {
		if t.Name != snap.Base && !slices.ContainsFunc(snap.Joins, func(j Join) bool { return j.Right == t.Name }) {
			if _, err := readTable(ctx, st, project, t); err != nil {
				return empty, err
			}
		}
		for _, c := range t.Columns {
			fields[c] = true
			fields[t.Name+"."+c] = true
		}
		m.Tables = append(m.Tables, hiveBinding{t.Name, t.Columns, t.Kinds, t.Rows, t.Hive.Digest, t.Hive.Path})
	}
	// The sealed local execution also checks every bound input name after
	// joining, duplicate keys, label leakage and expression parameters.
	d, err := loadVersion(ctx, st, project, versionID, v, snap)
	if err != nil {
		return empty, err
	}
	m.sparkManifest, err = compileOperators(r, sparkManifest{Format: 2, Signature: v.Signature, Joins: append([]Join{}, snap.Joins...), Counts: map[string]int{},
		Group: r.Group, Weight: r.Weight, LabelKind: r.LabelKind, Threshold: r.Threshold, Window: r.LabelWindowHours, Train: r.TrainPercent, Valid: r.ValidPercent}, fields)
	if err != nil {
		return empty, err
	}
	folds := map[string][]int{}
	for i, row := range d.Rows {
		m.Counts[row.Split]++
		folds[row.Split] = append(folds[row.Split], i)
	}
	for _, split := range []string{"train", "valid", "test"} {
		ids := folds[split]
		n := min(5, len(ids))
		if n == 0 {
			return empty, invalid("Spark 训练、验证与测试折均需包含成熟样本")
		}
		for i := 0; i < n; i++ {
			row := d.Rows[ids[i*(len(ids)-1)/max(1, n-1)]]
			m.References = append(m.References, hiveReference{row.ID, referenceDigest(row)})
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return empty, err
	}
	if len(b) > 1<<20 {
		return empty, invalid("Hive 特征计划过大")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if dir != "" {
		if err := writeInputFiles(ctx, dir, map[string][]byte{"feature.json": b}, []string{"feature.json"}); err != nil {
			return empty, err
		}
	}
	sum := digest(b)
	return SparkInput{Version: v, Digest: sum, Rows: len(d.Rows), Counts: m.Counts, Files: map[string]string{"feature.json": sum}}, nil
}

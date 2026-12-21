package data

import (
	"context"
	"errors"
	"slices"
	"time"

	"readyrec/internal/studio/core"
)

// 预测只去掉拟合、切分和评估所需的字段。事件时间、到达时间和所有算子保持原义。
// 历史标签聚合必须知道以往结果何时成熟，不能将空标签伪装成已经观测的历史。
func scoringRecipe(r Recipe) (Recipe, error) {
	for _, n := range r.Nodes {
		if (n.Op == "sum" || n.Op == "mean") && !n.FromFeature && r.Label != "" && n.Column == r.Label {
			return Recipe{}, invalid("特征 %s 依赖历史标签，请使用包含标签及成熟时间的同签名特征版本", n.Name)
		}
	}
	r.LabelKind, r.Label, r.LabelReady, r.Weight = "none", "", "", ""
	r.LabelWindowHours, r.Threshold, r.TrainPercent, r.ValidPercent = 0, 0, 0, 0
	r.AsOf = ""
	return r, nil
}

// 单个本机文件可以改名。多表关联保留原表、同名列的来源和关联方向，
// 避免新加入的同名字段改变未限定列的绑定。
func checkProjection(training, next Snapshot, r Recipe) error {
	if !slices.Equal(training.Joins, next.Joins) || hasHive(training) != hasHive(next) {
		return invalid("预测快照的关联或数据域与训练不同，请先恢复相同的表关联")
	}
	type binding struct{ table, column, kind string }
	// 与 assemble 保持相同的消歧规则。目标列可以缺失，但不能让同名维表列
	// 改绑到其他来源。链式关联使用的右键也保留在投影中。
	bind := func(s Snapshot) (map[string]binding, error) {
		out := map[string]binding{}
		for pos := 0; pos <= len(s.Joins); pos++ {
			name, omit := s.Base, ""
			if pos > 0 {
				j := s.Joins[pos-1]
				name = j.Right
				if !slices.ContainsFunc(s.Joins[pos:], func(next Join) bool {
					return next.Left == name && next.Key == j.Foreign
				}) {
					omit = j.Foreign
				}
			}
			index := s.find(name)
			if index < 0 || len(s.Tables[index].Columns) != len(s.Tables[index].Kinds) {
				return nil, invalid("无法核验表 %s 的字段与类型", name)
			}
			table := s.Tables[index]
			if pos == 0 && s.Base != training.Base {
				old := training.find(training.Base)
				if len(s.Joins) > 0 || old < 0 || training.Tables[old].Source != "file" || table.Source != "file" {
					return nil, invalid("请使用与训练相同的主表 %s", training.Base)
				}
				name = training.Base
			}
			for i, c := range table.Columns {
				if c == omit {
					continue
				}
				col := c
				if _, exists := out[col]; exists {
					col = name + "." + c
					if _, duplicate := out[col]; duplicate {
						return nil, invalid("无法核验重名列 %s", col)
					}
				}
				out[col] = binding{name, c, table.Kinds[i]}
			}
		}
		return out, nil
	}
	old, err := bind(training)
	if err != nil {
		return err
	}
	current, err := bind(next)
	if err != nil {
		return err
	}
	// 两端关联键即使同时改变类型，也会影响匹配语义。
	for _, j := range training.Joins {
		for _, key := range [][2]string{{j.Left, j.Key}, {j.Right, j.Foreign}} {
			name, col := key[0], key[1]
			i, k := training.find(name), next.find(name)
			if i < 0 || k < 0 {
				return invalid("无法核验关联表 %s", name)
			}
			t, u := training.Tables[i], next.Tables[k]
			a, b := slices.Index(t.Columns, col), slices.Index(u.Columns, col)
			if a < 0 || b < 0 || a >= len(t.Kinds) || b >= len(u.Kinds) || t.Kinds[a] != u.Kinds[b] {
				return invalid("关联键 %s.%s 缺失或类型发生变化", name, col)
			}
		}
	}
	required := []string{r.User, r.Item, r.Group, r.Time, r.Available}
	for _, n := range r.Nodes {
		if !n.FromFeature && n.Op != "count" {
			required = append(required, n.Column)
		}
		if !n.OtherFeature && (n.Op == "cross" || n.Op == "sql") {
			required = append(required, n.Other)
		}
	}
	for _, col := range required {
		if col != "" && (old[col].table == "" || old[col] != current[col]) {
			return invalid("预测列 %s 缺失或来源、类型与训练时不同", col)
		}
	}
	return nil
}

// LoadPrediction 在新快照上应用已封存的输入定义，不生成训练标签或拟合参数。
// supplied 非空时还须逐项核对已保存的无标签版本，禁止将不同特征配方交给旧模型。
func LoadPrediction(ctx context.Context, s *core.Store, p string, trained FeatureVersion, snapshotID string, supplied *FeatureVersion) (*Dataset, error) {
	var source, next Snapshot
	if s.Get(ctx, p, "snapshot", trained.SnapshotID, &source) != nil || source.ID != trained.SnapshotID ||
		trained.Recipe.SnapshotID != source.ID || featureSignature(source, trained.Recipe) != trained.Signature {
		return nil, invalid("无法核验训练配方和快照")
	}
	if s.Get(ctx, p, "snapshot", snapshotID, &next) != nil || next.ID != snapshotID {
		return nil, invalid("预测快照不属于当前项目或已不可用")
	}
	for _, t := range source.Tables {
		if t.Grant != nil || t.Hive != nil || t.Source == "projection" || t.Source == "hive" {
			if _, err := readTable(ctx, s, p, t); err != nil {
				return nil, invalid("训练来源已无法核验，请检查授权")
			}
		}
	}
	if err := checkProjection(source, next, trained.Recipe); err != nil {
		return nil, err
	}
	recipe, err := scoringRecipe(trained.Recipe)
	if err != nil {
		return nil, err
	}
	recipe.SnapshotID = next.ID
	var d *Dataset
	if supplied != nil {
		alternative, e := scoringRecipe(supplied.Recipe)
		if e != nil || supplied.LabelKind != "none" || supplied.Recipe.LabelKind != "none" || supplied.SnapshotID != next.ID ||
			featureSignature(next, alternative) != featureSignature(next, recipe) {
			return nil, invalid("无标签版本的主体键、时间、字段顺序或变换定义不同，请选择原始快照以沿用训练配方")
		}
		d, err = loadVersion(ctx, s, p, supplied.ID, *supplied, next)
	} else {
		d, err = evaluateSnapshot(ctx, s, p, next, recipe, false)
	}
	if err != nil {
		var issue problem
		if errors.As(err, &issue) {
			return nil, issue
		}
		return nil, invalid("无法读取预测快照，请检查授权或输入文件")
	}
	if !slices.Equal(trained.Columns, d.Columns) {
		return nil, invalid("预测字段与训练时的顺序不同")
	}
	return d, nil
}

// LoadOutcomes reads only the declared business keys, weights and mature labels.
// Partition boundaries from the original training run do not apply here.
func LoadOutcomes(ctx context.Context, s *core.Store, project, snapshot string, recipe Recipe, asOf time.Time) ([]Sample, error) {
	if recipe.User == "" || recipe.Label == "" {
		return nil, invalid("补评估需要训练时指定主体键和标签列")
	}
	var snap Snapshot
	if snapshot == "" || s.Get(ctx, project, "snapshot", snapshot, &snap) != nil || snap.ID != snapshot || hasHive(snap) {
		return nil, invalid("请选择当前项目的本机结果快照")
	}
	m, checks, err := assemble(ctx, s, project, snap, Flow{snap.ID, snap.Base, snap.Joins})
	if err != nil {
		return nil, invalid("结果快照不可用，请核对来源授权与关联")
	}
	for _, check := range checks {
		if check.boundKey == recipe.Label || recipe.LabelReady != "" && check.boundKey == recipe.LabelReady {
			return nil, invalid("不能使用标签或成熟时间作为关联键")
		}
	}
	recipe.Nodes, recipe.Group, recipe.Available = nil, "", ""
	if recipe.Time != "" {
		// The event clock uses microseconds. Never round a cutoff up to a future label.
		recipe.AsOf = asOf.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	}
	watermark, err := recipe.watermark()
	if err != nil {
		return nil, err
	}
	index := map[string]int{}
	for i, col := range m.Columns {
		index[col] = i
	}
	for _, col := range []string{recipe.User, recipe.Item, recipe.Time, recipe.Label, recipe.LabelReady, recipe.Weight} {
		if _, ok := index[col]; col != "" && !ok {
			return nil, invalid("结果快照缺少训练配方指定的列 %s", col)
		}
	}
	events, err := readEvents(ctx, m, recipe, watermark, index, map[string]int{})
	if err != nil {
		return nil, err
	}
	var rows []Sample
	for _, event := range events {
		if event.excluded == "" && event.row.Known <= watermark && event.row.Weight > 0 {
			rows = append(rows, event.row)
		}
	}
	return rows, nil
}

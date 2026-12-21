// Package data materializes project-private input snapshots and deterministic
// feature versions for the local CPU executor.
package data

import (
	"context"
	"errors"
	"slices"

	"readyrec/internal/dataset"
	"readyrec/internal/studio/core"
)

// Table 描述项目内封存的单表投影。列名与类型按同一顺序保存，行数据由摘要引用。
type Table struct {
	Origin  string      `json:"origin,omitempty"`
	Hive    *HiveTable  `json:"hive,omitempty"`
	Sheet   string      `json:"sheet,omitempty"`
	Grant   *projection `json:"grant,omitempty"`
	Name    string      `json:"name"`
	Columns []string    `json:"columns"`
	Kinds   []string    `json:"kinds"`
	Rows    int         `json:"rows"`
	Digest  string      `json:"digest"`
	Source  string      `json:"source"`
}

// Join 将已绑定的左表字段与右表唯一键关联，允许左连接或内连接。
type Join struct {
	Left    string `json:"left"`
	Right   string `json:"right"`
	Key     string `json:"key"`
	Foreign string `json:"foreign"`
	Kind    string `json:"kind"`
}

// Snapshot 固定一次读取的表、主表和有序关联，父快照只表示版本来源。
type Snapshot struct {
	ID       string  `json:"id"`
	ParentID string  `json:"parent_id"`
	Name     string  `json:"name"`
	Tables   []Table `json:"tables"`
	Base     string  `json:"base"`
	Joins    []Join  `json:"joins"`
}

// Flow 在指定快照上声明主表和关联顺序，不含画布坐标。
type Flow struct {
	SnapshotID string `json:"snapshot_id"`
	Base       string `json:"base"`
	Joins      []Join `json:"joins"`
}

// Node 声明一个特征算子。引用已计算列时只允许连接前序节点。
type Node struct {
	Name         string              `json:"name"`
	Op           string              `json:"op"`
	Column       string              `json:"column"`
	Other        string              `json:"other"`
	Days         int                 `json:"days"`
	Width        float64             `json:"width"`
	FromFeature  bool                `json:"from_feature,omitempty"`
	OtherFeature bool                `json:"other_feature,omitempty"`
	Expression   string              `json:"expression,omitempty"`
	Parameters   map[string]*float64 `json:"parameters,omitempty"`
}

// Recipe 绑定样本键、标签成熟规则、时序切分和有序特征，训练时不会修改原定义。
type Recipe struct {
	Name             string  `json:"name"`
	SnapshotID       string  `json:"snapshot_id"`
	LabelKind        string  `json:"label_kind"`
	Label            string  `json:"label"`
	Threshold        float64 `json:"threshold"`
	User             string  `json:"user"`
	Item             string  `json:"item"`
	Group            string  `json:"group"`
	Weight           string  `json:"weight"`
	Time             string  `json:"time"`
	Available        string  `json:"available"`
	Nodes            []Node  `json:"nodes"`
	TrainPercent     int     `json:"train_percent,omitempty"`
	ValidPercent     int     `json:"valid_percent,omitempty"`
	LabelReady       string  `json:"label_ready,omitempty"`
	LabelWindowHours int     `json:"label_window_hours,omitempty"`
	AsOf             string  `json:"as_of,omitempty"`
}

// TargetSignature 忽略特征和展示名，统一图表分组与配对比较的目标、样本来源和时序规则。
func (r Recipe) TargetSignature() string {
	r.Name, r.Nodes = "", nil
	if r.TrainPercent == 0 && r.ValidPercent == 0 {
		r.TrainPercent, r.ValidPercent = 80, 10
	}
	return dataset.Digest(r)
}

// FeatureVersion retains all immutable transform parameters and the separate input identity.
type FeatureVersion struct {
	Hive           bool     `json:"hive,omitempty"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Signature      string   `json:"signature"`
	SnapshotID     string   `json:"snapshot_id"`
	LabelKind      string   `json:"label_kind"`
	Columns        []string `json:"columns"`
	Recommendation bool     `json:"recommendation"`
	Rows           int      `json:"rows"`
	Recipe         Recipe   `json:"recipe"`
}

// Dataset is the numeric input of the local trainer. Fitted statistics belong
// to the trained model; only stateless operators are evaluated here.
type Dataset struct {
	Hive                                              bool
	plans                                             []scalarPlan
	VersionID, Name, Signature, SnapshotID, LabelKind string
	TargetSignature                                   string
	Recommendation                                    bool
	Columns                                           []string
	Rows                                              []Sample
	Excluded                                          map[string]int
	Cutoffs                                           map[string]string
}

// Sample.Time is UTC microseconds. Histories must end strictly before that point.
type Sample struct {
	ID, User, Item, Group string
	X                     []float64
	Y, Weight             float64
	Time, Known           int64
	Split                 string
}

// Load revalidates the sealed input and its semantic signature before use.
func Load(ctx context.Context, s *core.Store, project, versionID string) (*Dataset, error) {
	var v FeatureVersion
	if err := s.Get(ctx, project, "feature_version", versionID, &v); err != nil {
		return nil, err
	}
	var snap Snapshot
	if err := s.Get(ctx, project, "snapshot", v.Recipe.SnapshotID, &snap); err != nil {
		return nil, err
	}
	return loadVersion(ctx, s, project, versionID, v, snap)
}

func loadVersion(ctx context.Context, s *core.Store, project, versionID string, v FeatureVersion, snap Snapshot) (*Dataset, error) {
	if v.ID != versionID {
		return nil, invalid("特征版本身份不一致")
	}
	d, err := evaluateSnapshot(ctx, s, project, snap, v.Recipe, false)
	if err != nil {
		return nil, err
	}
	// The semantic signature intentionally excludes the snapshot and display
	// name. Verify those separately, as well as the advertised output schema.
	if d.Signature == "" || d.Signature != v.Signature || len(d.Rows) != v.Rows ||
		d.Name != v.Name || d.SnapshotID != v.SnapshotID || !slices.Equal(d.Columns, v.Columns) ||
		d.LabelKind != v.LabelKind || d.Recommendation != v.Recommendation || d.Hive != v.Hive {
		return nil, errors.New("特征版本与输入清单不一致")
	}
	d.VersionID = v.ID
	return d, nil
}

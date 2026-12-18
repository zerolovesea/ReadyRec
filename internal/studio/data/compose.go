package data

import (
	"net/http"
	"slices"
	"strings"

	"readyrec/internal/dataset"
	"readyrec/internal/studio/core"
)

const snapshotTableLimit = 12

type tableRef struct {
	SnapshotID string `json:"snapshot_id"`
	Name       string `json:"name"`
}

type composeRequest struct {
	Parent string     `json:"parent_id"`
	Tables []tableRef `json:"tables"`
}

// Only references cross the API boundary. The selected tables keep their
// sealed metadata, including the original grants, in the new snapshot.
func (a *service) compose(w http.ResponseWriter, r *http.Request) {
	var req composeRequest
	if !core.Read(w, r, &req) {
		return
	}
	if !dataset.ValidID(req.Parent) || len(req.Tables) == 0 || len(req.Tables) > snapshotTableLimit {
		fail(w, invalid("请指定当前快照，并选择 1 至 %d 张表", snapshotTableLimit))
		return
	}
	ctx, p := r.Context(), r.PathValue("project_id")
	snap := Snapshot{ID: core.ID("snap"), ParentID: req.Parent, Name: "项目数据", Base: req.Tables[0].Name, Joins: []Join{}}
	sources := make(map[string]Snapshot)
	names := make(map[string]bool)
	cells := 0
	for _, ref := range req.Tables {
		if !dataset.ValidID(ref.SnapshotID) || checkLocalTable(ref.Name) != nil {
			fail(w, invalid("请从本项目中选择已有快照和表"))
			return
		}
		key := strings.ToLower(ref.Name)
		if names[key] {
			fail(w, invalid("所选表名重复，请为 %s 选择一个版本", ref.Name))
			return
		}
		names[key] = true
		src, ok := sources[ref.SnapshotID]
		if !ok {
			if err := a.store.Get(ctx, p, "snapshot", ref.SnapshotID, &src); err != nil {
				fail(w, err)
				return
			}
			if src.ID != ref.SnapshotID {
				fail(w, invalid("来源快照标识不一致，请重新选择"))
				return
			}
			sources[ref.SnapshotID] = src
		}
		if hasHive(src) {
			// validateHiveSet checks the order and batch paths but a prefix
			// alone could pass it. Require the entire original selection.
			if !slices.EqualFunc(req.Tables, src.Tables, func(r tableRef, t Table) bool {
				return r.SnapshotID == src.ID && r.Name == t.Name
			}) {
				fail(w, invalid("Hive 仅支持按原顺序选择同一批次的全部表"))
				return
			}
			snap.Name, snap.Tables = "Hive", src.Tables
			break
		}
		idx := src.find(ref.Name)
		if idx < 0 {
			fail(w, invalid("来源快照中没有表 %s", ref.Name))
			return
		}
		t := src.Tables[idx]
		if t.Rows < 1 || t.Rows > rowLimit || len(t.Columns) < 1 || len(t.Columns) > 64 || len(t.Kinds) != len(t.Columns) {
			fail(w, invalid("表 %s 的行列信息无效或超过本机预算", t.Name))
			return
		}
		cells += t.Rows * len(t.Columns)
		if cells > cellLimit {
			fail(w, invalid("所选表合计超过 180 万个单元格，请减少表或字段"))
			return
		}
		snap.Tables = append(snap.Tables, t)
	}
	// Reauthorize and verify every table, then compare the parent and
	// publish in one transaction using the normal snapshot commit path.
	a.publish(ctx, w, p, snap)
}

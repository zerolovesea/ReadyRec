package data

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"

	"readyrec/internal/studio/core"
)

type draft struct {
	Revision int     `json:"base_revision"`
	Flow     *Flow   `json:"flow,omitempty"`
	Recipe   *Recipe `json:"recipe,omitempty"`
}

// Drafts are deliberately separate from sealed versions. A partial feature
// graph may lack parameters but can only refer to this project's snapshot.
func (a *service) draft(w http.ResponseWriter, r *http.Request) {
	ctx, p, id := r.Context(), r.PathValue("project_id"), r.PathValue("flow_id")
	kind, sid, ok := strings.Cut(id, "-")
	if !ok || kind != "features" && kind != "data" {
		fail(w, invalid("未知草稿类型"))
		return
	}
	var snap Snapshot
	if err := a.store.Get(ctx, p, "snapshot", sid, &snap); err != nil {
		fail(w, err)
		return
	}
	var v draft
	if r.Method == http.MethodPatch {
		if !core.Read(w, r, &v) {
			return
		}
		if kind == "data" {
			if v.Flow == nil || v.Recipe != nil || v.Flow.SnapshotID != sid || snap.find(v.Flow.Base) < 0 || len(v.Flow.Joins) > 12 {
				fail(w, invalid("关联草稿引用无效"))
				return
			}
			if v.Flow.Joins == nil {
				v.Flow.Joins = []Join{}
			}
			for _, j := range v.Flow.Joins {
				l, r := snap.find(j.Left), snap.find(j.Right)
				if l < 0 || r < 0 || !slices.Contains(snap.Tables[l].Columns, j.Key) || !slices.Contains(snap.Tables[r].Columns, j.Foreign) {
					fail(w, invalid("请检查关联字段"))
					return
				}
			}
		} else {
			if v.Recipe == nil || v.Flow != nil || v.Recipe.SnapshotID != sid || len(v.Recipe.Nodes) > 32 {
				fail(w, invalid("特征草稿引用无效"))
				return
			}
			if v.Recipe.Nodes == nil {
				v.Recipe.Nodes = []Node{}
			}
			for _, n := range v.Recipe.Nodes {
				if len(n.Expression) > maxSQLBytes || len(n.Parameters) > maxSQLParameters || n.Op != "sql" && (n.Expression != "" || len(n.Parameters) > 0) {
					fail(w, invalid("请检查 SQL 节点的表达式长度和参数数量"))
					return
				}
				if !slices.Contains([]string{"number", "hash", "log", "bucket", "mean", "count", "sum", "cross", "missing", "sql"}, n.Op) {
					fail(w, invalid("请检查特征算子"))
					return
				}
			}
		}
	}
	a.commit.Lock()
	defer a.commit.Unlock()
	var old draft
	if err := a.store.Get(ctx, p, "flow_draft", id, &old); err != nil && !errors.Is(err, sql.ErrNoRows) {
		fail(w, err)
		return
	}
	if r.Method != http.MethodPatch {
		core.JSON(w, 200, old)
		return
	}
	if v.Revision != old.Revision {
		core.Error(w, 409, "DRAFT_CONFLICT", "草稿已在其他窗口更改。请另存为版本或刷新后比较。")
		return
	}
	v.Revision++
	if e := a.store.SaveResult(ctx, p, "flow_draft", id, v, 200); e != nil {
		fail(w, e)
		return
	}
	core.JSON(w, 200, v)
}

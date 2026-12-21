package control

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/delivery"
)

const (
	deleteProject  = "DELETE /v3/projects/{project_id}"
	restoreProject = "POST /v3/projects/{project_id}/restore"
	deletedProject = "deleted_project"
)

// The launcher holds an exclusive workspace lock. Within this process,
// reserve the project before checking access, so a concurrent submission
// cannot pass its scope check and create work after a deletion. Normal
// requests can run together, and unrelated projects remain independent.
func (s *Server) reserveProject(id string, moving bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.projectOps[id]
	if n < 0 || moving && n > 0 {
		return false
	}
	if moving {
		s.projectOps[id] = -1
	} else {
		s.projectOps[id] = n + 1
	}
	return true
}

func (s *Server) releaseProject(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.projectOps[id] <= 1 {
		delete(s.projectOps, id)
	} else {
		s.projectOps[id]--
	}
}

// A schedule stays armed until its new run is recorded. Check the two in
// one SQLite snapshot so a scheduler tick cannot slip through the gap.
func (s *Server) projectConflict(ctx context.Context, id string) (string, error) {
	const query = `SELECT kind FROM resources WHERE project=? AND (
		((kind IN ('run','spark_graph') OR kind GLOB '*_run')
		 AND json_extract(CAST(body AS TEXT),'$.state') IN
		 ('queued','preparing','running','validating','cancelling','training','predicting','writing','checking','benchmarking','unknown'))
		OR (kind='schedule' AND json_extract(CAST(body AS TEXT),'$.state')='armed')
		OR (kind='alert_rule' AND json_extract(CAST(body AS TEXT),'$.enabled')=1)
		OR (kind='event_consumer' AND json_extract(CAST(body AS TEXT),'$.paused')=0
		    AND json_extract(CAST(body AS TEXT),'$.last_seq')>json_extract(CAST(body AS TEXT),'$.committed_seq'))
	) LIMIT 1`
	var kind string
	err := s.DB.QueryRowContext(ctx, query, id).Scan(&kind)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	switch kind {
	case "schedule":
		return "请先暂停或取消项目的训练计划。", nil
	case "alert_rule":
		return "请先在监控报表中停用项目的告警规则。", nil
	case "event_consumer":
		return "项目中还有待处理的事件，请等待处理完成或暂停消费。", nil
	case "":
		online, err := delivery.HasLiveService(ctx, s.Store, id)
		if online {
			return "请先在部署与推理中暂停项目的在线服务。", nil
		}
		return "", err
	default:
		return "项目中还有未结束或状态待核实的任务，请先在后台任务中核对。", nil
	}
}

func (s *Server) moveProject(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 && !core.Read(w, r, &struct{}{}) {
		return
	}
	ctx, id := r.Context(), r.PathValue("project_id")
	from, to := "project", deletedProject
	if r.Method == http.MethodPost {
		from, to = to, from
	}
	fail := func() {
		core.Error(w, 503, "PROJECT_MOVE", "项目状态暂时无法更新，请刷新列表后重试。")
	}
	var item Project
	if err := s.Get(ctx, "", from, id, &item); errors.Is(err, sql.ErrNoRows) {
		core.Error(w, 404, "NOT_FOUND", "未找到项目，请刷新列表。")
		return
	} else if err != nil || item.ID != id {
		fail()
		return
	}
	if to == deletedProject {
		reason, err := s.projectConflict(ctx, id)
		if err != nil {
			fail()
			return
		}
		if reason != "" {
			core.Error(w, 409, "PROJECT_BUSY", reason)
			return
		}
	}
	// Only the global index entry moves. Project-scoped rows, artifacts,
	// connection ownership and external data remain untouched.
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE resources SET kind=?, updated_us=?
		WHERE project='' AND kind=? AND id=?`, to, time.Now().UnixMicro(), from, id)
	if err != nil {
		fail()
		return
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		fail()
		return
	}
	if core.Commit(ctx, tx, 200, item) != nil {
		fail()
		return
	}
	core.JSON(w, 200, item)
}

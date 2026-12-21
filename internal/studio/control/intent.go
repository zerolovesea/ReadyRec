package control

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"readyrec/internal/studio/core"
)

// 只纳入能在最后一个短事务中封存本地状态的用例。Spark 等远端
// 操作仍须提前持久化意图，防止中途退出后重新发起外部副作用。
func localMutation(action string) bool {
	const base = "/v3/projects/{project_id}"
	switch action {
	case "POST /v3/projects", deleteProject, restoreProject:
		return true
	}
	method, route, _ := strings.Cut(action, " ")
	suffix, ok := strings.CutPrefix(route, base)
	if !ok {
		return false
	}
	switch method + " " + suffix {
	case "POST /connections", "POST /snapshots", "POST /snapshots/compose", "POST /flows",
		"PATCH /flows/{flow_id}/draft", "POST /feature-versions",
		"POST /schedules", "PUT /schedules/{id}", "POST /runs/{id}/cancel", "POST /model-versions/{id}/replay",
		"PUT /blocks", "POST /reports", "POST /alerts", "PUT /alerts/{id}/ack", "PUT /alerts/{id}/status",
		"POST /plans", "POST /runs", "POST /searches", "POST /model-drafts", "POST /comparisons",
		"PUT /model-versions/{id}/approval", "POST /releases", "POST /releases/{id}/validate",
		"POST /releases/{id}/submit", "PUT /releases/{id}/approval", "PUT /releases/{id}/routing",
		"POST /deliveries", "PUT /deliveries/{id}/void":
		return true
	}
	return false
}

type mutation struct{ key, digest, project, action, trace string }

func (m mutation) record(tx *sql.Tx, status int, b []byte) error {
	now := time.Now().UnixMicro()
	if status < 500 && status != 429 {
		if _, err := tx.Exec("INSERT INTO requests(key,digest,status,result,created_us) VALUES(?,?,?,?,?)", m.key, m.digest, status, b, now); err != nil {
			return err
		}
	}
	_, err := tx.Exec("INSERT INTO audit(project,action,status,trace,at_us) VALUES(?,?,?,?,?)", m.project, m.action, status, m.trace, now)
	return err
}

func (s *Server) localWrite(w http.ResponseWriter, r *http.Request, m mutation) {
	// 同一工作区由单进程独占。并发同号请求等原操作提交后再读，其他键不互相阻塞。
	ctx := r.Context()
	done := make(chan struct{})
	for {
		pending, busy := s.intents.LoadOrStore(m.key, done)
		if !busy {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-pending.(chan struct{}):
		}
	}
	defer func() { s.intents.Delete(m.key); close(done) }()
	fail := func() { core.Error(w, 503, "STORE_UNAVAILABLE", "操作未能确认，请使用原操作号重试。") }
	var digest string
	var status int
	var result []byte
	err := s.DB.QueryRowContext(ctx, "SELECT digest,status,result FROM requests WHERE key=?", m.key).Scan(&digest, &status, &result)
	if err == nil {
		if digest != m.digest || status == 0 || result == nil {
			core.Error(w, 409, "CHECK_INTENT", "该操作号已使用，请核对原任务。")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(result)
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		fail()
		return
	}
	var recorded bool
	ctx = core.WithReceipt(ctx, func(tx *sql.Tx, status int, body []byte) error {
		if err := m.record(tx, status, body); err != nil {
			return err
		}
		recorded = true
		return nil
	})
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Trace-ID", m.trace)
	s.Mux.ServeHTTP(rec, r.WithContext(ctx))
	// 校验失败或复用已有任务不写业务状态，独立记账。限流和服务故障允许原号重试。
	if !recorded {
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		tx, err := s.DB.BeginTx(auditCtx, nil)
		if err != nil {
			fail()
			return
		}
		defer tx.Rollback()
		if m.record(tx, rec.Code, rec.Body.Bytes()) != nil || tx.Commit() != nil {
			fail()
			return
		}
	}
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

package trainer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

// Schedules are local and finite. Each tick creates an unapproved candidate
// through the same plan checks and bounded executor used for manual training.
type scheduleRequest struct {
	Source    string    `json:"source_id"`
	Digest    string    `json:"digest"`
	Next      time.Time `json:"next_at"`
	Period    string    `json:"period"`
	Remaining int       `json:"remaining"`
	Latest    bool      `json:"latest_matching"`
}
type schedule struct {
	scheduleRequest
	ID       string `json:"id"`
	Model    string `json:"model"`
	Feature  string `json:"feature"`
	State    string `json:"state"`
	Revision int    `json:"revision"`
	History  []tick `json:"history"`
}
type tick struct {
	At      time.Time `json:"at"`
	Run     string    `json:"run_id,omitempty"`
	State   string    `json:"state"`
	Message string    `json:"message,omitempty"`
}
type scheduler struct {
	service *service
	mu      sync.Mutex
}

func (a *scheduler) source(ctx context.Context, p string, input scheduleRequest) (Run, bool) {
	var r Run
	err := a.service.store.Get(ctx, p, "run", input.Source, &r)
	return r, err == nil && r.ID == input.Source && r.State == "succeeded" && r.Approved && r.Approval == "approved" && r.Digest != "" && r.Digest == input.Digest
}

func (a *scheduler) register(m *http.ServeMux) {
	const path = "/v3/projects/{project_id}/schedules"
	store := a.service.store
	m.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		var items []schedule
		if err := store.List(r.Context(), r.PathValue("project_id"), "schedule", &items); err != nil {
			internal(w)
			return
		}
		core.JSON(w, 200, map[string]any{"items": items})
	})
	m.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		var input scheduleRequest
		if !core.Read(w, r, &input) {
			return
		}
		ctx, p := r.Context(), r.PathValue("project_id")
		input.Next = input.Next.UTC()
		now := time.Now().UTC()
		if !input.Next.After(now) || input.Next.After(now.AddDate(1, 0, 0)) || input.Remaining < 1 || input.Remaining > 30 || !slices.Contains([]string{"once", "daily", "weekly"}, input.Period) || input.Period == "once" && input.Remaining != 1 {
			core.Error(w, 422, "INVALID_SCHEDULE", "首次执行必须在未来一年内，周期计划允许 1 至 30 次。")
			return
		}
		source, ok := a.source(ctx, p, input)
		if !ok {
			core.Error(w, 409, "INVALID_BASE", "请选择当前项目中仍已批准的模型。")
			return
		}
		job := schedule{scheduleRequest: input, ID: core.ID("schedule"), Model: source.Name + " · " + source.VersionName, Feature: source.FeatureName, State: "armed", Revision: 1, History: []tick{}}
		if err := store.SaveResult(ctx, p, "schedule", job.ID, job, 201); err != nil {
			internal(w)
			return
		}
		core.JSON(w, 201, job)
	})
	m.HandleFunc("PUT "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Revision int    `json:"revision"`
			Action   string `json:"action"`
		}
		if !core.Read(w, r, &req) {
			return
		}
		p, id, ctx := r.PathValue("project_id"), r.PathValue("id"), r.Context()
		a.mu.Lock()
		defer a.mu.Unlock()
		var item schedule
		if store.Get(ctx, p, "schedule", id, &item) != nil {
			core.Error(w, 404, "NOT_FOUND", "找不到此计划。")
			return
		}
		if req.Revision != item.Revision || item.State == "done" || item.State == "cancelled" {
			core.Error(w, 409, "STALE", "计划已变化，请刷新并核对执行记录。")
			return
		}
		switch {
		case req.Action == "pause" && item.State == "armed":
			item.State = "paused"
		case req.Action == "resume" && item.State == "paused":
			if _, ok := a.source(ctx, p, item.scheduleRequest); !ok {
				core.Error(w, 409, "INVALID_BASE", "基准模型未批准。")
				return
			}
			item.State = "armed"
		case req.Action == "cancel":
			item.State = "cancelled"
		default:
			core.Error(w, 422, "INVALID_ACTION", "不支持当前状态下的操作。")
			return
		}
		item.Revision++
		if store.SaveResult(ctx, p, "schedule", id, item, 200) != nil {
			internal(w)
			return
		}
		core.JSON(w, 200, item)
	})
}

// A stable plan key closes the gap between durable reservation and recording the
// tick. A crash in that gap recovers the original run, even after the deadline.
func (a *scheduler) dispatch(ctx context.Context, p string, item schedule, now time.Time) tick {
	s := a.service.store
	out := tick{At: item.Next, State: "failed"}
	id := "plan_" + sum([]byte(item.ID + "|" + item.Next.Format(time.RFC3339Nano)))[:32]
	var prior Run
	err := s.Get(ctx, p, "run", "run_"+id, &prior)
	if err == nil {
		out.State = "submitted"
		out.Run = prior.ID
		return out
	}
	if !errors.Is(err, sql.ErrNoRows) {
		out.Message = "原任务状态不可核实"
		return out
	}
	if now.Sub(item.Next) > 15*time.Minute {
		out.State = "skipped"
		out.Message = "超过 15 分钟补跑窗口"
		return out
	}
	base, ok := a.source(ctx, p, item.scheduleRequest)
	if !ok {
		out.Message = "基准审批已失效"
		return out
	}
	c := base.Config
	c.VersionName = fmt.Sprintf("auto-%s-%s", item.ID[len(item.ID)-8:], item.Next.UTC().Format("20060102-150405"))
	c.Params.Search = nil // Reuse the selected hyperparameters, do not launch another search.
	if item.Latest {
		var versions []data.FeatureVersion
		if s.List(ctx, p, "feature_version", &versions) != nil {
			out.Message = "读取特征版本失败"
			return out
		}
		found := slices.IndexFunc(versions, func(f data.FeatureVersion) bool { return f.Signature == base.Signature })
		if found < 0 {
			out.Message = "没有同一特征配方的可用快照"
			return out
		}
		c.FeatureVersion = versions[found].ID
	}
	d, err := data.Load(ctx, s, p, c.FeatureVersion)
	if err != nil || d.Signature != base.Signature {
		out.Message = "特征版本不可用或签名已变更"
		return out
	}
	plan, err := preflight(ctx, c, d)
	if err != nil {
		out.Message = "训练预检未通过，请手动核对特征与配置"
		return out
	}
	plan.ID = id
	if err = s.Put(ctx, p, "train_plan", id, plan); err != nil {
		out.Message = "冻结训练计划失败"
		return out
	}
	if _, ok := a.source(ctx, p, item.scheduleRequest); !ok {
		out.Message = "提交前基准审批已失效"
		return out
	}
	run, err := a.service.reserve(ctx, p, plan)
	if err != nil {
		out.Message = "提交训练失败，请检查版本及机器队列"
		return out
	}
	out.State = "submitted"
	out.Run = run.ID
	return out
}
func (a *scheduler) process(ctx context.Context, p, id string, now time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.service.store
	var job schedule
	if err := s.Get(ctx, p, "schedule", id, &job); err != nil {
		return err
	}
	if job.State != "armed" || job.Next.After(now) {
		return nil
	}
	event := a.dispatch(ctx, p, job, now)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	job.History = append(job.History, event)
	job.Remaining--
	job.Revision++
	if job.Remaining <= 0 || job.Period == "once" {
		job.State = "done"
	} else {
		days := 1
		if job.Period == "weekly" {
			days = 7
		}
		job.Next = job.Next.AddDate(0, 0, days)
		if event.State == "failed" {
			job.State = "paused"
		}
	}
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE resources SET body=?, updated_us=? WHERE project=? AND kind='schedule' AND id=?", raw, now.UnixMicro(), p, id); err != nil {
		return err
	}
	status := 202
	if event.State != "submitted" {
		status = 409
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO audit(project,action,status,trace,at_us) VALUES(?,?,?,?,?)", p, "scheduler /runs", status, core.ID("t"), now.UnixMicro()); err != nil {
		return err
	}
	return tx.Commit()
}
func (a *scheduler) due(ctx context.Context, now time.Time) error {
	rows, err := a.service.store.DB.QueryContext(ctx, `SELECT project,id FROM resources WHERE kind='schedule'
 AND json_extract(CAST(body AS TEXT),'$.state')='armed'
 AND julianday(json_extract(CAST(body AS TEXT),'$.next_at'))<=julianday(?) ORDER BY updated_us LIMIT 16`, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids [][2]string
	for rows.Next() {
		var id [2]string
		if err := rows.Scan(&id[0], &id[1]); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := a.process(ctx, id[0], id[1], now); err != nil {
			return err
		}
	}
	return nil
}
func (a *scheduler) loop(ctx context.Context) {
	timer := time.NewTicker(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			_ = a.due(ctx, time.Now().UTC())
		}
	}
}

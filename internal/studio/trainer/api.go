package trainer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
)

func (v *service) getRun(w http.ResponseWriter, r *http.Request) (Run, bool) {
	var run Run
	if err := v.store.Get(r.Context(), r.PathValue("project_id"), "run", r.PathValue("id"), &run); err != nil {
		core.Error(w, 404, "RUN_NOT_FOUND", "找不到此运行")
		return run, false
	}
	return run, true
}

func (v *service) plan(w http.ResponseWriter, r *http.Request) {
	var c Config
	if !core.Read(w, r, &c) {
		return
	}
	if c.Params.Routes == nil {
		c.Params.Routes = []string{}
	}
	c.Name = strings.TrimSpace(c.Name)
	c.VersionName = strings.TrimSpace(c.VersionName)
	p := r.PathValue("project_id")
	d, err := data.Load(r.Context(), v.store, p, c.FeatureVersion)
	if err != nil {
		core.Error(w, 422, "FEATURE_UNAVAILABLE", "特征版本不存在或校验失败，请重新保存")
		return
	}
	pl, err := preflight(r.Context(), c, d)
	if err != nil {
		core.Error(w, 422, "PLAN_INVALID", err.Error())
		return
	}
	pl.ID = core.ID("plan")
	if err = v.store.SaveResult(r.Context(), p, "train_plan", pl.ID, pl, 201); err != nil {
		internal(w)
		return
	}
	core.JSON(w, 201, pl)
}

func internal(w http.ResponseWriter) {
	core.Error(w, 503, "TRAINING_STORE_FAILED", "控制库暂不可用，请核实任务状态")
}

func (v *service) submit(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID     string `json:"plan_id"`
		Digest string `json:"plan_digest"`
	}
	if !core.Read(w, r, &input) {
		return
	}
	p := r.PathValue("project_id")
	var pl plan
	if v.store.Get(r.Context(), p, "train_plan", input.ID, &pl) != nil || pl.Digest != input.Digest {
		core.Error(w, 409, "PLAN_STALE", "训练计划无效，请重新检查")
		return
	}
	run, err := v.reserve(r.Context(), p, pl)
	switch {
	case errors.Is(err, errQueue):
		core.Error(w, 429, "QUEUE_FULL", err.Error())
	case errors.Is(err, errConflict):
		core.Error(w, 409, "VERSION_CONFLICT", err.Error())
	case time.Now().After(pl.Expires) && err != nil:
		core.Error(w, 409, "PLAN_STALE", "训练计划已过期，请重新检查")
	case err != nil:
		internal(w)
	default:
		core.JSON(w, 202, run)
	}
}

func (v *service) approval(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision int    `json:"revision"`
		Digest   string `json:"digest"`
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if !core.Read(w, r, &req) {
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" || len(req.Reason) > 1200 {
		core.Error(w, 422, "REVIEW_REASON", "请填写审核意见，最多 400 个汉字")
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	run, ok := v.getRun(w, r)
	if !ok {
		return
	}
	p := r.PathValue("project_id")
	valid := run.Approval == "pending" && slices.Contains([]string{"approved", "rejected"}, req.Decision) || run.Approved && req.Decision == "revoked"
	if !valid || run.State != "succeeded" || run.Revision != req.Revision || run.Digest != req.Digest {
		core.Error(w, 409, "REVIEW_CONFLICT", "审批状态或摘要已更新，请刷新并复核版本")
		return
	}
	if req.Decision == "approved" {
		if _, err := loadArtifact(v.store, p, run); err != nil {
			core.Error(w, 409, "MODEL_INVALID", err.Error())
			return
		}
	}
	run.Approval = req.Decision
	run.Approved = req.Decision == "approved"
	run.Revision++
	run.Decisions = append(run.Decisions, decision{req.Decision, req.Reason, time.Now().UTC()})
	run.note("本人确认 · " + map[string]string{"approved": "已批准", "revoked": "已撤销", "rejected": "已驳回"}[req.Decision])
	if v.store.SaveResult(r.Context(), p, "run", run.ID, run, 200) != nil {
		internal(w)
		return
	}
	core.JSON(w, 200, run)
}

func (v *service) replay(w http.ResponseWriter, r *http.Request) {
	var request struct {
		FeatureVersion string `json:"feature_version"`
		SnapshotID     string `json:"snapshot_id"`
	}
	if !core.Read(w, r, &request) {
		return
	}
	run, ok := v.getRun(w, r)
	if !ok {
		return
	}
	if run.State != "succeeded" || run.Approval == "revoked" || run.Approval == "rejected" {
		core.Error(w, 409, "MODEL_UNAVAILABLE", "仅可试算已训练且未退役的模型")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(run.Params.Timeout)*time.Second)
	defer cancel()
	p := r.PathValue("project_id")
	var feature data.FeatureVersion
	if (request.FeatureVersion == "") == (request.SnapshotID == "") {
		core.Error(w, 422, "REPLAY_INPUT", "请只选择一个特征版本或预测快照")
		return
	}
	if request.FeatureVersion != "" && (v.store.Get(ctx, p, "feature_version", request.FeatureVersion, &feature) != nil || feature.ID != request.FeatureVersion) {
		core.Error(w, 422, "FEATURE_UNAVAILABLE", "未找到此特征版本")
		return
	}
	if request.SnapshotID != "" || feature.LabelKind == "none" && (run.Task == "classification" || run.Task == "regression") {
		input := replay{SnapshotID: request.SnapshotID, RunID: run.ID}
		if feature.ID != "" {
			input.FeatureVersion, input.SnapshotID, input.FeatureName = feature.ID, feature.SnapshotID, feature.Name
		}
		v.scoreSnapshot(ctx, w, r, run, input)
		return
	}
	if feature.Signature != run.Signature {
		core.Error(w, 422, "FEATURE_SIGNATURE_MISMATCH", "标签、字段顺序或特征语义已改变，请使用相同配方或重训")
		return
	}
	if strings.HasSuffix(r.URL.Path, "/compatibility") {
		core.JSON(w, 200, map[string]any{"compatible": true, "signature": run.Signature})
		return
	}
	d, err := data.Load(ctx, v.store, p, feature.ID)
	if err != nil {
		core.Error(w, 422, "FEATURE_UNAVAILABLE", "无法核验该特征快照")
		return
	}
	if _, err = inspectInput(ctx, run.Config, d, false); err != nil {
		core.Error(w, 422, "REPLAY_UNAVAILABLE", err.Error())
		return
	}
	a, err := loadArtifact(v.store, p, run)
	if err != nil {
		core.Error(w, 409, "MODEL_INVALID", err.Error())
		return
	}
	rows, summary, err := predict(ctx, &a.Model, d, run.SnapshotID == d.SnapshotID)
	if err != nil {
		core.Error(w, 422, "REPLAY_FAILED", "试算未完成，检查样本与时限")
		return
	}
	// Different time windows may overlap the original training partition. Never
	// attach offline test claims to a projection on an unverified new cohort.
	if run.SnapshotID != d.SnapshotID {
		summary = metrics{}
	}
	if len(rows) > 0 {
		var score float64
		var groups, total int
		for _, v := range rows {
			if v.Rank <= 1 {
				groups++
			}
			if v.Rank > 0 {
				score += v.Score
				total++
			}
		}
		summary["replay/subjects"] = float64(groups)
		summary["replay/outputs"] = float64(total)
		if total > 0 {
			summary["replay/mean_score"] = score / float64(total)
		}
	}
	res := replay{ID: core.ID("replay"), RunID: run.ID, FeatureVersion: feature.ID, FeatureName: feature.Name, CreatedAt: time.Now().UTC(), Rows: len(d.Rows), Metrics: summary}
	v.mu.Lock()
	defer v.mu.Unlock()
	latest, ok := v.getRun(w, r)
	if !ok {
		return
	}
	if latest.Revision != run.Revision {
		core.Error(w, 409, "REPLAY_STALE", "模型状态已更新，请重新检查")
		return
	}
	if v.store.SaveResult(ctx, p, "replay", res.ID, res, 200) != nil {
		internal(w)
		return
	}
	core.JSON(w, 200, res)
}

// Register adds personal-workspace routes. The enclosing server enforces project
// membership, CSRF and idempotency before dispatching any handler.
func Register(m *http.ServeMux, s *core.Store) {
	register(m, s)
}

// RegisterScheduled starts the durable personal scheduler until the server stops.
func RegisterScheduled(ctx context.Context, m *http.ServeMux, s *core.Store) func() {
	ctx, cancel := context.WithCancel(ctx)
	scheduler := register(m, s)
	done := make(chan struct{})
	go func() { defer close(done); scheduler.loop(ctx) }()
	return func() {
		cancel()
		<-done
		v := scheduler.service
		v.mu.Lock()
		v.stopping = true
		for _, stop := range v.cancels {
			stop()
		}
		v.mu.Unlock()
		v.workers.Wait()
	}
}

func register(m *http.ServeMux, s *core.Store) *scheduler {
	v := &service{store: s, cancels: map[string]context.CancelFunc{}}
	if err := v.recoverLocal(context.Background()); err != nil {
		panic(fmt.Errorf("无法恢复训练状态: %w", err))
	}
	const base = "/v3/projects/{project_id}"
	type draft struct {
		Config
		ID        string    `json:"id"`
		CreatedAt time.Time `json:"created_at"`
	}
	m.HandleFunc("GET "+base+"/model-drafts", func(w http.ResponseWriter, r *http.Request) {
		var items []draft
		if s.List(r.Context(), r.PathValue("project_id"), "trial_draft", &items) != nil {
			internal(w)
			return
		}
		core.JSON(w, 200, map[string]any{"items": items})
	})
	m.HandleFunc("POST "+base+"/model-drafts", func(w http.ResponseWriter, r *http.Request) {
		var c Config
		if !core.Read(w, r, &c) {
			return
		}
		var f data.FeatureVersion
		p := r.PathValue("project_id")
		if s.Get(r.Context(), p, "feature_version", c.FeatureVersion, &f) != nil {
			core.Error(w, 422, "FEATURE_UNAVAILABLE", "特征版本不存在")
			return
		}
		if err := checkConfig(c, &data.Dataset{Columns: f.Columns, Recommendation: f.Recommendation, LabelKind: f.LabelKind}); err != nil {
			core.Error(w, 422, "DRAFT_INVALID", err.Error())
			return
		}
		if c.Params.Routes == nil {
			c.Params.Routes = []string{}
		}
		d := draft{c, core.ID("draft"), time.Now().UTC()}
		if s.SaveResult(r.Context(), p, "trial_draft", d.ID, d, 201) != nil {
			internal(w)
			return
		}
		core.JSON(w, 201, d)
	})
	m.HandleFunc("POST "+base+"/plans", v.plan)
	m.HandleFunc("POST "+base+"/comparisons", v.compare)
	m.HandleFunc("POST "+base+"/runs", v.submit)
	m.HandleFunc("POST "+base+"/searches", v.submit)
	m.HandleFunc("GET "+base+"/searches/{id}/trials", func(w http.ResponseWriter, r *http.Request) {
		run, ok := v.getRun(w, r)
		if !ok {
			return
		}
		records := []trialRecord{}
		for _, t := range run.Trials {
			if t.State == "queued" {
				continue
			}
			var record trialRecord
			if err := v.store.Get(r.Context(), r.PathValue("project_id"), "tuning_trial", t.ID, &record); err != nil || record.ParentID != run.ID {
				internal(w)
				return
			}
			records = append(records, record)
		}
		core.JSON(w, 200, map[string]any{"items": records, "best_trial": run.BestTrial})
	})
	m.HandleFunc("GET "+base+"/runs", v.listRuns)
	for _, path := range []string{"/runs/{id}", "/model-versions/{id}", "/runs/{id}/metrics", "/runs/{id}/logs"} {
		m.HandleFunc("GET "+base+path, func(w http.ResponseWriter, r *http.Request) {
			run, ok := v.getRun(w, r)
			if !ok {
				return
			}
			switch path {
			case "/runs/{id}/metrics":
				core.JSON(w, 200, run.Metrics)
			case "/runs/{id}/logs":
				core.JSON(w, 200, map[string]any{"items": run.Logs})
			default:
				items := []Run{run}
				if err := resolveCohorts(r.Context(), s, r.PathValue("project_id"), items); err != nil {
					internal(w)
					return
				}
				core.JSON(w, 200, items[0])
			}
		})
	}
	m.HandleFunc("POST "+base+"/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		run, err := v.cancel(r.Context(), r.PathValue("project_id"), r.PathValue("id"))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			internal(w)
			return
		}
		if err != nil {
			core.Error(w, 404, "RUN_NOT_FOUND", "找不到此运行")
			return
		}
		core.JSON(w, 200, run)
	})
	m.HandleFunc("PUT "+base+"/model-versions/{id}/approval", v.approval)
	m.HandleFunc("POST "+base+"/model-versions/{id}/compatibility", v.replay)
	m.HandleFunc("POST "+base+"/model-versions/{id}/replay", v.replay)
	m.HandleFunc("GET "+base+"/model-versions/{id}/replays/{replay_id}/predictions", v.replayPredictions)
	m.HandleFunc("GET "+base+"/model-versions/{id}/replays/{replay_id}/evaluation", v.replayPredictions)
	m.HandleFunc("GET "+base+"/model-versions/{id}/replays", func(w http.ResponseWriter, r *http.Request) {
		run, ok := v.getRun(w, r)
		if !ok {
			return
		}
		var items []replay
		if v.store.List(r.Context(), r.PathValue("project_id"), "replay", &items) != nil {
			internal(w)
			return
		}
		items = slices.DeleteFunc(items, func(item replay) bool { return item.RunID != run.ID })
		core.JSON(w, 200, map[string]any{"items": items})
	})
	clock := &scheduler{service: v}
	clock.register(m)
	return clock
}

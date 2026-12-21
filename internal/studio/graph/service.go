package graph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/data"
	"readyrec/internal/studio/trainer"
)

type service struct {
	torch         gpuProbe
	ctx           context.Context
	st            *core.Store
	g             gateway
	movie, reason string
	mu            sync.Mutex
	wg            sync.WaitGroup
	active        string
	reachable     func(context.Context) bool
	invoke        func(context.Context, record, string, []byte) (string, error)
}

const kind = "spark_graph"
const route = "/v3/projects/{project_id}/spark/graph"

// Register connects the Spark graph handlers and returns shutdown and availability.
func Register(ctx context.Context, m *http.ServeMux, st *core.Store, movie string) (func(), bool) {
	c, stop := context.WithCancel(ctx)
	s := &service{ctx: c, st: st, movie: movie}
	var err error
	s.g, err = configuration(c)
	s.invoke = s.g.invoke
	s.reachable = s.g.reachable
	if err != nil {
		s.reason = err.Error()
	} else if err = s.recover(); err != nil {
		s.reason = "有待核实的任务，请先检查工作区"
	}
	m.HandleFunc("GET "+route, s.list)
	m.HandleFunc("GET /v3/projects/{project_id}/activity", s.activity)
	m.HandleFunc("GET /v3/projects/{project_id}/workflow", s.workflow)
	m.HandleFunc("GET "+route+"/runs/{id}", s.get)
	m.HandleFunc("POST "+route+"/plans", s.plan)
	s.registerDrafts(m)
	m.HandleFunc("POST "+route+"/snapshots/{id}/train", s.snapshotTrain)
	m.HandleFunc("POST "+route+"/runs", s.submit)
	m.HandleFunc("POST "+route+"/runs/{id}/{action}", s.action)
	releaseHive := s.registerHive(m)
	return func() { stop(); releaseHive(); s.wg.Wait() }, s.reason == ""
}

func (s *service) recover() error {
	rows, err := s.st.DB.QueryContext(s.ctx, "SELECT project,body FROM resources WHERE kind=?", kind)
	if err != nil {
		return err
	}
	defer rows.Close()
	var project string
	var existing record
	for rows.Next() {
		var p string
		var raw []byte
		var j record
		if rows.Scan(&p, &raw) != nil || json.Unmarshal(raw, &j) != nil {
			return errors.New("invalid record")
		}
		if j.active() {
			if j.AttemptApp == "" && len(j.Applications) > 0 {
				// Records written before per-attempt tracking can still be
				// reconciled without reusing an earlier phase's application.
				last := j.Applications[len(j.Applications)-1]
				for i := len(j.Logs) - 1; i >= 0; i-- {
					if strings.Contains(j.Logs[i], j.Attempt) {
						break
					}
					if strings.HasSuffix(j.Logs[i], "已分配 "+last) {
						j.RemoteSeen, j.AttemptApp = true, last
						break
					}
				}
			}
			if project != "" {
				return errors.New("multiple active jobs")
			}
			project = p
			existing = j
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if project != "" {
		s.watch(project, existing, true)
	}
	return nil
}
func (s *service) list(w http.ResponseWriter, r *http.Request) {
	var items []Job
	if s.st.List(r.Context(), r.PathValue("project_id"), kind, &items) != nil {
		core.Error(w, 503, "READ", "无法读取集群记录")
		return
	}
	for i := range items {
		items[i] = s.visible(r.Context(), r.PathValue("project_id"), items[i])
	}
	core.JSON(w, 200, map[string]any{"items": items, "enabled": s.reason == "", "reason": s.reason, "database": s.g.Database, "prefix": s.g.Prefix, "queue": "default", "torch": s.torch.status(r.Context()), "snapshots": s.snapshots(r.PathValue("project_id"))})
}
func (s *service) get(w http.ResponseWriter, r *http.Request) {
	var j Job
	if s.st.Get(r.Context(), r.PathValue("project_id"), kind, r.PathValue("id"), &j) != nil {
		core.Error(w, 404, "NOT_FOUND", "未找到集群任务")
		return
	}
	core.JSON(w, 200, s.visible(r.Context(), r.PathValue("project_id"), j))
}
func (s *service) plan(w http.ResponseWriter, r *http.Request) {
	if s.reason != "" {
		core.Error(w, 503, "OFFLINE", s.reason)
		return
	}
	plan := s.inspectPlan(w, r)
	if plan == nil {
		return
	}
	ctx, p := r.Context(), r.PathValue("project_id")
	if s.st.Create(ctx, p, "spark_plan", plan.ID, plan) != nil {
		core.Error(w, 503, "PLAN", "保存预检失败")
		return
	}
	core.JSON(w, 201, plan)
}

// inspectPlan validates the complete request against the frozen feature
// version. It neither stores an executable plan nor contacts a worker.
func (s *service) inspectPlan(w http.ResponseWriter, r *http.Request) *Plan {
	ctx, p := r.Context(), r.PathValue("project_id")
	var v Request
	if !core.Read(w, r, &v) {
		return nil
	}
	v.Config = trainer.NormalizeSparkConfig(v.Config)
	if err := validate(v); err != nil {
		core.Error(w, 422, "RESOURCE", err.Error())
		return nil
	}
	if v.Cascade != nil {
		if err := v.orderCascade(); err != nil {
			core.Error(w, 422, "CASCADE", err.Error())
			return nil
		}
	}
	var version data.FeatureVersion
	if s.st.Get(ctx, p, "feature_version", v.Config.FeatureVersion, &version) != nil {
		core.Error(w, 422, "INPUT", "请选择已保存的特征版本")
		return nil
	}
	var in data.SparkInput
	var err error
	copies := 1
	if version.Hive {
		in, err = data.InspectHive(ctx, s.st, p, version.ID)
		if err == nil && (version.ID != v.Config.FeatureVersion || v.Rows != in.Rows) {
			err = errors.New("Hive 仅支持按特征版本的有效行数执行")
		}
	} else if slices.Contains([]int{100000, 1000000, 1800000}, v.Rows) {
		in, err = data.InspectSpark(ctx, s.st, p, v.Config.FeatureVersion, s.movie)
		copies = v.Rows / 100000
	} else {
		err = errors.New("公开回放请选择登记的容量档")
	}
	if err != nil {
		core.Error(w, 422, "INPUT", "请选择已核验的 Hive 或 MovieLens 特征版本。"+err.Error())
		return nil
	}
	d, err := data.Load(ctx, s.st, p, v.Config.FeatureVersion)
	if err != nil || len(d.Columns) > 32 || len(d.Columns) == 0 && v.Config.Algorithm == "rank_lr" {
		core.Error(w, 422, "FEATURES", "特征版本无效，学习精排需 1–32 列")
		return nil
	}
	if err = trainer.ValidateSpark(ctx, v.Config, d); err != nil {
		core.Error(w, 422, "CONFIG", err.Error())
		return nil
	}
	if (v.Config.Algorithm == "content" || slices.Contains(v.Config.Params.Routes, "content")) && in.Version.Recipe.Group == "" {
		core.Error(w, 422, "GROUP", "内容召回需要物品分组")
		return nil
	}
	plan := Plan{Request: v, Hive: version.Hive, ID: core.ID("p"), FeatureName: in.Version.Name, Columns: in.Version.Columns, Signature: in.Version.Signature, Input: in.Digest, Site: digest(s.g.site), Worker: s.g.code, Expires: time.Now().UTC().Add(30 * time.Minute), Operators: []string{}}
	if plan.Columns == nil {
		plan.Columns = []string{}
	}
	for _, n := range in.Version.Recipe.Nodes {
		plan.Operators = append(plan.Operators, n.Op)
	}
	plan.Folds = make(map[string]int, 3)
	for _, name := range []string{"train", "valid", "test"} {
		plan.Folds[name] = in.Counts[name] * copies
	}
	if v.Cascade != nil {
		if err := s.prepareCascade(ctx, p, &plan, d, version, r.Pattern == "POST "+route+"/drafts"); err != nil {
			core.Error(w, 422, "CASCADE", err.Error())
			return nil
		}
	} else if trainer.IsTorch(v.Config.Algorithm) {
		if err := s.prepareGPU(ctx, p, &plan, d, version, r.Pattern == "POST "+route+"/drafts"); err != nil {
			core.Error(w, 422, "GPU", err.Error())
			return nil
		}
	}
	plan.Digest = plan.sealed()
	return &plan
}

func (s *service) submit(w http.ResponseWriter, r *http.Request) {
	ctx, p := r.Context(), r.PathValue("project_id")
	var v struct {
		Plan   string `json:"plan_id"`
		Digest string `json:"digest"`
	}
	if !core.Read(w, r, &v) {
		return
	}
	var plan Plan
	if s.reason != "" || s.st.Get(ctx, p, "spark_plan", v.Plan, &plan) != nil || plan.Snapshot != nil || plan.Digest != v.Digest || plan.Digest != plan.sealed() || plan.Worker != s.g.code || plan.Site != digest(s.g.site) {
		core.Error(w, 409, "PLAN", "预检或执行域已变化，请重新预检")
		return
	}
	var id string
	k := digest([]string{plan.Config.Name, plan.Config.VersionName})
	// An unreachable gateway must not reserve a new graph version or fill
	// the sole queue slot. Probe outside the monitor lock and repeat the
	// version lookup under lock so idempotent requests remain read-only.
	offline := plan.Cascade != nil && !time.Now().After(plan.Expires) &&
		errors.Is(s.st.Get(ctx, p, "spark_version", k, &id), sql.ErrNoRows) &&
		(s.reachable == nil || !s.reachable(ctx))
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.st.Get(ctx, p, "spark_version", k, &id); err == nil {
		var j Job
		if s.st.Get(ctx, p, kind, id, &j) == nil && j.Plan.ID == v.Plan {
			core.JSON(w, 200, s.visible(r.Context(), r.PathValue("project_id"), j))
			return
		}
		core.Error(w, 409, "VERSION", "模型版本已存在，请更换版本名")
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		core.Error(w, 503, "VERSION", "版本记录不可用")
		return
	}
	if time.Now().After(plan.Expires) {
		core.Error(w, 409, "EXPIRED", "预检已过期，请重新预检")
		return
	}
	if offline {
		core.Error(w, 503, "GATEWAY", "无法连接 Spark 提交端或启动环境未就绪。请检查内网、SSH 和 Spark 配置后重试。尚未提交训练，版本名仍可用。")
		return
	}
	if plan.Hive {
		in, err := data.InspectHive(ctx, s.st, p, plan.Config.FeatureVersion)
		if err != nil || in.Digest != plan.Input {
			core.Error(w, 409, "INPUT", "Hive 来源或授权已变化，请重新预检")
			return
		}
	}
	if s.authorizeModels(ctx, p, plan) != nil {
		core.Error(w, 409, "GPU", "GPU 执行域或来源授权已改变，请重新预检")
		return
	}
	s.create(w, ctx, p, plan, false, k)
}
func (s *service) create(w http.ResponseWriter, ctx context.Context, p string, plan Plan, bench bool, key string) {
	if s.active != "" {
		core.Error(w, 409, "BUSY", "default 队列已有本工作台提交的任务，请等待终态")
		return
	}
	j := newJob(plan, s.g.site, bench)
	tx, err := s.st.DB.BeginTx(ctx, nil)
	if err == nil {
		defer tx.Rollback()
		now := time.Now().UnixMicro()
		b, _ := json.Marshal(j)
		_, err = tx.ExecContext(ctx, "INSERT INTO resources VALUES(?,?,?,?,?,?)", p, kind, j.ID, b, now, now)
		if err == nil && !bench {
			id, _ := json.Marshal(j.ID)
			_, err = tx.ExecContext(ctx, "INSERT INTO resources VALUES(?,?,?,?,?,?)", p, "spark_version", key, id, now, now)
		}
		if err == nil {
			err = tx.Commit()
		}
	}
	if err != nil {
		core.Error(w, 503, "RESERVE", "登记失败，请核对任务列表")
		return
	}
	s.watch(p, j, false)
	core.JSON(w, 202, j.Job)
}
func (s *service) action(w http.ResponseWriter, r *http.Request) {
	var a Action
	if !core.Read(w, r, &a) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, p, act := r.Context(), r.PathValue("project_id"), r.PathValue("action")
	var j record
	if s.st.Get(ctx, p, kind, r.PathValue("id"), &j) != nil {
		core.Error(w, 404, "NOT_FOUND", "任务不存在")
		return
	}
	if s.reason != "" || j.Plan.Site != digest(s.g.site) || j.Plan.sealed() != j.Plan.Digest || a.Revision != j.Revision || a.Digest != j.Digest {
		core.Error(w, 409, "STALE", "计划、授权或状态已变化，请刷新")
		return
	}
	if act == "benchmark" {
		if j.Plan.Cascade != nil || j.Plan.Snapshot != nil || j.Plan.Hive || j.Plan.Config.Algorithm != "rank_lr" || !slices.Contains([]string{"trained", "approved", "predicted", "published", "delivered"}, j.State) || j.Plan.Worker != s.g.code {
			core.Error(w, 409, "BENCHMARK", "请从已训练的多路 LR 精排提交容量验收")
			return
		}
		if s.active != "" {
			core.Error(w, 409, "BUSY", "请等待正在运行的集群作业结束")
			return
		}
		input, err := data.InspectSpark(ctx, s.st, p, j.Plan.Config.FeatureVersion, s.movie)
		if err != nil || input.Digest != j.Plan.Input || input.Version.Signature != j.Plan.Signature {
			core.Error(w, 409, "INPUT", "原特征版本或公开输入已变化，无法直接进行容量测试")
			return
		}
		d, err := data.Load(ctx, s.st, p, j.Plan.Config.FeatureVersion)
		if err != nil {
			core.Error(w, 422, "FEATURES", "原特征版本不可用")
			return
		}
		if err := trainer.ValidateSparkBenchmark(ctx, j.Plan.Config, d); err != nil {
			core.Error(w, 422, "BENCHMARK", err.Error())
			return
		}
		s.create(w, ctx, p, j.Plan, true, "")
		return
	}
	if _, ok := s.g.resolve(j.Plan.Worker); !ok && act != "cancel" && act != "reject" && !(act == "retry" && j.State == "unknown") {
		core.Error(w, 409, "WORKER", "执行器已升级，请使用原工作台版本核对原任务")
		return
	}
	if j.Plan.Snapshot != nil && act == "retry" && !s.verifySnapshot(p, j.Plan) {
		core.Error(w, 409, "SNAPSHOT", "集群快照登记已改变")
		return
	}
	if j.Plan.Hive && j.Plan.Snapshot == nil && act != "cancel" && act != "reject" && !(act == "retry" && j.State == "unknown") {
		in, err := data.InspectHive(ctx, s.st, p, j.Plan.Config.FeatureVersion)
		if err != nil || in.Digest != j.Plan.Input {
			core.Error(w, 409, "INPUT", "Hive 授权或已封存的输入已变化，请检查来源")
			return
		}
	}
	if j.Plan.Cascade != nil && (act == "predict" || act == "retry" && j.State != "unknown" && j.isNodePhase()) && s.authorizeModels(ctx, p, j.Plan) != nil {
		core.Error(w, 409, "GPU", "混合编排 GPU 执行域或来源授权已变化")
		return
	}
	if err := j.apply(act, a); err != nil {
		core.Error(w, 409, "STATE", err.Error())
		return
	}
	if j.active() && s.active != "" && s.active != j.ID {
		core.Error(w, 409, "BUSY", "请等待正在运行的集群作业结束")
		return
	}
	if s.st.Put(ctx, p, kind, j.ID, j) != nil {
		core.Error(w, 503, "SAVE", "无法核实操作结果")
		return
	}
	if j.active() && s.active == "" {
		s.watch(p, j, j.State == "unknown")
	}
	core.JSON(w, 200, s.visible(ctx, p, j.Job))
}

// Package spark 将 v2 管理操作绑定到受信的课程 Spark 配置、独立尝试账本和人工发布状态。
package spark

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"readyrec/internal/fault"
	"readyrec/internal/sink"
	"readyrec/internal/store"
	"readyrec/internal/warehouse"
)

type fields = map[string]any

// Service 只管理当前账本。控制请求串行，长任务在事务外执行，关闭时保留远端尝试供重启接管。
type Service struct {
	subjectKey func(string) string
	db         *store.Store
	profile    Profile
	sinks      *sink.Registry
	now        func() time.Time
	coord      *warehouse.Coordinator
	binding    string
	evidence   map[string]string
	catalog    string
	until      time.Time
	mu         sync.Mutex
	live       control
	ctx        context.Context
	stop       context.CancelFunc
	workers    sync.WaitGroup
	previewing bool
}

// SinkID 是受信任务的默认交付目标，Hive 子目标单独展示。
func (s *Service) SinkID() string { return s.profile.SinkID }

func encode(v any) string    { b, _ := json.Marshal(v); return string(b) }
func hash(v any) string      { return fmt.Sprintf("%x", sha256.Sum256([]byte(encode(v)))) }
func decode(b []byte) fields { var m fields; _ = json.Unmarshal(b, &m); return m }
func text(v any) string      { s, _ := v.(string); return s }
func denied() error {
	return fault.New(403, "FORBIDDEN", "请检查当前授权、主体范围和模型审批。")
}
func stale() error {
	return fault.New(409, "STALE_GENERATION", "工作区状态已更新，请刷新后重试。")
}
func busy() error { return fault.New(409, "BUSY", "已有作业运行中，请等待对账完成。") }
func invalid() error {
	return fault.New(422, "INVALID_SPARK_TASK", "请使用部署方登记的批次、模型计划和交付目标。")
}
func stateError() error {
	return fault.New(409, "INVALID_STATE", "请确认上游已封存且审批有效。")
}

// New 加载固定配置并接管本工作区的未决操作。db 由调用方持有。
func New(ctx context.Context, db *store.Store, config, profile string, sinks *sink.Registry, now func() time.Time, subjectKey func(string) string) (*Service, error) {
	if subjectKey == nil {
		return nil, invalid()
	}
	cfg, p, err := loadProfile(config, profile)
	if err != nil {
		return nil, err
	}
	commands, err := warehouse.OpenCommands(config)
	if err != nil || hash(commands.Config) != hash(cfg) {
		return nil, invalid()
	}
	commands.Ledger = db.Dir
	if now == nil {
		now = time.Now
	}
	c := &warehouse.Coordinator{Store: db, Config: cfg, Gateway: commands, Now: now}
	s := &Service{db: db, profile: p, sinks: sinks, coord: c, now: now, until: cfg.Expires, subjectKey: subjectKey}
	input, err := warehouse.ReadObject(filepath.Join(cfg.Root, p.InputRef))
	if err != nil {
		return nil, err
	}
	cat, _ := input["catalog"].(fields)
	s.catalog = text(cat["sha256"])
	if len(s.catalog) != 64 {
		return nil, invalid()
	}
	var prepared struct {
		Source struct {
			Until time.Time `json:"valid_until"`
		} `json:"source"`
	}
	if json.Unmarshal(p.Prepare, &prepared) != nil {
		return nil, invalid()
	}
	if prepared.Source.Until.Before(s.until) {
		s.until = prepared.Source.Until
	}
	s.evidence, err = s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	s.binding = hash([]any{cfg, p, p.Purpose, s.evidence})
	s.ctx, s.stop = context.WithCancel(context.Background())
	if err = s.restore(ctx); err != nil {
		s.stop()
		return nil, err
	}
	return s, nil
}

// 快照包括全部固定元数据。跨批次替换同名文件不能改变本进程允许提交的内容。
func (s *Service) snapshot(ctx context.Context) (map[string]string, error) {
	cfg, p := s.coord.Config, s.profile
	refs := map[string]string{"grant": cfg.Grant, "feature": cfg.Feature, "scope": cfg.FullScope,
		"budget": p.BudgetRef, "plan": p.PlanRef, "input": p.InputRef}
	digests := make(map[string]string, len(refs))
	for name, ref := range refs {
		d, err := warehouse.MetadataDigest(ctx, filepath.Join(cfg.Root, ref))
		if err != nil {
			return nil, err
		}
		digests[name+"_digest"] = d
	}
	return digests, nil
}

func (s *Service) current(ctx context.Context) bool {
	if !s.until.After(s.now()) {
		return false
	}
	refs, err := s.snapshot(ctx)
	return err == nil && hash(refs) == hash(s.evidence)
}

// Close 停止本地轮询。不会把无法确认终态的远端尝试当作已取消。
func (s *Service) Close() { s.mu.Lock(); s.stop(); s.mu.Unlock(); s.workers.Wait() }

// Do 由 HTTP 层完成鉴权及契约校验。未登记的操作不回退到本机执行器。
func (s *Service) Do(ctx context.Context, op, id, actor, key string, body json.RawMessage) (any, error) {
	if actor == "" {
		return nil, denied()
	}
	if op == "previewHive" {
		return s.previewHive(ctx, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, busy()
	}
	switch op {
	case "workspace":
		return s.workspace(ctx)
	case "reviewModel", "changeLive":
		return s.change(ctx, op, id, actor, body)
	case "changeBlocks":
		return s.changeBlocks(ctx, actor, body)
	case "preview":
		var q struct {
			ID      string `json:"build_id"`
			Scene   string `json:"scene"`
			Subject string `json:"subject_id"`
			K       int    `json:"top_k"`
		}
		if json.Unmarshal(body, &q) != nil || q.Scene != "home" {
			return nil, invalid()
		}
		if (q.ID != s.live.Active || s.live.Active != s.live.Catalog) && q.ID != s.candidate(ctx) {
			return nil, stateError()
		}
		b, err := s.ready(ctx, q.ID, "build")
		if err != nil {
			return nil, err
		}
		if q.K < 1 || q.K > b.strategy().TopK {
			return nil, invalid()
		}
		result, err := s.coord.Preview(ctx, b.Attempt, q.Subject, q.K)
		if err != nil {
			return nil, denied()
		}
		return result, nil
	}
	kind := ""
	for _, k := range []string{"Dataset", "Model", "Build", "Delivery"} {
		if strings.HasSuffix(op, k) {
			kind = strings.ToLower(k)
		}
	}
	if kind == "" {
		return nil, invalid()
	}
	if strings.HasPrefix(op, "create") {
		return s.create(ctx, kind, actor, key, body)
	}
	j, err := s.read(ctx, id)
	if err != nil || j.Kind != kind {
		return nil, fault.New(404, "NOT_FOUND", "找不到该任务。")
	}
	if strings.HasPrefix(op, "cancel") && j.Status == "running" {
		err = s.db.Write(ctx, func(tx *sql.Conn) error {
			_, err := tx.ExecContext(ctx, "UPDATE spark_api_jobs SET cancel=1 WHERE id=? AND status='running'", id)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return j.response(), nil
}

type job struct {
	Strategy                              *warehouse.Strategy
	ID, Kind, Status, Stage               string
	Attempt, Actor, Binding               string
	Progress                              int
	Dataset, Model, Approval              string
	Feature, Digest, Fingerprint, Catalog string
	Counts                                map[string]int64
	Source                                json.RawMessage
	Recipe, Envelope                      json.RawMessage
	Failure                               string
	Spec                                  sink.Spec
	SinkHash, Receipt                     string
	Rows                                  int
	Retired                               bool
}

func (s *Service) ready(ctx context.Context, id, kind string) (job, error) {
	if s.live.Frozen {
		return job{}, stateError()
	}
	j, err := s.read(ctx, id)
	if err != nil || j.Kind != kind || j.Status != "ready" || j.Retired || !s.current(ctx) {
		return job{}, stateError()
	}
	if kind == "build" {
		m, err := s.read(ctx, j.Model)
		if err != nil || m.Kind != "model" || m.Status != "ready" || m.Approval != "approved" || m.Dataset != j.Dataset || m.strategy() != j.strategy() {
			return job{}, stateError()
		}
	}
	return j, nil
}
func (s *Service) create(ctx context.Context, kind, actor, key string, b json.RawMessage) (any, error) {
	if key == "" || len(key) > 128 || !s.current(ctx) {
		return nil, invalid()
	}
	m := decode(b)
	if m == nil {
		return nil, invalid()
	}
	digest := hash(m)
	var ref, old string
	err := s.db.Read.QueryRowContext(ctx, "SELECT job_id,digest FROM spark_api_keys WHERE actor=? AND kind=? AND token=?", actor, kind, key).Scan(&ref, &old)
	if err == nil {
		if digest != old {
			return nil, fault.New(409, "IDEMPOTENCY_CONFLICT", "该幂等键已用于其他请求。")
		}
		j, err := s.read(ctx, ref)
		if err != nil {
			return nil, fault.New(409, "IDEMPOTENCY_CONFLICT", "该幂等键已绑定其他部署，请使用新键。")
		}
		return j.response(), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if s.live.Frozen {
		return nil, denied()
	}
	if s.pending(ctx) || s.live.Pending != nil || s.previewing {
		return nil, busy()
	}
	phase := map[string]string{"dataset": "prepare", "model": "fit", "build": "predict", "delivery": "staging"}[kind]
	uid := store.ID("rr")
	j := job{ID: store.ID(kind), Kind: kind, Status: "running", Stage: phase, Actor: actor, Attempt: uid + "_" + phase, Binding: s.binding}
	p := s.profile
	recipe := fields{"owner_id": j.ID, "attempt_id": j.Attempt, "phase": phase, "output_ref": "out_" + uid + "_" + phase, "budget_ref": p.BudgetRef, "plan_ref": p.PlanRef, "bucket_count": p.Buckets}
	switch kind {
	case "dataset":
		if hash(m) != hash(decode(p.Prepare)) {
			return nil, invalid()
		}
		recipe["input_ref"] = p.InputRef
		j.Source = json.RawMessage(encode(m["source"]))
	case "model":
		plan, _ := m["plan"].(fields)
		j.Dataset = text(plan["dataset_id"])
		strategy, err := p.fitStrategy(plan, j.Dataset, m["evaluation_k"])
		if err != nil || m["kind"] != "production" || m["training_cutoff"] != p.At || m["baseline_id"] != nil {
			return nil, invalid()
		}
		j.Strategy = &strategy
		d, err := s.ready(ctx, j.Dataset, "dataset")
		if err != nil {
			return nil, err
		}
		recipe["dataset_attempt"] = d.Attempt
		j.Approval = "pending"
	case "build":
		j.Dataset, j.Model = text(m["dataset_id"]), text(m["model_id"])
		if m["as_of"] != p.At || encode(m["scenes"]) != `["home"]` {
			return nil, invalid()
		}
		d, err := s.ready(ctx, j.Dataset, "dataset")
		if err != nil {
			return nil, err
		}
		fit, err := s.ready(ctx, j.Model, "model")
		if err != nil || fit.Approval != "approved" || fit.Dataset != d.ID {
			return nil, stateError()
		}
		if m["top_k"] != float64(fit.strategy().TopK) {
			return nil, invalid()
		}
		j.Strategy = fit.Strategy
		recipe["dataset_attempt"], recipe["model_attempt"] = d.Attempt, fit.Attempt
		j.Catalog = s.catalog
	case "delivery":
		if json.Unmarshal(b, &j.Spec) != nil {
			return nil, invalid()
		}
		if err := s.bindDelivery(ctx, &j); err != nil {
			return nil, err
		}
		recipe = nil
	}
	j.Recipe = json.RawMessage(encode(recipe))
	if kind == "delivery" {
		if prior, err := s.read(ctx, j.ID); err == nil {
			if !slices.Contains([]string{"committed", "failed"}, prior.Status) || prior.SinkHash != j.SinkHash {
				return nil, stateError()
			}
			if prior.Status == "committed" {
				j = prior
			}
		}
	}
	err = s.db.Write(ctx, func(tx *sql.Conn) error {
		if err := upsert(ctx, tx, j); err != nil {
			return err
		}
		if err := store.LinkSpark(ctx, tx, j.Kind, j.ID, j.Dataset, j.Model, j.Spec.Build); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO spark_api_keys(actor,kind,token,digest,job_id) VALUES(?,?,?,?,?)", actor, kind, key, digest, j.ID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if j.Status != "committed" {
		s.start(j)
	}
	return j.response(), nil
}

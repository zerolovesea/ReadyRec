// Package batch 组织课程批处理。计算与文件校验都在写事务之外，只有 app 可以封存和审批。
package batch

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"readyrec/internal/dataset/history"
	"readyrec/internal/engine/course"
	"readyrec/internal/fault"
	"readyrec/internal/jobs"
	"readyrec/internal/source/local"
	"readyrec/internal/store"
	"readyrec/internal/store/batchdb"
	"readyrec/internal/store/parts"
)

// Service 复用公共控制库、单槽、时钟与撤回键映射。配置由部署方提供。
type Service struct {
	Store      *store.Store
	Slot       *jobs.Slot
	Now        func() time.Time
	ConfigPath string
	SubjectKey func(string) string
}

type predict struct {
	Model   string    `json:"model_id"`
	Dataset string    `json:"dataset_id"`
	At      time.Time `json:"as_of"`
	Scenes  []string  `json:"scenes"`
	K       int       `json:"top_k"`
}

type task struct {
	batchdb.Row
	p      history.Prepare
	source local.Batch
	fit    course.Fit
	pred   predict
	files  []*parts.Manifest
}

func encode(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func hash(values ...any) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(encode(values)))) }

var hints = map[string]string{
	"INVALID_STATE":            "请检查任务状态、模型审批、授权及有效期。",
	"MODEL_UNAVAILABLE":        "本机仅安装 Go 课程基线，请检查三阶段引擎和模型版本。",
	"MODEL_SIGNATURE_MISMATCH": "特征、训练配置或授权范围不同，请重新训练。",
	"HISTORY_UNPROVEN":         "请登记完整历史和水位。演示或快照不能批准生产模型。",
	"SOURCE_NOT_REGISTERED":    "请核对受信批次、授权场景、角色映射和预算。",
	"MISSING_PART":             "请检查批次文件是否齐全、可读。",
	"INVALID_ARTIFACT":         "文件数、摘要或签名异常，请从已核实的输入重建。",
	"SCENE_SET_MISMATCH":       "请提交已授权且与模型一致的完整场景集合。",
	"BUDGET_EXCEEDED":          "请检查批次、分桶数和分片大小是否超过本机预算。",
	"IDENTITY_OVERLAP":         "请核对归属有效期和修订号，解决冲突后重试。",
	"INVALID_GRAIN":            "请核对关系主键、去重键和分组列。",
	"UNKNOWN_COLUMN":           "请检查文件表头和已登记投影。",
	"STALE_GENERATION":         "工作区代次已变化，请刷新后复核。",
	"IDEMPOTENCY_CONFLICT":     "该键已用于另一份请求，请更换幂等键。",
	"BUSY":                     "已有作业在运行，请稍后重试。",
	"EXPIRED":                  "请重新采集有效批次。",
	"INVALID_ROW":              "请检查投影列、编号及带时区时间。",
	"MISSING_BINDING":          "号码任务必须登记含修订历史的归属表。",
	"INVALID_SPLIT":            "请按训练、验证、测试和完整水位顺序设置时间。",
	"INVALID_CUTOFF":           "实验截止须等于训练窗终点，生产截止须等于批次时点。",
	"SUBJECT_REVOKED":          "请按最新授权重新采集主体、画像及历史。",
}

func problem(code string) error {
	status := 422
	if slices.Contains([]string{"BUSY", "STALE_GENERATION", "IDEMPOTENCY_CONFLICT", "INVALID_STATE"}, code) {
		status = 409
	}
	if code == "NOT_FOUND" {
		status = 404
	}
	if code == "SUBJECT_REVOKED" {
		status = 403
	}
	msg := hints[code]
	if msg == "" {
		msg = "请核对批处理配置、数据版本和资源状态。"
	}
	return fault.New(status, code, msg)
}

func classify(err error) error {
	var app *fault.Error
	if errors.As(err, &app) {
		return app
	}
	if errors.Is(err, sql.ErrNoRows) {
		return problem("NOT_FOUND")
	}
	code := err.Error()
	if len(code) > 0 && len(code) < 48 && strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_") == "" {
		return problem(code)
	}
	return fault.New(503, "BATCH_FAILED", "本机控制库或批次文件暂不可用，请检查存储后重试。")
}

// Do 接收鉴权与 Schema 校验后的操作。请求上下文只覆盖受理阶段。
func (s *Service) Do(ctx context.Context, op, id, actor, key string, body json.RawMessage) (any, error) {
	if actor == "" {
		return nil, fault.New(403, "FORBIDDEN", "需要管理权限。")
	}
	if op == "reviewModel" {
		return s.review(ctx, id, actor, body)
	}
	if op == "preview" {
		return s.preview(ctx, body)
	}
	kind := ""
	for _, name := range []string{"Dataset", "Model", "Build"} {
		if strings.HasSuffix(op, name) {
			kind = strings.ToLower(name)
		}
	}
	if kind == "" {
		return nil, problem("NOT_FOUND")
	}
	switch {
	case strings.HasPrefix(op, "create"):
		if key == "" || len(key) > 128 {
			return nil, problem("INVALID_KEY")
		}
		return s.accept(ctx, kind, actor, key, body)
	case strings.HasPrefix(op, "cancel"):
		row, err := batchdb.Read(ctx, s.Store.Read, kind, id, false)
		if err != nil {
			return nil, classify(err)
		}
		if row.Status == "running" {
			s.Slot.Cancel(id)
		}
	case !strings.HasPrefix(op, "read"):
		return nil, problem("NOT_FOUND")
	}
	return s.read(ctx, kind, id)
}

func (s *Service) read(ctx context.Context, kind, id string) (any, error) {
	j, err := batchdb.Read(ctx, s.Store.Read, kind, id, false)
	if err != nil {
		return nil, classify(err)
	}
	out := map[string]any{kind + "_id": id, "status": j.Status, "stage": j.Stage, "progress": j.Progress}
	if j.Status == "failed" {
		if kind == "model" {
			out["error"] = problem(j.Failure)
		} else {
			out["error"] = json.RawMessage(j.Failure)
		}
	}
	if j.Status != "ready" {
		return out, nil
	}
	switch kind {
	case "dataset":
		var p history.Prepare
		if json.Unmarshal([]byte(j.Spec), &p) != nil {
			return nil, problem("INVALID_ARTIFACT")
		}
		out["source"] = p.Source
		out["counts"] = json.RawMessage(j.Report)
		out["issues"] = []string{}
		if p.Source.Evidence != "historical" {
			out["issues"] = []string{"HISTORY_UNPROVEN"}
		}
	case "model":
		out["kind"], out["approval"], out["dataset_id"] = j.Mode, j.Approval, j.Data
		out["training_cutoff"], out["training_digest"] = time.UnixMicro(j.At).UTC(), j.Training
		out["report"] = json.RawMessage(j.Report)
		if j.Baseline != "" {
			out["baseline_id"] = j.Baseline
		}
	case "build":
		out["model_id"], out["dataset_id"] = j.Model, j.Data
		out["coverage"], out["catalog_digest"], out["catalog_complete"] = json.RawMessage(j.Report), j.Catalog, j.Complete
		return out, nil
	}
	out["digest"], out["feature_digest"] = j.Digest, j.Feature
	return out, nil
}

func (s *Service) accept(ctx context.Context, kind, actor, key string, body json.RawMessage) (any, error) {
	t := &task{Row: batchdb.Row{Kind: kind, ID: store.ID(kind), Attempt: store.ID("attempt"), Actor: actor, Key: key, Created: s.Now().UnixMicro()}}
	var spec any
	switch kind {
	case "dataset":
		spec = &t.p
	case "model":
		t.fit.K = 20
		spec = &t.fit
	case "build":
		spec = &t.pred
	}
	if err := json.Unmarshal(body, spec); err != nil {
		return nil, problem("INVALID_ROW")
	}
	slices.Sort(t.pred.Scenes)
	t.Spec = encode(spec)
	t.Hash = hash(kind, t.Spec)
	replay := func() (any, bool, error) {
		id, digest, err := batchdb.Replay(ctx, s.Store.Read, kind, actor, key)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		if err != nil {
			return nil, true, classify(err)
		}
		if digest != t.Hash {
			return nil, true, problem("IDEMPOTENCY_CONFLICT")
		}
		v, err := s.read(ctx, kind, id)
		return v, true, err
	}
	if v, ok, err := replay(); ok {
		return v, err
	}
	if err := s.bind(ctx, t); err != nil {
		return nil, classify(err)
	}
	start, ok := s.Slot.Reserve(t.ID)
	if !ok {
		if v, exists, err := replay(); exists {
			return v, err
		}
		return nil, problem("BUSY")
	}
	err := s.Store.Write(ctx, func(c *sql.Conn) error {
		if err := t.check(ctx, c, s.Now().UnixMicro()); err != nil {
			return err
		}
		return batchdb.Register(ctx, c, t.Row)
	})
	if err != nil {
		start(nil)
		if v, exists, err := replay(); exists {
			return v, err
		}
		return nil, classify(err)
	}
	start(func(ctx context.Context) { s.run(ctx, t) })
	return map[string]any{kind + "_id": t.ID, "status": "running", "stage": map[string]string{"dataset": "prepare", "model": "fit", "build": "predict"}[kind], "progress": 0}, nil
}

func (t *task) check(ctx context.Context, c *sql.Conn, now int64) error {
	if t.p.Source.Evidence == "historical" && t.Until <= now {
		return problem("EXPIRED")
	}
	n, err := batchdb.Generation(ctx, c)
	if err != nil {
		return err
	}
	if n != t.Generation {
		return problem("STALE_GENERATION")
	}
	for _, dep := range [][2]string{{"dataset", t.Data}, {"model", t.Model}, {"model", t.Baseline}} {
		if dep[1] == "" {
			continue
		}
		row, err := batchdb.Read(ctx, c, dep[0], dep[1], true)
		if err != nil || row.Status != "ready" || dep[1] == t.Model && row.Approval != "approved" {
			return problem("INVALID_STATE")
		}
	}
	return nil
}

func (s *Service) run(ctx context.Context, t *task) {
	var err error
	switch t.Kind {
	case "dataset":
		err = s.prepare(ctx, t)
	case "model":
		err = s.train(ctx, t)
	case "build":
		err = s.predict(ctx, t)
	}
	if err == nil {
		for _, m := range t.files {
			if err = m.Finish(ctx); err != nil {
				break
			}
			t.Digest = hash(t.Hash, t.Digest, m.Digest)
		}
	}
	if err == nil {
		// 文件读取和计算可能跨越授权变化，写锁外重新核实受信登记。
		var current local.Batch
		current, err = local.Lookup(ctx, s.ConfigPath, t.p)
		if err == nil && hash(current) != hash(t.source) {
			err = problem("SOURCE_NOT_REGISTERED")
		}
	}
	if err == nil {
		t.Status = "ready"
		err = s.Store.Write(ctx, func(c *sql.Conn) error {
			now := s.Now().UnixMicro()
			if err := t.check(ctx, c, now); err != nil {
				return err
			}
			for _, m := range t.files {
				if err := m.Seal(ctx, c, t.Kind, t.ID, t.Hash, now); err != nil {
					return err
				}
			}
			return batchdb.Finish(ctx, c, t.Row, now)
		})
	}
	if err == nil {
		return
	}
	t.Status = "failed"
	safe := classify(err)
	t.Failure = encode(safe)
	if t.Kind == "model" {
		t.Failure = safe.Error()
	}
	if ctx.Err() != nil {
		t.Status = "cancelled"
		t.Failure = ""
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.Store.Write(cleanup, func(c *sql.Conn) error { return batchdb.Finish(cleanup, c, t.Row, s.Now().UnixMicro()) }); err != nil {
		slog.Error("批次终态待核实", "attempt", t.Attempt, "code", "FINALIZE_FAILED")
		return
	}
	if err := os.RemoveAll(filepath.Join(s.Store.Dir, "parts", t.Attempt)); err != nil {
		slog.Warn("暂存清理失败", "attempt", t.Attempt)
	}
	slog.Warn("批次未封存", "attempt", t.Attempt, "stage", t.Kind, "code", safe.Error())
}

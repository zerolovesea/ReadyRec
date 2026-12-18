// Package app 在事务外组织数据处理，在短事务中确认授权、幂等、发布资格与代次。
package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"readyrec/internal/app/batch"
	"readyrec/internal/app/spark"
	"readyrec/internal/dataset"
	"readyrec/internal/fault"
	"readyrec/internal/jobs"
	"readyrec/internal/model"
	"readyrec/internal/sink"
	"readyrec/internal/source"
	"readyrec/internal/store"
)

type fields = map[string]any

// Config 是受信的部署授权。反馈、主体交付均需显式启用。
type Config struct {
	Protocol       int
	Now            func() time.Time
	FeedbackScenes []string
	SubjectExport  bool
	BatchConfig    string
	SparkConfig    string
	SparkProfile   string
	Trainer        *model.Python
	Sources        *source.Registry
	Sinks          *sink.Registry
}

// Service 拥有应用作业与只读版本缓存，调用方持有控制库所有权。
type Service struct {
	Config
	db        *store.Store
	slot      jobs.Slot
	batch     *batch.Service
	spark     *spark.Service
	key       []byte
	cipher    cipher.AEAD
	accept    sync.Mutex
	export    sync.Mutex
	cache     indexCache
	lookingUp sync.Map
}

// Request 的 Actor 只由认证层填写。Body 是按操作校验并规范化的 JSON。
type Request struct {
	Op, ID, Actor, Key string
	Body               json.RawMessage
}

// New 绑定协议、加载域密钥并接管中断任务。每个目录只能在一个协议下使用。
func New(ctx context.Context, db *store.Store, c Config) (*Service, error) {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Protocol == 0 {
		c.Protocol = 1
	}
	if c.Protocol != 1 && c.Protocol != 2 {
		return nil, errors.New("invalid protocol")
	}
	remote := c.SparkConfig != "" || c.SparkProfile != ""
	if remote && (c.Protocol != 2 || c.SparkConfig == "" || c.SparkProfile == "" || c.BatchConfig != "") {
		return nil, errors.New("spark requires protocol 2 and both spark configuration files")
	}
	var mismatch int
	if err := db.Read.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM datasets WHERE protocol<>? OR ?)
 OR EXISTS(SELECT 1 FROM attempts WHERE (engine='spark')<>?)
 OR EXISTS(SELECT 1 FROM spark_api_jobs WHERE NOT ?)`, c.Protocol, remote, remote, remote).Scan(&mismatch); err != nil {
		return nil, err
	}
	if mismatch != 0 {
		return nil, errors.New("workspace protocol mismatch")
	}
	marker := filepath.Join(db.Dir, "protocol")
	if err := ensureSecret(marker, []byte{byte(c.Protocol)}); err != nil {
		return nil, err
	}
	bound, err := os.ReadFile(marker)
	if err != nil || len(bound) != 1 || bound[0] != byte(c.Protocol) {
		return nil, errors.New("workspace protocol mismatch")
	}
	if c.Protocol == 2 {
		engine := "go"
		if remote {
			engine = "spark"
		}
		path := filepath.Join(db.Dir, "engine")
		if err = ensureSecret(path, []byte(engine)); err != nil {
			return nil, err
		}
		if value, err := os.ReadFile(path); err != nil || string(value) != engine {
			return nil, errors.New("workspace engine mismatch")
		}
	}
	path := filepath.Join(db.Dir, "domain.key")
	if _, err = os.Stat(path); os.IsNotExist(err) {
		var used bool
		if err = db.Read.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM blocks WHERE scope='subject') OR EXISTS(SELECT 1 FROM dataset_rows WHERE role<>'catalog') OR EXISTS(SELECT 1 FROM datasets WHERE protocol=2)").Scan(&used); err != nil {
			return nil, err
		}
		if used {
			return nil, errors.New("missing workspace key")
		}
		key := make([]byte, 32)
		rand.Read(key)
		if err = ensureSecret(path, key); err != nil {
			return nil, err
		}
	}
	key, err := os.ReadFile(path)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid domain key")
	}
	s := &Service{Config: c, db: db, key: key}
	if remote {
		s.spark, err = spark.New(ctx, db, c.SparkConfig, c.SparkProfile, c.Sinks, c.Now, s.subjectKey)
		if err != nil {
			return nil, err
		}
		return s, nil
	}
	aesKey := sha256.Sum256(append([]byte("id-export:"), key...))
	block, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	s.cipher = aead
	s.batch = &batch.Service{Store: db, Slot: &s.slot, Now: c.Now, ConfigPath: c.BatchConfig, SubjectKey: s.subjectKey}
	if err = db.RecoverLocal(ctx, c.Now()); err != nil {
		return nil, err
	}
	if c.Protocol == 1 {
		if err = s.reconcileGrants(ctx); err != nil {
			return nil, err
		}
	}
	if err = s.cleanup(ctx); err != nil {
		return nil, err
	}
	if err = s.reconcile(ctx); err != nil {
		return nil, err
	}
	return s, nil
}
func ensureSecret(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// Close 停止接单并等待本机计算退出。
func (s *Service) Close() {
	if s.spark != nil {
		s.spark.Close()
		return
	}
	s.slot.Stop()
}

func (s *Service) hash(kind, id string) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(kind + "\x00" + id))
	return hex.EncodeToString(mac.Sum(nil))
}
func (s *Service) subjectKey(id string) string { return s.hash("subject", id) }
func digest(b []byte) string                   { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func micros(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMicro()
}
func invalid(code, msg string) error { return fault.New(422, code, msg) }
func conflict() error {
	return fault.New(409, "STALE_GENERATION", "版本或资格已变化，请刷新后重新核对")
}
func busy() error   { return fault.New(409, "BUSY", "已有任务运行，请稍后重试") }
func denied() error { return fault.New(403, "FORBIDDEN", "当前授权不包含此操作或数据") }
func unavailable() error {
	return fault.New(503, "UNAVAILABLE", "当前不可用，请暂时隐藏推荐位")
}

// PublicError 消除内部 SQL、源地址及文件异常，保留可定位的输入错误。
func PublicError(err error) *fault.Error {
	var f *fault.Error
	if errors.As(err, &f) {
		return f
	}
	var d *dataset.Error
	if errors.As(err, &d) {
		status := 422
		if d.Code == "UNAVAILABLE" {
			status = 503
		}
		if d.Code == "BUDGET_EXCEEDED" {
			status = 413
		}
		return &fault.Error{Status: status, Code: d.Code, Message: d.Message, Issues: d.Issues, IssueCount: d.IssueCount}
	}
	status, code, msg := 500, "INTERNAL_ERROR", "处理失败，请按追踪号检查服务状态"
	switch {
	case errors.Is(err, sql.ErrNoRows):
		status, code, msg = 404, "NOT_FOUND", "资源不存在或已过期"
	case errors.Is(err, store.ErrConflict):
		status, code, msg = 409, "CONFLICT", "任务状态已改变，请刷新确认"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		status, code, msg = 503, "INTERRUPTED", "操作已取消或超时，请检查任务状态"
	}
	return &fault.Error{Status: status, Code: code, Message: msg, Issues: []any{}}
}

// Do 执行已通过协议校验的操作，部署协议限定可见路由。
func (s *Service) Do(ctx context.Context, r Request) (any, error) {
	if s.spark != nil {
		if r.Actor != "admin" || (r.Op == "createDelivery" || r.Op == "previewHive") && (!s.SubjectExport || !s.spark.DeliveryAllowed()) {
			return nil, denied()
		}
		switch r.Op {
		case "listModels", "listSources", "listSinks":
			return s.discover(ctx, r)
		default:
			return s.spark.Do(ctx, r.Op, r.ID, r.Actor, r.Key, r.Body)
		}
	}
	switch r.Op {
	case "previewHive":
		return nil, denied()
	case "getWorkspace", "workspace":
		return s.workspace(ctx)
	case "listModels", "listSources", "listSinks":
		return s.discover(ctx, r)
	case "changeLive", "setBlocked", "changeBlocks":
		return s.change(ctx, r)
	case "createDelivery":
		return s.delivery(ctx, r)
	case "getDelivery", "readDelivery":
		if err := s.lookupUnknown(ctx, r.ID); err != nil {
			return nil, err
		}
		return store.ReadJob(ctx, s.db.Read, "delivery", r.ID)
	}
	if s.Protocol == 2 {
		return s.batch.Do(ctx, r.Op, r.ID, r.Actor, r.Key, r.Body)
	}
	switch r.Op {
	case "pushTable":
		return s.Upload(ctx, r.Actor, r.Key, "table", "json", r.Body)
	case "prepareDataset":
		return s.prepare(ctx, r)
	case "createBuild":
		return s.build(ctx, r)
	case "getDataset":
		return store.ReadJob(ctx, s.db.Read, "dataset", r.ID)
	case "getBuild":
		return store.ReadJob(ctx, s.db.Read, "build", r.ID)
	case "cancelDataset", "cancelBuild":
		return s.cancel(ctx, r)
	case "previewBuild", "recommend":
		return s.resolve(ctx, r)
	case "ingestFeedback":
		return s.ingest(ctx, r)
	}
	return nil, denied()
}

// Maintain 定期删除超期原件及决策。外部程序退出前应取消 ctx。
func (s *Service) Maintain(ctx context.Context) {
	if s.spark != nil {
		<-ctx.Done()
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.reconcileUnknown(ctx); err != nil {
				slog.Warn("交付对账中断", "code", PublicError(err).Code)
			}
			if err := s.cleanup(ctx); err != nil {
				slog.Warn("清理失败", "code", PublicError(err).Code)
			}
		}
	}
}
func (s *Service) cleanup(ctx context.Context) error {
	return s.db.Prune(ctx, s.Now())
}

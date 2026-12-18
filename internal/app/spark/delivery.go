package spark

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"readyrec/internal/app/handoff"
	"readyrec/internal/fault"
	"readyrec/internal/sink"
)

var deliveryID = regexp.MustCompile("^delivery_[a-f0-9]{64}$")

func (s *Service) bindDelivery(ctx context.Context, j *job) error {
	spec := j.Spec
	if spec.Generation != s.live.Generation {
		return stale()
	}
	if !s.live.Enabled || spec.Build != s.live.Active || spec.By != "subject" || spec.Date != s.profile.Date || spec.Scene != "home" || spec.Mode != "append" || !s.authorizedTarget(spec.Sink) || s.sinks == nil || !s.sinks.Allowed(spec) || os.Getenv("RR_SUBJECT_EXPORT") != "true" {
		return denied()
	}
	b, err := s.ready(ctx, spec.Build, "build")
	if err != nil {
		return err
	}
	if spec.K < 1 || spec.K > b.strategy().TopK {
		return invalid()
	}
	j.SinkHash = s.sinks.ConfigHash(spec.Sink)
	if j.SinkHash == "" || s.profile.Purpose == "public_replay" && !s.sinks.ReplayTarget(spec.Sink, s.coord.Config.WorkerRoot+"/deliveries") {
		return denied()
	}
	var locked bool
	if err := s.db.Read.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM spark_api_jobs WHERE kind='delivery'
		AND status='unknown' AND json_extract(doc,'$.Spec.sink_id')=?)`, spec.Sink).Scan(&locked); err != nil {
		return err
	}
	if locked {
		return busy()
	}
	j.ID = "delivery_" + hash([]any{b.Fingerprint, b.Digest, spec})
	j.Attempt = b.Attempt
	j.Status = "pending"
	return nil
}

// handoff 在第一次提交前固化 .json。即使服务在提交后、更新状态前退出，
// 只要该记录已存在，就只允许查收。配置和原始规格必须逐项一致。
func (s *Service) recoverDelivery(j *job) error {
	if !deliveryID.MatchString(j.ID) {
		return stateError()
	}
	path := filepath.Join(s.db.Dir, "spark-deliveries", j.ID+".json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && j.Status != "committing" && j.Status != "unknown" {
		return nil
	}
	var b sink.Batch
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &b) != nil || b.ID != j.ID || b.Spec != j.Spec ||
		b.ConfigHash != j.SinkHash || len(b.Digest) != 64 || b.Rows < 0 || j.Digest != "" && (j.Digest != b.Digest || j.Rows != b.Rows) {
		return stateError()
	}
	if j.Status == "unknown" {
		return nil
	}
	j.Status, j.Rows, j.Digest, j.Failure = "unknown", b.Rows, b.Digest, "RECONCILIATION_REQUIRED"
	return s.save(*j)
}

func (s *Service) deliver(j job) {
	req := handoff.Request{Attempt: j.Attempt, Generation: j.Spec.Generation, Sink: j.Spec.Sink, Date: j.Spec.Date, Mode: j.Spec.Mode, TopK: j.Spec.K, HiveDateFormat: j.Spec.HiveDateFormat}
	if s.sinks == nil || s.sinks.ConfigHash(req.Sink) != j.SinkHash {
		return
	}
	ctx := s.ctx
	req.BeforeCommit = func(ctx context.Context, b sink.Batch) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if b.ID != j.ID || b.Spec != j.Spec || b.ConfigHash != j.SinkHash || !s.canCommit(ctx, j) {
			return handoff.ErrDenied
		}
		j.Status, j.Rows, j.Digest = "committing", b.Rows, b.Digest
		return s.save(j)
	}
	lookup := j.Status == "unknown"
	if !lookup {
		j.Status = "staging"
		if err := s.save(j); err != nil {
			return
		}
	}
	delay := 10 * time.Second
	for {
		var out handoff.Receipt
		var err error
		if lookup {
			out, err = handoff.Lookup(ctx, s.sinks, s.db.Dir, j.ID)
		} else {
			out, err = handoff.Deliver(ctx, s.coord, s.sinks, req)
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil && out.ID == j.ID && out.Generation == j.Spec.Generation && out.TopK == j.Spec.K && out.Digest == j.Digest && out.Rows == j.Rows {
			j.Status, j.Rows, j.Digest, j.Receipt, j.Failure = "committed", out.Rows, out.Digest, out.Remote, ""
			s.mu.Lock()
			if !s.canCommit(ctx, j) {
				j.Status = "invalidated"
			}
			_ = s.save(j)
			s.mu.Unlock()
			return
		}
		if err != nil && !errors.Is(err, handoff.ErrPending) && !lookup {
			j.Status, j.Failure = "failed", "DELIVERY_FAILED"
			if j.Spec.HiveDateFormat != "" && errors.Is(err, sink.ErrRejected) {
				j.Failure = "HIVE_WRITE_REJECTED"
			}
			if errors.Is(err, handoff.ErrDenied) {
				j.Status = "invalidated"
			}
			_ = s.save(j)
			return
		}
		if !lookup {
			j.Status = "committing"
			if err := s.recoverDelivery(&j); err != nil {
				return
			}
			lookup = true
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			// 未决 Hive 查收会实际提交 Spark SQL。保留目标锁，逐步降低排队压力。
			if j.Spec.HiveDateFormat != "" {
				delay = min(delay*2, 10*time.Minute)
			}
		}
	}
}

// 调用方持有工作区锁。远端提交和查询均在锁外执行。
func (s *Service) canCommit(ctx context.Context, j job) bool {
	if j.Binding != s.binding || s.live.Pending != nil || !s.live.Enabled || s.live.Active != j.Spec.Build ||
		s.live.Generation != j.Spec.Generation || os.Getenv("RR_SUBJECT_EXPORT") != "true" || !s.authorizedTarget(j.Spec.Sink) || s.sinks.ConfigHash(j.Spec.Sink) != j.SinkHash {
		return false
	}
	b, err := s.ready(ctx, j.Spec.Build, "build")
	return err == nil && b.Attempt == j.Attempt && j.Spec.K > 0 && j.Spec.K <= b.strategy().TopK
}

// previewHive 排他执行只读复查。查询期间不能阻塞停用或撤回，返回结果前再次核对代次和回执。
func (s *Service) previewHive(ctx context.Context, id string) (any, error) {
	s.mu.Lock()
	if s.ctx.Err() != nil || s.previewing || s.pending(ctx) {
		s.mu.Unlock()
		return nil, busy()
	}
	j, err := s.read(ctx, id)
	if err != nil || j.Kind != "delivery" || j.Status != "committed" || j.Spec.HiveDateFormat == "" || !s.canCommit(ctx, j) {
		s.mu.Unlock()
		return nil, denied()
	}
	s.previewing = true
	s.workers.Add(1)
	s.mu.Unlock()
	defer s.workers.Done()
	ctx, cancel := context.WithTimeout(ctx, 160*time.Second)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	preview, queryErr := handoff.PreviewHive(ctx, s.sinks, s.db.Dir, j.ID, j.Spec, j.Receipt, j.Digest, j.Rows)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.previewing = false
	if queryErr != nil || ctx.Err() != nil {
		return nil, fault.New(503, "HIVE_PREVIEW_FAILED", "查询未完成，请核对签收分区、表结构与集群权限后重试。")
	}
	current, err := s.read(ctx, id)
	if err != nil || current.Status != "committed" || current.Receipt != j.Receipt || current.Spec != j.Spec || !s.canCommit(ctx, j) {
		return nil, denied()
	}
	return preview, nil
}

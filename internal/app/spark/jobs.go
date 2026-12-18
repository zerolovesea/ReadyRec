package spark

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"readyrec/internal/fault"
	"readyrec/internal/warehouse"
)

func (s *Service) pending(ctx context.Context) bool {
	var active bool
	return s.db.Read.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM spark_api_jobs WHERE status IN ('running','pending','staging','committing'))").Scan(&active) != nil || active
}

func upsert(ctx context.Context, c *sql.Conn, j job) error {
	// 作业可能在撤回事务前取得快照，事务后才返回。终态写入必须重新判断
	// 资源资格，只有待取消的原尝试及按原号查询的未决交付能保留在途状态。
	var invalidated bool
	if err := c.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM invalidations WHERE resource=?)", j.Kind+"/"+j.ID).Scan(&invalidated); err != nil {
		return err
	}
	if invalidated {
		switch j.Status {
		case "running", "unknown":
		case "pending", "staging", "committing":
			return stateError()
		default:
			j.Status = "invalidated"
		}
	}
	_, err := c.ExecContext(ctx, `INSERT INTO spark_api_jobs(id,kind,status,doc)VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,doc=excluded.doc`, j.ID, j.Kind, j.Status, encode(j))
	return err
}
func (s *Service) save(j job) error {
	return s.db.Write(s.ctx, func(c *sql.Conn) error { return upsert(s.ctx, c, j) })
}

func (s *Service) start(j job) {
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		if j.Kind == "delivery" {
			s.deliver(j)
			return
		}
		if err := s.compute(&j); err != nil {
			if s.ctx.Err() != nil {
				return
			}
			j.Status, j.Failure = "failed", "SPARK_FAILED"
		}
		if s.ctx.Err() == nil {
			_ = s.save(j)
		}
	}()
}

func (s *Service) cancelled(j *job) bool {
	var cancel bool
	_ = s.db.Read.QueryRowContext(s.ctx, "SELECT cancel FROM spark_api_jobs WHERE id=?", j.ID).Scan(&cancel)
	return cancel
}

func (s *Service) delay() bool {
	select {
	case <-s.ctx.Done():
		return false
	case <-time.After(2 * time.Second):
		return true
	}
}

func (s *Service) compute(j *job) error {
	ctx := s.ctx
	if len(j.Envelope) == 0 {
		if s.cancelled(j) {
			j.Status = "cancelled"
			return nil
		}
		raw, err := s.compile(ctx, j)
		if err != nil {
			return err
		}
		j.Envelope = raw
		j.Progress = 10
		j.Feature = text(decode(raw)["feature_digest"])
		if err = s.save(*j); err != nil {
			return err
		}
	}
	// 取消可发生在计划编译期间。已登记的尝试必须按原标签核实终态。
	if s.cancelled(j) {
		var exists bool
		if err := s.db.Read.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM attempts WHERE attempt_id=?)", j.Attempt).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			j.Status = "cancelled"
			return nil
		}
	}
	a, err := s.coord.Submit(ctx, j.Envelope)
	if err != nil && !errors.Is(err, warehouse.ErrReconcile) {
		return err
	}
	for {
		switch a.State {
		case "succeeded":
			j.Progress = 90
			j.Stage = "verify"
			if err := s.save(*j); err != nil {
				return err
			}
			result, err := s.coord.Result(ctx, j.Attempt)
			if err != nil {
				return err
			}
			report, err := s.coord.Seal(ctx, []string{j.Attempt})
			if err != nil {
				return err
			}
			if j.Kind == "build" {
				if err := s.coord.CheckPrediction(ctx, j.Attempt, j.strategy()); err != nil {
					return err
				}
			}
			if s.cancelled(j) {
				j.Status = "cancelled"
				return nil
			}
			j.Counts, j.Fingerprint, j.Digest = result.Counts, report.Fingerprint, report.Digest
			j.Progress, j.Stage, j.Status = 100, "ready", "ready"
			return nil
		case "failed":
			return stateError()
		case "cancelled":
			j.Status = "cancelled"
			return nil
		}
		j.Progress = 25
		j.Stage = a.Phase
		if a.State == "running" {
			j.Progress = 55
		}
		if a.State == "reconciling" {
			j.Stage = "reconciling"
		}
		if err := s.save(*j); err != nil {
			return err
		}
		if !s.delay() {
			return ctx.Err()
		}
		if s.cancelled(j) {
			a, err = s.coord.Cancel(ctx, j.Attempt)
		} else {
			a, err = s.coord.Poll(ctx, j.Attempt)
		}
		if err != nil && !errors.Is(err, warehouse.ErrReconcile) {
			return err
		}
	}
}

func (j job) response() fields {
	if j.Kind == "delivery" {
		v := fields{"delivery_id": j.ID, "spec": j.Spec, "status": j.Status}
		if j.Digest != "" {
			v["digest"], v["row_count"] = j.Digest, j.Rows
		}
		if j.Receipt != "" {
			v["receipt"] = j.Receipt
		}
		if j.Failure != "" {
			v["error_code"] = j.Failure
		}
		return v
	}
	v := fields{j.Kind + "_id": j.ID, "status": j.Status, "stage": j.Stage, "progress": j.Progress}
	if j.Kind == "build" || j.Kind == "model" {
		v["strategy"] = j.strategy()
	}
	if j.Dataset != "" {
		v["dataset_id"] = j.Dataset
	}
	if j.Model != "" {
		v["model_id"] = j.Model
	}
	if j.Status == "failed" {
		v["error"] = fault.New(422, j.Failure, "请核对受信配置、授权时限和远端作业状态。")
	}
	if j.Status != "ready" {
		return v
	}
	switch j.Kind {
	case "dataset":
		v["source"], v["counts"], v["issues"] = j.Source, j.Counts, []string{}
	case "model":
		v["kind"], v["approval"], v["dataset_id"] = "production", j.Approval, j.Dataset
		v["training_cutoff"], v["training_digest"] = decode(j.Envelope)["as_of"], j.Fingerprint
		// 生产拟合没有独立评估窗口，不生成实验指标。
		v["report"], v["artifact_counts"] = fields{}, j.Counts
	case "build":
		v["model_id"], v["dataset_id"], v["catalog_digest"], v["catalog_complete"] = j.Model, j.Dataset, j.Catalog, true
		coverage := fields{"scene": "home", "rows": j.Counts["results"]}
		for _, k := range []string{"processed", "nonempty", "empty", "short", "cold"} {
			coverage[k] = j.Counts[k]
		}
		v["coverage"] = []fields{coverage}
		return v
	}
	v["digest"], v["feature_digest"] = j.Digest, j.Feature
	return v
}

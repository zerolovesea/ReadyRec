package spark

import (
	"context"
	"database/sql"
	"encoding/json"

	"readyrec/internal/store"
)

// 加载时先检查所有在途任务的归属，再恢复可能中断的人工操作。
// 已发出的交付可独立查询，未知回执既不能触发重发，也不占用计算槽。
func (s *Service) restore(ctx context.Context) error {
	var state string
	if err := s.db.Read.QueryRowContext(ctx, "SELECT doc FROM spark_api_control WHERE id=1").Scan(&state); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(state), &s.live); err != nil {
		return err
	}
	if err := s.checkRestrictions(ctx); err != nil {
		return err
	}
	if s.live.Frozen && s.live.Pending != nil {
		if err := s.finishRestrictions(ctx); err != nil {
			return err
		}
	}
	ids, err := store.Strings(ctx, s.db.Read, `SELECT id FROM spark_api_jobs WHERE status IN ('running','pending','staging','committing','unknown')`)
	if err != nil {
		return err
	}
	var work []job
	for _, id := range ids {
		j, err := s.recorded(ctx, id)
		if err != nil {
			return err
		}
		if j.Kind == "delivery" {
			if err := s.recoverDelivery(&j); err != nil {
				return err
			}
			if j.Status == "unknown" {
				// 旧目标登记不可用时，保留未决锁，等待原登记恢复后只读查询。
				if s.sinks != nil && s.sinks.ConfigHash(j.Spec.Sink) == j.SinkHash {
					work = append(work, j)
				}
				continue
			}
			if s.sinks == nil || s.sinks.ConfigHash(j.Spec.Sink) != j.SinkHash {
				return stateError()
			}
		}
		if j.Binding != s.binding {
			return stateError()
		}
		work = append(work, j)
	}
	if err := s.restoreControl(ctx); err != nil {
		return err
	}
	for _, j := range work {
		s.start(j)
	}
	return nil
}

func (s *Service) restoreControl(ctx context.Context) error {
	active := s.live
	if active.Binding == "" {
		// 没有绑定的旧指针不能自动采用后来登记的授权和时限。
		if active.Active != "" || active.Previous != "" || active.Pending != nil || active.Enabled {
			return stateError()
		}
		active.Binding, active.Date, active.Purpose = s.binding, s.profile.Date, s.profile.Purpose
		return s.put(ctx, active, nil)
	}
	if active.Binding != s.binding {
		return s.advance(ctx, active)
	}
	if active.Pending != nil {
		if err := s.commitDecision(ctx); err != nil {
			return err
		}
	}
	if s.live.Active == "" {
		if s.live.Enabled || s.live.Previous != "" || s.live.Catalog != "" {
			return stateError()
		}
		return nil
	}
	build, err := s.read(ctx, s.live.Active)
	if err != nil || build.Kind != "build" || build.Status != "ready" || build.Retired {
		return stateError()
	}
	if !s.live.EverPublished || s.live.Catalog == "" {
		return stateError()
	}
	if !s.live.Enabled {
		catalog := ""
		if s.live.Active != s.live.Catalog {
			c, err := s.read(ctx, s.live.Catalog)
			if err != nil || c.Kind != "build" || !c.Retired || s.live.Previous != "" {
				return stateError()
			}
			catalog = c.Attempt
		}
		if !s.coord.PausedAt(ctx, build.Attempt, catalog, s.live.Generation) {
			return stateError()
		}
		return nil
	}
	if s.live.Catalog != s.live.Active {
		return stateError()
	}
	// 即使服务离线期间发生撤权、审批签名损坏或过期，也不能凭旧 SQL 状态恢复消费。
	pub, err := s.coord.Published(ctx)
	if err == nil {
		if pub.Job.AttemptID != build.Attempt || pub.Generation != s.live.Generation || pub.Purpose != s.profile.Purpose ||
			pub.Manifest.Digest != build.Digest || !pub.ValidUntil.Equal(s.until) {
			return stateError()
		}
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	state := s.live
	state.Pending = &decision{"disable", build.ID, "recovery"}
	if err := s.put(ctx, state, nil); err != nil {
		return err
	}
	return s.commitDecision(ctx)
}

// 切换到同用途的新业务日时，先使旧签名指针失效，再开启空工作区。
// 两步间崩溃可用同一代次重放。禁止跨用途、同日偷换登记或倒退时间。
func (s *Service) advance(ctx context.Context, old control) error {
	if old.Pending != nil || old.Purpose != s.profile.Purpose || old.Date == "" || s.profile.Date <= old.Date || s.pending(ctx) || !s.current(ctx) {
		return stateError()
	}
	next := control{Generation: old.Generation + 1, Binding: s.binding, Date: s.profile.Date, Purpose: s.profile.Purpose, EverPublished: old.EverPublished || old.Active != ""}
	next.RestrictionSeal = old.RestrictionSeal
	if old.Enabled {
		j, err := s.recorded(ctx, old.Active)
		if err != nil || j.Kind != "build" || j.Binding != old.Binding {
			return stateError()
		}
		if _, err := s.coord.ReviewGeneration(ctx, "disable", j.Attempt, s.profile.Reviewer, next.Generation); err != nil {
			return stateError()
		}
	}
	return s.put(ctx, next, nil)
}

// recorded 只供恢复过程检查原始记录。对外访问一律使用 read 验证当前授权。
func (s *Service) recorded(ctx context.Context, id string) (job, error) {
	var doc, kind, status string
	err := s.db.Read.QueryRowContext(ctx, "SELECT doc,kind,status FROM spark_api_jobs WHERE id=?", id).Scan(&doc, &kind, &status)
	if err != nil {
		return job{}, err
	}
	var j job
	if json.Unmarshal([]byte(doc), &j) != nil || j.ID != id || j.Kind != kind || j.Status != status || j.Binding == "" {
		return job{}, stateError()
	}
	return j, nil
}

func (s *Service) read(ctx context.Context, id string) (job, error) {
	j, err := s.recorded(ctx, id)
	if err != nil {
		return job{}, err
	}
	if j.Binding != s.binding {
		return job{}, sql.ErrNoRows
	}
	if s.live.Frozen && j.Status == "running" {
		j.Status = "invalidated"
	}
	if j.Kind == "model" && j.Approval == "approved" && !s.coord.ModelApproved(ctx, j.Attempt, j.Fingerprint, j.Digest) {
		j.Approval = "revoked"
	}
	if j.Kind == "delivery" && j.Status == "committed" && !s.until.After(s.now()) {
		j.Status = "invalidated"
	}
	return j, nil
}

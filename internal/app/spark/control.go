package spark

import (
	"context"
	"database/sql"
	"encoding/json"

	"readyrec/internal/store"
)

type decision struct{ Action, Target, Actor string }
type control struct {
	Frozen                    bool
	RestrictionSeal           string
	Generation                int64
	Active, Previous, Catalog string
	Enabled                   bool
	EverPublished             bool
	BuildFloor                int64
	Pending                   *decision
	Binding, Date, Purpose    string
	Last                      *decision
}

func (s *Service) put(ctx context.Context, state control, j *job) error {
	err := s.db.Write(ctx, func(tx *sql.Conn) error {
		if j != nil {
			if err := upsert(ctx, tx, *j); err != nil {
				return err
			}
		}
		if state.Generation != s.live.Generation {
			action, actor, digest := "advance", "system", ""
			if state.Last != nil {
				action, actor = state.Last.Action, state.Last.Actor
				switch action {
				case "publish":
					digest = j.Catalog
				case "approve", "revoke":
					digest = j.Digest
				}
			}
			if err := store.LogSpark(ctx, tx, state.Generation, action, state.Active, state.Catalog, state.Enabled, actor, s.now(), digest, s.live.Active); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE spark_api_jobs SET status='invalidated',
				doc=json_set(doc,'$.Status','invalidated') WHERE status='committed'`); err != nil {
				return err
			}
			if state.Last != nil && state.Last.Action == "rollback" {
				// 退回的版本及回退前已计算的名单均不能作为新候选。
				if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(rowid),0) FROM spark_api_jobs WHERE kind='build'`).Scan(&state.BuildFloor); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE spark_api_jobs SET doc=json_set(doc,'$.Retired',json('true'))
					WHERE kind='build' AND id=?`, s.live.Active); err != nil {
					return err
				}
			}
		}
		return store.One(tx.ExecContext(ctx, `UPDATE spark_api_control SET doc=?
 WHERE id=1 AND COALESCE(json_extract(doc,'$.Generation'),0)=?`, encode(state), s.live.Generation))
	})
	if err == nil {
		s.live = state
	}
	return err
}

func (s *Service) change(ctx context.Context, op, id, actor string, body json.RawMessage) (any, error) {
	var q struct {
		Action     string `json:"action"`
		Generation int64  `json:"expected_generation"`
		Build      string `json:"build_id"`
		Catalog    string `json:"confirmed_catalog_digest"`
		Digest     string `json:"digest"`
	}
	if json.Unmarshal(body, &q) != nil {
		return nil, invalid()
	}
	if q.Generation != s.live.Generation {
		return nil, stale()
	}
	if s.live.Frozen {
		return nil, stateError()
	}
	if s.live.Pending != nil || s.pending(ctx) && q.Action != "revoke" && q.Action != "disable" {
		return nil, busy()
	}
	if op == "reviewModel" {
		m, err := s.read(ctx, id)
		if err != nil || m.Kind != "model" || m.Status != "ready" || q.Digest != m.Digest || m.Binding != s.binding {
			return nil, stateError()
		}
		if q.Action == "approve" {
			if m.Approval != "pending" || !s.current(ctx) {
				return nil, stateError()
			}
		} else if q.Action != "revoke" || m.Approval != "approved" {
			return nil, stateError()
		}
	} else {
		switch q.Action {
		case "publish":
			id = q.Build
			j, err := s.ready(ctx, id, "build")
			if err != nil || q.Catalog != j.Catalog || s.candidate(ctx) != id {
				return nil, stateError()
			}
		case "rollback":
			if _, err := s.ready(ctx, s.live.Catalog, "build"); err != nil || s.live.Active != s.live.Catalog {
				return nil, stateError()
			}
			id = s.live.Previous
		case "disable":
			if !s.live.Enabled {
				return nil, stateError()
			}
			id = s.live.Active
		case "resume":
			if s.live.Enabled || s.live.Active != s.live.Catalog {
				return nil, stateError()
			}
			id = s.live.Active
		default:
			return nil, invalid()
		}
		if id == "" {
			return nil, stateError()
		}
		if q.Action == "rollback" || q.Action == "resume" {
			if _, err := s.ready(ctx, id, "build"); err != nil {
				return nil, stateError()
			}
		}
	}
	state := s.live
	state.Pending = &decision{q.Action, id, actor}
	if err := s.put(ctx, state, nil); err != nil {
		return nil, err
	}
	// 意图已持久化。HTTP 连接关闭不能中断签名指针与控制库的对账。
	if err := s.commitDecision(s.ctx); err != nil {
		return nil, err
	}
	if op == "reviewModel" {
		j, err := s.read(ctx, id)
		return j.response(), err
	}
	return s.liveView(), nil
}

// 先登记意图再执行签名操作。若签名更新后进程退出，恢复时用原目标和代次重放。
func (s *Service) commitDecision(ctx context.Context) error {
	state := s.live
	d := state.Pending
	if d == nil || state.Binding != s.binding {
		return stateError()
	}
	j, err := s.read(ctx, d.Target)
	if err != nil {
		return err
	}
	state.Pending = nil
	next := state.Generation + 1
	signed, err := s.coord.ReviewGeneration(ctx, d.Action, j.Attempt, s.profile.Reviewer, next)
	if err != nil {
		if ctx.Err() == nil {
			_ = s.put(ctx, state, nil)
		}
		return stateError()
	}
	switch d.Action {
	case "approve", "revoke":
		j.Approval = "approved"
		if d.Action == "revoke" {
			j.Approval = "revoked"
		}
		if state.Active != "" {
			current, err := s.read(ctx, state.Active)
			if err != nil {
				return err
			}
			op := "refresh"
			if state.Enabled && (d.Action == "revoke" && current.Model == j.ID || !s.current(ctx)) {
				op = "disable"
				state.Enabled = false
			}
			if _, err = s.coord.ReviewGeneration(ctx, op, current.Attempt, s.profile.Reviewer, next); err != nil {
				// 旧数据可能已过期或损坏。审批可以撤销，失效指针必须停用。
				if op != "refresh" {
					return stateError()
				}
				if _, err = s.coord.ReviewGeneration(ctx, "disable", current.Attempt, s.profile.Reviewer, next); err != nil {
					return stateError()
				}
				state.Enabled = false
			}
		}
	case "publish":
		state.Enabled = !state.EverPublished || state.Enabled
		state.EverPublished = true
		state.Previous, state.Active, state.Catalog = state.Active, j.ID, j.ID
	case "rollback":
		state.Previous, state.Active, state.Enabled = "", j.ID, false
	case "disable":
		state.Enabled = false
	case "resume":
		state.Enabled = true
	}
	if j.Kind == "build" && (signed.Generation != next || signed.Attempt != j.Attempt || signed.Paused == state.Enabled) {
		return stateError()
	}
	state.Generation = next
	state.Last = d
	return s.put(ctx, state, &j)
}

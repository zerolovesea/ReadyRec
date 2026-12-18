package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"readyrec/internal/store"
)

func liveProjection(l store.Live) fields {
	var until any
	if !l.Until.IsZero() {
		until = l.Until
	}
	return fields{"active_id": nullable(l.Active), "previous_id": nullable(l.Previous), "catalog_id": nullable(l.Catalog), "valid_until": until, "enabled": l.Enabled, "generation": l.Generation}
}

type control struct {
	Action     string
	Build      string `json:"build_id"`
	Digest     string `json:"confirmed_catalog_digest"`
	Generation int64  `json:"expected_generation"`
	Scope      string
	Subject    string `json:"subject_id"`
	Item       string `json:"item_id"`
	Blocked    bool
}

func (s *Service) verify(ctx context.Context, id string) error {
	if id == "" {
		return conflict()
	}
	if s.Protocol == 2 {
		return s.batch.Verify(ctx, id)
	}
	_, err := s.index(ctx, id)
	return err
}

func (s *Service) change(ctx context.Context, r Request) (any, error) {
	var change control
	if json.Unmarshal(r.Body, &change) != nil {
		return nil, invalid("INVALID_REQUEST", "请检查代次和目标")
	}
	l, err := store.State(ctx, s.db.Read)
	if err != nil {
		return nil, err
	}
	if l.Generation != change.Generation {
		return nil, conflict()
	}
	if r.Op != "changeLive" {
		change.Action = "block"
		if !change.Blocked {
			change.Action = "unblock"
		}
		if change.Scope == "" {
			change.Scope = "item"
		}
	}
	switch change.Action {
	case "publish":
		if err = s.verify(ctx, change.Build); err != nil {
			return nil, err
		}
	case "rollback":
		if err = s.verify(ctx, l.Previous); err != nil {
			return nil, err
		}
		if err = s.verify(ctx, l.Catalog); err != nil {
			return nil, err
		}
	case "resume":
		if !l.Until.After(s.Now()) || l.Enabled || s.Protocol == 2 && l.Active != l.Catalog {
			return nil, conflict()
		}
		if err = s.verify(ctx, l.Active); err != nil {
			return nil, err
		}
		if err = s.verify(ctx, l.Catalog); err != nil {
			return nil, err
		}
	case "disable":
		if !l.Enabled {
			return nil, conflict()
		}
	}
	var updated store.Live
	err = s.db.Write(ctx, func(c *sql.Conn) error {
		now := s.Now()
		current, err := store.State(ctx, c)
		if err != nil {
			return err
		}
		if current.Generation != change.Generation {
			return conflict()
		}
		expected := sql.Named("expected", l.Generation)
		switch change.Action {
		case "publish":
			id, err := store.Candidate(ctx, c, s.Protocol, now)
			if err != nil {
				return err
			}
			if id != change.Build {
				return conflict()
			}
			var building bool
			if err = c.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM builds WHERE status='running')").Scan(&building); err != nil {
				return err
			}
			if building {
				return busy()
			}
			if err = store.Switch(ctx, c, "publish", sql.Named("target", id), expected, sql.Named("confirmed", change.Digest), sql.Named("now", now.UnixMicro())); err != nil {
				return err
			}
		case "rollback":
			if err = store.Switch(ctx, c, "rollback", sql.Named("has_item_entry", s.Protocol == 1), expected, sql.Named("outgoing", l.Active), sql.Named("target", l.Previous), sql.Named("catalog", l.Catalog), sql.Named("protocol", s.Protocol), sql.Named("now", now.UnixMicro())); err != nil {
				return err
			}
			if _, err = c.ExecContext(ctx, "INSERT INTO retired(build_id,generation,reason) VALUES(?,?,'rollback')", l.Active, l.Generation+1); err != nil {
				return err
			}
		case "resume", "disable":
			if change.Action == "resume" {
				if !current.Until.After(now) {
					return conflict()
				}
				if err = usable(ctx, c, current.Active, current.Catalog); err != nil {
					return err
				}
			}
			if err = store.One(c.ExecContext(ctx, "UPDATE workspace SET enabled=?,generation=generation+1 WHERE generation=?", change.Action == "resume", l.Generation)); err != nil {
				return err
			}
		case "block", "unblock":
			if err = s.block(ctx, c, change, now); err != nil {
				return err
			}
		default:
			return invalid("INVALID_REQUEST", "请选择有效的操作")
		}
		if err = store.LogChange(ctx, c, change.Action, r.Actor, now, nullable(change.Digest)); err != nil {
			return err
		}
		if _, err = c.ExecContext(ctx, "UPDATE deliveries SET status='invalidated',updated_us=? WHERE generation<=? AND status IN ('pending','staging','committed')", now.UnixMicro(), l.Generation); err != nil {
			return err
		}
		if _, err = c.ExecContext(ctx, "UPDATE downloads SET status='invalidated' WHERE generation<=? AND status IN ('started','sent')", l.Generation); err != nil {
			return err
		}
		updated, err = store.State(ctx, c)
		return err
	})
	if err != nil {
		return nil, err
	}
	if change.Scope == "subject" && change.Blocked {
		s.cache.clear()
	}
	return liveProjection(updated), nil
}

func usable(ctx context.Context, q store.Reader, active, catalog string) error {
	var invalidated bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM builds b WHERE b.build_id IN (?,?) AND (b.catalog_complete=0 OR
 EXISTS(SELECT 1 FROM invalidations WHERE resource IN ('dataset/'||b.dataset_id,'model/'||b.model_id,'build/'||b.build_id)) OR
 (b.model_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM models m WHERE m.model_id=b.model_id AND m.approval='approved'))))`, active, catalog).Scan(&invalidated)
	if err != nil {
		return err
	}
	if invalidated {
		return conflict()
	}
	return nil
}

func (s *Service) block(ctx context.Context, c *sql.Conn, b control, now time.Time) error {
	id := b.Item
	if b.Scope == "subject" {
		id = s.subjectKey(b.Subject)
	}
	var err error
	if b.Blocked {
		_, err = c.ExecContext(ctx, `INSERT INTO blocks(scope,entity_id,blocked_us) VALUES(?,?,?) ON CONFLICT(scope,entity_id) DO UPDATE SET blocked_us=excluded.blocked_us,allow_from_us=NULL`, b.Scope, id, now.UnixMicro())
	} else if b.Scope == "subject" {
		err = store.One(c.ExecContext(ctx, "UPDATE blocks SET blocked_us=NULL,allow_from_us=? WHERE scope='subject' AND entity_id=? AND blocked_us IS NOT NULL", now.UnixMicro(), id))
	} else {
		err = store.One(c.ExecContext(ctx, "DELETE FROM blocks WHERE scope='item' AND entity_id=?", id))
	}
	if err != nil {
		return err
	}
	if s.Protocol == 2 {
		// 固定名单不能靠读时过滤重新开放，主体撤回还影响训练源与模型。
		if _, err = c.ExecContext(ctx, `INSERT OR IGNORE INTO invalidations(resource,reason,at_us,cleanup)
 SELECT 'build/'||build_id,'ELIGIBILITY_CHANGED',?,'pending' FROM builds`, now.UnixMicro()); err != nil {
			return err
		}
		if b.Scope == "subject" && b.Blocked {
			for _, kind := range []string{"dataset", "model"} {
				if _, err = c.ExecContext(ctx, "INSERT OR IGNORE INTO invalidations(resource,reason,at_us,cleanup) SELECT '"+kind+"/'||"+kind+"_id,'SUBJECT_REVOKED',?,'pending' FROM "+jobTableV2(kind), now.UnixMicro()); err != nil {
					return err
				}
			}
		}
	} else if b.Scope == "subject" && b.Blocked {
		// 先定位所有派生原件，再删除可用投影。解除授权不会恢复旧池。
		for _, stmt := range []string{
			`WITH RECURSIVE ancestors(resource) AS (SELECT 'dataset/'||dataset_id FROM dataset_rows WHERE role='subjects' AND row_key=? UNION SELECT l.parent FROM lineage l JOIN ancestors a ON a.resource=l.child)
 DELETE FROM uploads WHERE 'upload/'||import_id IN (SELECT resource FROM ancestors)`,
			"DELETE FROM subject_results WHERE subject_key=?",
			"DELETE FROM dataset_rows WHERE role='subjects' AND row_key=?",
		} {
			if _, err = c.ExecContext(ctx, stmt, id); err != nil {
				return err
			}
		}
	}
	return store.One(c.ExecContext(ctx, "UPDATE workspace SET generation=generation+1,enabled=CASE WHEN ? THEN 0 ELSE enabled END WHERE generation=?", s.Protocol == 2, b.Generation))
}

func jobTableV2(kind string) string {
	if kind == "model" {
		return "models"
	}
	return "datasets"
}

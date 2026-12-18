package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// RequireStandalone 阻止离线命令绕开控制台的代次、审批和撤回记录。
// 对账只读取原号，不需要获得另行发起操作的权限。
func (s *Store) RequireStandalone(ctx context.Context) error {
	for _, marker := range []string{"protocol", "engine"} {
		if _, err := os.Lstat(filepath.Join(s.Dir, marker)); !errors.Is(err, os.ErrNotExist) {
			return ErrConflict
		}
	}
	var managed bool
	if err := s.Read.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM spark_api_jobs)
 OR EXISTS(SELECT 1 FROM spark_api_control WHERE doc<>'{}')
 OR EXISTS(SELECT 1 FROM datasets)`).Scan(&managed); err != nil {
		return err
	}
	if managed {
		return ErrConflict
	}
	return nil
}

// LogSpark 在保存签名决策的同一短事务中记录代次。Spark 的构建不占用本机 builds 记录。
func LogSpark(ctx context.Context, tx *sql.Conn, generation int64, action, active, catalog string, enabled bool, actor string, now time.Time, digest, replaced string) error {
	if generation < 1 || action == "" || actor == "" {
		return ErrConflict
	}
	if action == "rollback" {
		if replaced == "" || replaced == active || enabled || catalog != replaced {
			return ErrConflict
		}
		if err := One(tx.ExecContext(ctx, "INSERT INTO retired(build_id,generation,reason) VALUES(?,?,'rollback')", replaced, generation)); err != nil {
			return err
		}
	}
	return One(tx.ExecContext(ctx, `INSERT INTO live_log(generation,action,active_id,catalog_id,enabled,actor,at_us,confirmed_digest)
 VALUES(?,?,NULLIF(?,''),NULLIF(?,''),?,?,?,NULLIF(?,''))`,
		generation, action, active, catalog, enabled, actor, now.UnixMicro(), digest))
}

// LinkSpark 限定父级类型，拒绝反向引用和失配。重查同号回执可以复用已有边。
func LinkSpark(ctx context.Context, tx *sql.Conn, kind, id, dataset, model, build string) error {
	link := func(parentKind, parentID string) error {
		if parentID == "" {
			return ErrConflict
		}
		var ok bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM spark_api_jobs WHERE id=? AND kind=? AND status='ready')", parentID, parentKind).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrConflict
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO lineage(parent,child) VALUES(?,?) ON CONFLICT(parent,child) DO NOTHING", parentKind+"/"+parentID, kind+"/"+id)
		return err
	}
	switch kind {
	case "dataset":
		return nil
	case "model":
		return link("dataset", dataset)
	case "build":
		if err := link("dataset", dataset); err != nil {
			return err
		}
		return link("model", model)
	case "delivery":
		return link("build", build)
	default:
		return ErrConflict
	}
}

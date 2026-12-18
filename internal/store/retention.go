package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// InvalidateSources 在独占启动阶段沿依赖传播。保留原回执与不可逆的失效标记。
func (s *Store) InvalidateSources(ctx context.Context, ids []string, now time.Time) error {
	return s.Write(ctx, func(c *sql.Conn) error {
		for _, id := range ids {
			if _, err := c.ExecContext(ctx, `WITH RECURSIVE affected(resource) AS (
 SELECT 'dataset/'||? UNION SELECT l.child FROM lineage l JOIN affected a ON a.resource=l.parent)
 INSERT OR IGNORE INTO invalidations(resource,reason,at_us,cleanup)
 SELECT resource,'SOURCE_REVOKED',?,'pending' FROM affected`, id, now.UnixMicro()); err != nil {
				return err
			}
		}
		for _, sql := range []string{
			`UPDATE deliveries SET status='invalidated' WHERE status IN ('pending','staging','committed')
 AND EXISTS (SELECT 1 FROM invalidations WHERE resource='build/'||build_id)`,
			`UPDATE downloads SET status='invalidated' WHERE status IN ('started','sent')
 AND EXISTS (SELECT 1 FROM invalidations WHERE resource='build/'||build_id)`,
		} {
			if _, err := c.ExecContext(ctx, sql); err != nil {
				return err
			}
		}
		r, err := c.ExecContext(ctx, `UPDATE workspace SET enabled=0,generation=generation+1
 WHERE enabled=1 AND EXISTS(SELECT 1 FROM invalidations WHERE resource IN ('build/'||active_id,'build/'||catalog_id))`)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		return LogChange(ctx, c, "disable", "system", now, nil)
	})
}

// Prune 释放超期原件、决策及未封存的中间行，保留任务终态和幂等证据。
// 取消可能发生在每次分批写入之间，下一轮清理仍会检查终态。
func (s *Store) Prune(ctx context.Context, now time.Time) error {
	for _, stmt := range []string{
		"DELETE FROM uploads WHERE import_id IN (SELECT import_id FROM uploads WHERE expires_us<=? LIMIT 1)",
		"DELETE FROM decisions WHERE request_id IN (SELECT request_id FROM decisions WHERE expires_us<=? LIMIT 256)",
		`DELETE FROM dataset_rows WHERE (dataset_id,role,row_key) IN (
 SELECT dataset_id,role,row_key FROM dataset_rows WHERE dataset_id IN
 (SELECT dataset_id FROM datasets WHERE protocol=1 AND (status IN ('failed','cancelled') OR 'dataset/'||dataset_id IN (SELECT resource FROM invalidations))) LIMIT 256)`,
		`DELETE FROM subject_results WHERE (build_id,subject_key) IN (
 SELECT build_id,subject_key FROM subject_results WHERE build_id IN
 (SELECT build_id FROM builds WHERE status IN ('failed','cancelled') OR 'build/'||build_id IN (SELECT resource FROM invalidations)) LIMIT 256)`,
		`DELETE FROM items WHERE (build_id,item_id) IN (
 SELECT build_id,item_id FROM items WHERE build_id IN
 (SELECT build_id FROM builds WHERE status IN ('failed','cancelled') OR 'build/'||build_id IN (SELECT resource FROM invalidations)) LIMIT 256)`,
	} {
		var args []any
		if strings.Contains(stmt, "?") {
			args = append(args, now.UnixMicro())
		}
		for {
			var n int64
			err := s.Write(ctx, func(c *sql.Conn) error {
				result, err := c.ExecContext(ctx, stmt, args...)
				if err != nil {
					return err
				}
				n, err = result.RowsAffected()
				return err
			})
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
		}
	}
	return s.pruneLocal(ctx)
}

// pruneLocal 只处理控制库中已明确失效的本机产物。保留版本、摘要、依赖和接收回执。
// 先在短事务删除失效的清单引用，清理目录后再确认终态，重启能接续中断的清理。
func (s *Store) pruneLocal(ctx context.Context) error {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	ids, err := Strings(ctx, s.Read, `SELECT a.attempt_id FROM attempts a
 JOIN invalidations i ON i.resource=a.resource
 WHERE a.engine='go' AND a.state='succeeded' AND i.cleanup<>'done'
 AND NOT EXISTS(SELECT 1 FROM deliveries d WHERE a.resource='build/'||d.build_id AND d.status IN ('unknown','committing'))
 ORDER BY CASE a.phase WHEN 'predict' THEN 0 WHEN 'fit' THEN 1 ELSE 2 END`)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !localAttempt.MatchString(id) {
			continue
		}
		err := s.Write(ctx, func(c *sql.Conn) error {
			_, err := c.ExecContext(ctx, `DELETE FROM manifests WHERE manifest_id IN
 (SELECT manifest_id FROM parts WHERE attempt_id=?) AND NOT EXISTS
 (SELECT 1 FROM parts p WHERE p.manifest_id=manifests.manifest_id AND p.attempt_id<>?)`, id, id)
			return err
		})
		if err != nil {
			return err
		}
		var retained bool
		if err = s.Read.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM parts WHERE attempt_id=?)", id).Scan(&retained); err != nil {
			return err
		}
		if retained {
			continue
		}
		if err = root.RemoveAll(filepath.Join("parts", id)); err != nil {
			return err
		}
		if err = s.Write(ctx, func(c *sql.Conn) error {
			_, err := c.ExecContext(ctx, "UPDATE invalidations SET cleanup='done' WHERE resource=(SELECT resource FROM attempts WHERE attempt_id=?)", id)
			return err
		}); err != nil {
			return err
		}
	}
	// 未决记录只对账。外部接收方拥有的副本不在本机回收范围内。
	ids, err = Strings(ctx, s.Read, `SELECT delivery_id FROM deliveries WHERE status IN ('failed','invalidated')`)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if localDelivery.MatchString(id) {
			if err = root.RemoveAll(filepath.Join("outbox", id)); err != nil {
				return err
			}
		}
	}
	return nil
}

var localAttempt = regexp.MustCompile("^attempt_[0-9a-f]{32}$")
var localDelivery = regexp.MustCompile("^delivery_[0-9a-f]{32}$")

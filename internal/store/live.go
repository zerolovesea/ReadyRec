package store

import (
	"context"
	"database/sql"
	"readyrec/docs/reference"
	"time"
)

// Live 是同一读事务的策略、目录和最早有效期。空工作区没有时限。
type Live struct {
	Active     string
	Previous   string
	Catalog    string
	Generation int64
	Enabled    bool
	Until      time.Time
}

// State 在同一条查询中固定代次和两版的最早截止。
func State(ctx context.Context, q Reader) (Live, error) {
	var l Live
	var until sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(active_id,''),COALESCE(previous_id,''),COALESCE(catalog_id,''),generation,enabled,
 (SELECT MIN(valid_until_us) FROM builds WHERE build_id IN (active_id,catalog_id)) FROM workspace WHERE singleton=1`).Scan(&l.Active, &l.Previous, &l.Catalog, &l.Generation, &l.Enabled, &until)
	if until.Valid {
		l.Until = time.UnixMicro(until.Int64).UTC()
	}
	return l, err
}

// Candidate 要求水位单调，排除旧确认、已退役及失效数据。回退也不能重发旧版。
func Candidate(ctx context.Context, q Reader, protocol int, now time.Time) (string, error) {
	var id sql.NullString
	err := q.QueryRowContext(ctx, `SELECT (SELECT b.build_id FROM builds b JOIN datasets d ON b.dataset_id=d.dataset_id
 JOIN workspace w ON w.singleton=1 LEFT JOIN builds prev ON prev.build_id=w.catalog_id
 WHERE b.status='ready' AND d.status='ready' AND b.catalog_complete=1 AND d.protocol=?
 AND b.valid_until_us>? AND d.valid_until_us>?
 AND NOT EXISTS(SELECT 1 FROM retired WHERE build_id=b.build_id)
 AND NOT EXISTS(SELECT 1 FROM live_log WHERE active_id=b.build_id AND action='publish')
 AND NOT EXISTS(SELECT 1 FROM invalidations WHERE resource IN ('build/'||b.build_id,'dataset/'||b.dataset_id,'model/'||b.model_id))
 AND (prev.build_id IS NULL OR ((b.created_us,b.build_id)>(prev.created_us,prev.build_id)
 AND (b.observed_us>prev.observed_us OR (b.observed_us=prev.observed_us AND b.catalog_digest=prev.catalog_digest AND b.mapping=prev.mapping AND b.valid_until_us=prev.valid_until_us))))
 AND ((d.protocol=1 AND b.model_id IS NULL) OR (d.protocol=2 AND EXISTS(SELECT 1 FROM models m
 WHERE m.model_id=b.model_id AND m.status='ready' AND m.approval='approved' AND m.kind='production' AND m.feature_digest=d.feature_digest)))
 ORDER BY b.created_us DESC,b.build_id DESC LIMIT 1)`, protocol, now.UnixMicro(), now.UnixMicro()).Scan(&id)
	return id.String, err
}

// Switch 在调用方已经复核资格的事务内执行唯一受审 SQL。
func Switch(ctx context.Context, c *sql.Conn, action string, args ...any) error {
	if action != "publish" && action != "rollback" {
		return ErrConflict
	}
	stmt, err := reference.Assets.ReadFile("db/" + action + ".sql")
	if err != nil {
		return err
	}
	return One(c.ExecContext(ctx, string(stmt), args...))
}

// LogChange 每个成功控制事务必须写一次审计行，主键冲突必须回滚。
func LogChange(ctx context.Context, c *sql.Conn, action, actor string, now time.Time, confirmed any) error {
	return One(c.ExecContext(ctx, `INSERT INTO live_log(generation,action,active_id,catalog_id,enabled,actor,at_us,confirmed_digest)
 SELECT generation,?,active_id,catalog_id,enabled,?,?,? FROM workspace WHERE singleton=1`, action, actor, now.UnixMicro(), confirmed))
}

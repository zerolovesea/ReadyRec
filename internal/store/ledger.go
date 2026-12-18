package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// 拒绝快照是某代次的完整投影。解除主体撤回后的重新采集界限也必须随快照保存。
type refusals struct {
	Protocol   byte            `json:"protocol"`
	Generation int64           `json:"generation"`
	Catalog    string          `json:"catalog_id"`
	Active     string          `json:"active_id"`
	Blocks     json.RawMessage `json:"blocks"`
	Invalid    json.RawMessage `json:"invalidations"`
	Retired    json.RawMessage `json:"retired"`
	Revoked    json.RawMessage `json:"revoked_models"`
}

func (o *offline) ledger(ctx context.Context) (refusals, error) {
	live, err := State(ctx, o.db)
	if err != nil {
		return refusals{}, err
	}
	r := refusals{Protocol: o.protocol, Generation: live.Generation, Active: live.Active, Catalog: live.Catalog}
	for _, field := range []struct {
		out   *json.RawMessage
		query string
	}{
		{&r.Blocks, "SELECT json_group_array(json_array(scope,entity_id,blocked_us,allow_from_us) ORDER BY scope,entity_id) FROM blocks"},
		{&r.Invalid, "SELECT json_group_array(json_array(resource,reason,at_us) ORDER BY resource) FROM invalidations"},
		{&r.Retired, "SELECT json_group_array(json_array(build_id,generation,reason) ORDER BY build_id) FROM retired"},
		{&r.Revoked, "SELECT json_group_array(model_id ORDER BY model_id) FROM models WHERE approval='revoked'"},
	} {
		var data string
		if err := o.db.QueryRowContext(ctx, field.query).Scan(&data); err != nil {
			return r, err
		}
		*field.out = json.RawMessage(data)
	}
	return r, nil
}

// SaveLedger 独立导出当前拒绝快照。每次生成新文件以免故障时覆盖上一个快照。
func SaveLedger(ctx context.Context, dir, path string) error {
	o, err := openOffline(ctx, dir)
	if err != nil {
		return err
	}
	defer o.close()
	state, err := o.ledger(ctx)
	if err != nil {
		return err
	}
	return signedFile(path, o.key, "ledger", state)
}

func (r refusals) replay(ctx context.Context, c *sql.Conn, expected int64, now time.Time) error {
	live, err := State(ctx, c)
	if err != nil {
		return err
	}
	if live.Generation != expected {
		return errors.New("备份代次不一致")
	}
	// 块表按签名快照整体恢复。退役、撤销和失效为不可逆事件，保留双方并集。
	for _, step := range []struct {
		stmt string
		args []any
	}{
		{"DELETE FROM blocks", nil},
		{`INSERT INTO blocks(scope,entity_id,blocked_us,allow_from_us)
    SELECT value->>0,value->>1,value->>2,value->>3 FROM json_each(?)`, []any{string(r.Blocks)}},
		{`INSERT OR IGNORE INTO invalidations(resource,reason,at_us,cleanup)
    SELECT value->>0,value->>1,value->>2,'pending' FROM json_each(?)`, []any{string(r.Invalid)}},
		{`INSERT OR IGNORE INTO retired(build_id,generation,reason)
    SELECT value->>0,value->>1,value->>2 FROM json_each(?)`, []any{string(r.Retired)}},
		{"UPDATE models SET approval='revoked' WHERE model_id IN (SELECT value FROM json_each(?))", []any{string(r.Revoked)}},
		{"UPDATE deliveries SET status='invalidated',updated_us=? WHERE status='committed'", []any{now.UnixMicro()}},
		{"UPDATE downloads SET status='invalidated' WHERE status IN ('started','sent')", nil},
		// 过时的主体投影不能随数据库恢复复活，清除受影响的原件。
		{`WITH RECURSIVE affected(resource) AS (
   SELECT 'dataset/'||d.dataset_id FROM dataset_rows s JOIN datasets d ON d.dataset_id=s.dataset_id
    JOIN blocks b ON b.scope='subject' AND b.entity_id=s.row_key
    WHERE s.role='subjects' AND (b.blocked_us IS NOT NULL OR d.observed_us<b.allow_from_us)
   UNION SELECT l.parent FROM lineage l JOIN affected a ON l.child=a.resource)
   DELETE FROM uploads WHERE 'upload/'||import_id IN (SELECT resource FROM affected)`, nil},
		{`DELETE FROM subject_results AS s WHERE EXISTS(
   SELECT 1 FROM blocks b JOIN builds d ON d.build_id=s.build_id
   WHERE b.scope='subject' AND b.entity_id=s.subject_key AND (b.blocked_us IS NOT NULL OR d.observed_us<b.allow_from_us))`, nil},
		{`DELETE FROM dataset_rows AS s WHERE s.role='subjects' AND EXISTS(
   SELECT 1 FROM blocks b JOIN datasets d ON d.dataset_id=s.dataset_id
   WHERE b.scope='subject' AND b.entity_id=s.row_key AND (b.blocked_us IS NOT NULL OR d.observed_us<b.allow_from_us))`, nil},
	} {
		if _, err := c.ExecContext(ctx, step.stmt, step.args...); err != nil {
			return err
		}
	}
	// 备份之后如已切换目录，旧构建不再具备当前资格。必须重新构建并人工确认。
	if r.Active != live.Active || r.Catalog != live.Catalog {
		if _, err := c.ExecContext(ctx, `INSERT OR IGNORE INTO invalidations(resource,reason,at_us,cleanup)
    SELECT 'build/'||build_id,'RESTORE_STALE',?,'pending' FROM builds`, now.UnixMicro()); err != nil {
			return err
		}
	}
	if err := One(c.ExecContext(ctx, "UPDATE workspace SET generation=?,enabled=0 WHERE generation=? AND singleton=1", r.Generation+1, expected)); err != nil {
		return err
	}
	return LogChange(ctx, c, "restore", "offline", now, nil)
}

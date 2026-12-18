package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Reader 在同一份快照上执行查询，可绑定只读事务或正在执行控制操作的连接。
type Reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// View 读取同一时点的版本、权限和过滤列表，禁止在回调中等待网络或启动计算。
func (s *Store) View(ctx context.Context, fn func(Reader) error) error {
	tx, err := s.Read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Strings 按 SQL 已定义的顺序返回单列值，空结果序列化为 []。
func Strings(ctx context.Context, q Reader, stmt string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []string{}
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

// One 仅用于已验证唯一性的写入，条件更新丢失时调用者必须回滚。
func One(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

// ErrConflict 表示资格、代次或状态已经变化。
var ErrConflict = errors.New("state changed")

// ReadJob 只返回公开的 v1 资源投影，不向客户端暴露数据库行、授权或模型权重。
func ReadJob(ctx context.Context, q Reader, kind, id string) (json.RawMessage, error) {
	var raw string
	switch kind {
	case "dataset":
		err := q.QueryRowContext(ctx, `SELECT json_patch(json_object('dataset_id',dataset_id,'mode',mode,
 'spec',json(spec),'status',status,'progress',progress,'stage',stage,'error',json(error)),
 CASE WHEN report IS NULL THEN '{}' ELSE json_object('report',json(report)) END)
 FROM datasets WHERE dataset_id=? AND protocol=1`, id).Scan(&raw)
		return json.RawMessage(raw), err
	case "build":
		var observed, valid int64
		var training, scenes sql.NullString
		err := q.QueryRowContext(ctx, `SELECT json_object('build_id',build_id,'dataset_id',dataset_id,
 'strategy',json(strategy),'mapping',json(mapping),'status',status,'progress',progress,
 'stage',stage,'report',json(report),'error',json(error)),observed_us,valid_until_us,training,scenes
 FROM builds WHERE build_id=? AND model_id IS NULL`, id).Scan(&raw, &observed, &valid, &training, &scenes)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err = json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, err
		}
		m["observed_at"], m["valid_until"] = time.UnixMicro(observed).UTC(), time.UnixMicro(valid).UTC()
		if scenes.Valid && scenes.String != "{}" {
			m["scenes"] = json.RawMessage(scenes.String)
		}
		if training.Valid {
			var extra map[string]json.RawMessage
			if err = json.Unmarshal([]byte(training.String), &extra); err != nil {
				return nil, err
			}
			for _, key := range []string{"training", "event_stats"} {
				if v := extra[key]; v != nil {
					m[key] = v
				}
			}
		}
		return json.Marshal(m)
	case "delivery":
		err := q.QueryRowContext(ctx, `SELECT json_object('delivery_id',delivery_id,'spec',json(spec),'status',status,
 'row_count',row_count,'digest',digest,'receipt',receipt,'error_code',error_code) FROM deliveries WHERE delivery_id=?`, id).Scan(&raw)
		if err != nil {
			return nil, err
		}
		var m map[string]json.RawMessage
		if err = json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, err
		}
		for k, v := range m {
			if string(v) == "null" {
				delete(m, k)
			}
		}
		return json.Marshal(m)
	}
	return nil, sql.ErrNoRows
}

// RecoverLocal 仅回收无在途远端尝试的本机残留。已进入提交阶段的交付必须另行对账。
func (s *Store) RecoverLocal(ctx context.Context, now time.Time) error {
	return s.Write(ctx, func(c *sql.Conn) error {
		if _, err := c.ExecContext(ctx, "UPDATE attempts SET state='failed',updated_us=? WHERE engine='go' AND remote_id IS NULL AND state IN ('registered','submitted','running','reconciling')", now.UnixMicro()); err != nil {
			return err
		}
		const failure = `{"code":"INTERRUPTED","message":"应用重启，请核对输入后重新创建任务","issues":[]}`
		for _, t := range []struct{ table, resource, field, value string }{{"datasets", "dataset", "error", failure}, {"builds", "build", "error", failure}, {"models", "model", "error_code", "INTERRUPTED"}} {
			query := "UPDATE " + t.table + " SET status='failed'," + t.field + "=? WHERE status='running' AND NOT EXISTS (SELECT 1 FROM attempts WHERE resource=?||" + t.resource + "_id AND state IN ('registered','submitted','running','reconciling'))"
			if _, err := c.ExecContext(ctx, query, t.value, t.resource+"/"); err != nil {
				return err
			}
		}
		if _, err := c.ExecContext(ctx, "UPDATE downloads SET status='interrupted' WHERE status='started'"); err != nil {
			return err
		}
		_, err := c.ExecContext(ctx, `UPDATE deliveries SET status='unknown',updated_us=? WHERE status='committing'`, now.UnixMicro())
		return err
	})
}

package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"readyrec/internal/fault"
	"readyrec/internal/store"
)

// 表名和列名只从内部固定集合选择，HTTP 路径不能参与拼接。
var jobTable = map[string]string{"build": "builds", "dataset": "datasets", "delivery": "deliveries"}

type startJob func(context.Context, *sql.Conn, string) error
type work func(context.Context, string) error

// 先查幂等再占槽，事务提交后才能交给应用上下文。回放不会启动新计算。
func (s *Service) submit(ctx context.Context, r Request, kind string, register startJob, run work) (any, error) {
	s.accept.Lock()
	defer s.accept.Unlock()
	table := jobTable[kind]
	hash := digest(r.Body)
	replay := func(q store.Reader) (string, error) {
		if r.Key == "" {
			return "", nil
		}
		var id, stored string
		var created int64
		err := q.QueryRowContext(ctx, "SELECT "+kind+"_id,request_hash,created_us FROM "+table+" WHERE actor=? AND idem_key=?", r.Actor, r.Key).Scan(&id, &stored, &created)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if kind != "delivery" && created <= s.Now().Add(-24*time.Hour).UnixMicro() {
			return "", nil
		}
		if stored != hash {
			return "", fault.New(409, "IDEMPOTENCY_CONFLICT", "同一幂等键已用于不同请求")
		}
		return id, nil
	}
	old, err := replay(s.db.Read)
	if err != nil {
		return nil, err
	}
	if old != "" {
		return store.ReadJob(ctx, s.db.Read, kind, old)
	}
	id := store.ID(kind)
	start, ok := s.slot.Reserve(id)
	if !ok {
		return nil, busy()
	}
	err = s.db.Write(ctx, func(c *sql.Conn) error {
		if kind != "delivery" && r.Key != "" {
			if _, err := c.ExecContext(ctx, "UPDATE "+table+" SET idem_key=NULL WHERE actor=? AND idem_key=? AND created_us<=?", r.Actor, r.Key, s.Now().Add(-24*time.Hour).UnixMicro()); err != nil {
				return err
			}
		}
		var err error
		if old, err = replay(c); err != nil || old != "" {
			return err
		}
		return register(ctx, c, id)
	})
	if err != nil || old != "" {
		start(nil)
		if err != nil {
			return nil, err
		}
		return store.ReadJob(ctx, s.db.Read, kind, old)
	}
	start(func(jobCtx context.Context) {
		begin := time.Now()
		err := run(jobCtx, id)
		if err != nil {
			s.fail(kind, id, err)
			slog.Warn("任务未完成", "resource", id, "code", PublicError(err).Code)
		} else {
			slog.Info("任务已完成", "resource", id, "elapsed_ms", time.Since(begin).Milliseconds())
		}
	})
	return store.ReadJob(ctx, s.db.Read, kind, id)
}

func (s *Service) fail(kind, id string, reason error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := s.db.Write(ctx, func(c *sql.Conn) error {
		if kind == "delivery" {
			_, err := c.ExecContext(ctx, `UPDATE deliveries SET status=CASE WHEN status='committing' THEN 'unknown' ELSE 'failed' END,
 error_code=?,updated_us=? WHERE delivery_id=? AND status IN ('pending','staging','committing')`, PublicError(reason).Code, s.Now().UnixMicro(), id)
			return err
		}
		text, err := json.Marshal(PublicError(reason))
		if err != nil {
			return err
		}
		_, err = c.ExecContext(ctx, "UPDATE "+jobTable[kind]+" SET status='failed',error=? WHERE "+kind+"_id=? AND status='running'", string(text), id)
		return err
	})
	if err != nil {
		slog.Error("作业终态写入失败", "resource", id)
	}
}

func (s *Service) cancel(ctx context.Context, r Request) (any, error) {
	kind := "dataset"
	if r.Op == "cancelBuild" {
		kind = "build"
	}
	// 取消与 ready 比较同一个 running 条件，失败的一方不能改写已提交的终态。
	err := s.db.Write(ctx, func(c *sql.Conn) error {
		return store.One(c.ExecContext(ctx, "UPDATE "+jobTable[kind]+" SET status='cancelled' WHERE "+kind+"_id=? AND status='running'", r.ID))
	})
	if err != nil {
		return nil, err
	}
	s.slot.Cancel(r.ID)
	return store.ReadJob(ctx, s.db.Read, kind, r.ID)
}

func (s *Service) progress(ctx context.Context, kind, id, stage string, n int) error {
	return s.db.Write(ctx, func(c *sql.Conn) error {
		return store.One(c.ExecContext(ctx, "UPDATE "+jobTable[kind]+" SET stage=?,progress=? WHERE "+kind+"_id=? AND status='running'", stage, n, id))
	})
}

func link(ctx context.Context, c *sql.Conn, parent, child string) error {
	_, err := c.ExecContext(ctx, "INSERT OR IGNORE INTO lineage(parent,child) VALUES (?,?)", parent, child)
	return err
}

// 入库事务最多 256 行或 1 MiB，取消后封存条件阻止遗留行变成可用结果。
func (s *Service) writeRows(ctx context.Context, query string, values [][]any) error {
	for len(values) > 0 {
		count, size := 0, 0
		for _, row := range values {
			n := 0
			for _, val := range row {
				if str, ok := val.(string); ok {
					n += len(str)
				}
			}
			if count > 0 && (count == 256 || size+n > 1<<20) {
				break
			}
			count++
			size += n
		}
		err := s.db.Write(ctx, func(c *sql.Conn) error {
			stmt, err := c.PrepareContext(ctx, query)
			if err != nil {
				return err
			}
			defer stmt.Close()
			for _, row := range values[:count] {
				if _, err = stmt.ExecContext(ctx, row...); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		values = values[count:]
	}
	return nil
}

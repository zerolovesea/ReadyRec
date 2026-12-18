// Package batchdb 封装批处理控制库的受限查询和条件更新。调用方决定事务边界。
package batchdb

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Row 是批处理任务在三个阶段中各自的控制字段。
type Row struct {
	Kind, ID, Actor, Key, Hash, Attempt                  string
	Created, At, Until, Generation                       int64
	Data, Model, Baseline, Mode, Approval                string
	Spec, Roles, Scenes, Feature, Input, Grant, Training string
	K                                                    int
	Status, Stage                                        string
	Progress                                             int
	Digest, Catalog, Report, Failure                     string
	Complete                                             bool
}

// Reader 在快照读取和写事务复核中使用同一查询。
type Reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

var tables = map[string]string{"model": "models", "build": "builds", "dataset": "datasets"}

// Replay 返回同操作者、同类任务和同键的原始编号与请求摘要。
func Replay(ctx context.Context, r Reader, kind, actor, key string) (id, hash string, err error) {
	err = r.QueryRowContext(ctx, "SELECT "+kind+"_id,request_hash FROM "+tables[kind]+" WHERE actor=? AND idem_key=?", actor, key).Scan(&id, &hash)
	return
}

// Read 只解码第二版资源。加 valid 时拒绝任何已失效的依赖。
func Read(ctx context.Context, r Reader, kind, id string, valid bool) (Row, error) {
	j := Row{Kind: kind, ID: id}
	cond := ""
	if valid {
		cond = " AND NOT EXISTS(SELECT 1 FROM invalidations WHERE resource='" + kind + "/'||" + kind + "_id)"
	}
	var err error
	switch kind {
	case "dataset":
		err = r.QueryRowContext(ctx, `SELECT status,stage,progress,spec,observed_us,valid_until_us,
  IFNULL(feature_digest,''),IFNULL(grant_digest,''),IFNULL(input_digest,''),IFNULL(digest,''),IFNULL(report,''),IFNULL(error,'')
  FROM datasets WHERE dataset_id=? AND protocol=2`+cond, id).Scan(&j.Status, &j.Stage, &j.Progress, &j.Spec, &j.At, &j.Until, &j.Feature, &j.Grant, &j.Input, &j.Digest, &j.Report, &j.Failure)
	case "model":
		err = r.QueryRowContext(ctx, `SELECT status,dataset_id,kind,approval,IFNULL(baseline_id,''),plan,evaluation_k,
   training_cutoff_us,feature_digest,training_digest,IFNULL(digest,''),IFNULL(report,''),IFNULL(error_code,'')
   FROM models WHERE model_id=?`+cond, id).Scan(&j.Status, &j.Data, &j.Mode, &j.Approval, &j.Baseline, &j.Spec, &j.K, &j.At, &j.Feature, &j.Training, &j.Digest, &j.Report, &j.Failure)
		j.Stage = j.Status
		if j.Status == "ready" {
			j.Progress = 100
		}
	case "build":
		err = r.QueryRowContext(ctx, `SELECT status,stage,progress,dataset_id,model_id,strategy,observed_us,valid_until_us,
  IFNULL(sha256,''),IFNULL(catalog_digest,''),catalog_complete,IFNULL(report,''),IFNULL(error,'')
  FROM builds WHERE build_id=? AND model_id IS NOT NULL`+cond, id).Scan(&j.Status, &j.Stage, &j.Progress, &j.Data, &j.Model, &j.Spec, &j.At, &j.Until, &j.Digest, &j.Catalog, &j.Complete, &j.Report, &j.Failure)
	default:
		err = sql.ErrNoRows
	}
	return j, err
}

// Generation 在发布、撤销或停荐后变化。批推封存使用受理时的同一代资格。
func Generation(ctx context.Context, r Reader) (n int64, err error) {
	err = r.QueryRowContext(ctx, "SELECT generation FROM workspace WHERE singleton=1").Scan(&n)
	return
}

// Blocks 返回当前拒绝和重新采集边界。主体键已由调用方做单向映射。
func Blocks(ctx context.Context, db *sql.DB) (map[string]bool, map[string]int64, error) {
	rows, err := db.QueryContext(ctx, "SELECT scope,entity_id,IFNULL(allow_from_us,0) FROM blocks")
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	items, subjects := map[string]bool{}, map[string]int64{}
	for rows.Next() {
		var typ, id string
		var allowed int64
		if err := rows.Scan(&typ, &id, &allowed); err != nil {
			return nil, nil, err
		}
		if typ == "item" {
			items[id] = true
		} else {
			subjects[id] = allowed
		}
	}
	return items, subjects, rows.Err()
}

// Register 在同一事务登记任务、依赖和本机尝试。作业只会在提交后启动。
func Register(ctx context.Context, c *sql.Conn, j Row) error {
	var err error
	switch j.Kind {
	case "dataset":
		_, err = c.ExecContext(ctx, `INSERT INTO datasets(dataset_id,protocol,mode,spec,status,stage,observed_us,valid_until_us,created_us,actor,idem_key,request_hash,feature_digest,grant_digest)
   VALUES(?,2,'materialize',?,'running','prepare',?,?,?,?,?,?,?,?)`, j.ID, j.Spec, j.At, j.Until, j.Created, j.Actor, j.Key, j.Hash, j.Feature, j.Grant)
	case "model":
		_, err = c.ExecContext(ctx, `INSERT INTO models(model_id,dataset_id,kind,baseline_id,status,plan,engine,evaluation_k,training_cutoff_us,feature_digest,training_digest,created_us,actor,idem_key,request_hash)
   VALUES(?,?,?,NULLIF(?,''),'running',?,'go',?,?,?,?,?,?,?,?)`, j.ID, j.Data, j.Mode, j.Baseline, j.Spec, j.K, j.At, j.Feature, j.Training, j.Created, j.Actor, j.Key, j.Hash)
	case "build":
		_, err = c.ExecContext(ctx, `INSERT INTO builds(build_id,dataset_id,model_id,status,stage,mapping,strategy,scenes,observed_us,valid_until_us,created_us,actor,idem_key,request_hash)
   VALUES(?,?,?,'running','predict',?,?,?,?,?,?,?,?,?)`, j.ID, j.Data, j.Model, j.Roles, j.Spec, j.Scenes, j.At, j.Until, j.Created, j.Actor, j.Key, j.Hash)
	}
	if err != nil {
		return err
	}
	child := j.Kind + "/" + j.ID
	for _, parent := range []string{"dataset/" + j.Data, "model/" + j.Model, "model/" + j.Baseline} {
		if strings.HasSuffix(parent, "/") {
			continue
		}
		if _, err = c.ExecContext(ctx, "INSERT INTO lineage(parent,child) VALUES(?,?)", parent, child); err != nil {
			return err
		}
	}
	phase := map[string]string{"dataset": "prepare", "model": "fit", "build": "predict"}[j.Kind]
	_, err = c.ExecContext(ctx, `INSERT INTO attempts(attempt_id,resource,phase,engine,fingerprint,updated_us,state) VALUES(?,?,?,'go',?,?,'running')`, j.Attempt, child, phase, j.Hash, j.Created)
	return err
}

func one(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("INVALID_STATE")
	}
	return nil
}

// Finish 由同一写事务提交尝试和资源的终态，任何一方不再运行均回滚。
func Finish(ctx context.Context, c *sql.Conn, j Row, now int64) error {
	state := j.Status
	if state == "ready" {
		state = "succeeded"
	}
	if err := one(c.ExecContext(ctx, "UPDATE attempts SET state=?,updated_us=? WHERE attempt_id=? AND state='running'", state, now, j.Attempt)); err != nil {
		return err
	}
	if j.Status != "ready" {
		if j.Kind == "model" {
			return one(c.ExecContext(ctx, "UPDATE models SET status=?,error_code=NULLIF(?,'') WHERE model_id=? AND status='running'", j.Status, j.Failure, j.ID))
		}
		return one(c.ExecContext(ctx, "UPDATE "+tables[j.Kind]+" SET status=?,stage=?,error=NULLIF(?,'') WHERE "+j.Kind+"_id=? AND status='running'", j.Status, j.Status, j.Failure, j.ID))
	}
	switch j.Kind {
	case "dataset":
		return one(c.ExecContext(ctx, `UPDATE datasets SET status='ready',stage='ready',progress=100,digest=?,input_digest=?,report=?
   WHERE dataset_id=? AND status='running'`, j.Digest, j.Input, j.Report, j.ID))
	case "model":
		return one(c.ExecContext(ctx, "UPDATE models SET status='ready',digest=?,report=? WHERE model_id=? AND status='running'", j.Digest, j.Report, j.ID))
	default:
		return one(c.ExecContext(ctx, `UPDATE builds SET status='ready',stage='ready',progress=100,sha256=?,catalog_digest=?,catalog_complete=1,report=?
   WHERE build_id=? AND status='running'`, j.Digest, j.Catalog, j.Report, j.ID))
	}
}

// Review 更新审批状态。撤销时递归失效依赖，保留交付回执并停止受影响的现役版本。
func Review(ctx context.Context, c *sql.Conn, j Row, actor, approval string, now, expected int64) error {
	if err := one(c.ExecContext(ctx, `UPDATE models SET approval=?,reviewed_by=?,reviewed_us=? WHERE model_id=? AND digest=? AND approval=? AND status='ready'`, approval, actor, now, j.ID, j.Digest, j.Approval)); err != nil {
		return err
	}
	if approval == "revoked" {
		_, err := c.ExecContext(ctx, `WITH RECURSIVE affected(resource) AS
   (SELECT 'model/'||? UNION SELECT l.child FROM lineage l JOIN affected a ON l.parent=a.resource)
   INSERT OR IGNORE INTO invalidations(resource,reason,at_us,cleanup) SELECT resource,'MODEL_REVOKED',?,'pending' FROM affected`, j.ID, now)
		if err != nil {
			return err
		}
		if _, err = c.ExecContext(ctx, `UPDATE deliveries SET status='invalidated',updated_us=? WHERE status NOT IN ('failed','unknown','committing')
   AND 'build/'||build_id IN (SELECT resource FROM invalidations)`, now); err != nil {
			return err
		}
	}
	if err := one(c.ExecContext(ctx, `UPDATE workspace SET generation=generation+1,enabled=CASE WHEN EXISTS
 (SELECT 1 FROM invalidations WHERE resource IN ('build/'||active_id,'build/'||catalog_id)) THEN 0 ELSE enabled END
 WHERE singleton=1 AND generation=?`, expected)); err != nil {
		return err
	}
	return one(c.ExecContext(ctx, `INSERT INTO live_log(generation,action,active_id,catalog_id,enabled,actor,at_us,confirmed_digest)
  SELECT generation,?,active_id,catalog_id,enabled,?,?,? FROM workspace WHERE singleton=1`, "model_"+approval, actor, now, j.Digest))
}

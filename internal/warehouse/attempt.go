package warehouse

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync/atomic"
	"time"

	"readyrec/internal/store"
)

// ErrReconcile 表示网关无法确认唯一远端作业或其产物。禁止据此重新提交。
var ErrReconcile = errors.New("RECONCILIATION_REQUIRED")
var appID = regexp.MustCompile(`^application_[0-9]+_[0-9]+$`)

// Status 是网关按 YARN 标签查询的唯一应用状态。
type Status struct {
	RemoteID string `json:"remote_id"`
	State    string `json:"state"`
}

// Gateway 可由运维适配器替换。Lookup 必须按标签查询，不得将未知结果视为失败。
type Gateway interface {
	Start(context.Context, Job) (string, error)
	Lookup(ctx context.Context, attemptID, remoteID string) (Status, error)
	Kill(ctx context.Context, attemptID, remoteID string) error
}

// Attempt 表示持久化状态。确认成功需要 Spark 终态和域内证据同时有效。
type Attempt struct {
	ID          string `json:"attempt_id"`
	Resource    string `json:"resource"`
	Phase       string `json:"phase"`
	Fingerprint string `json:"fingerprint"`
	Status
}

func (a Attempt) done() bool {
	return slices.Contains([]string{"succeeded", "failed", "cancelled"}, a.State)
}

// Coordinator 同一控制库只允许一项在途提交。远端调用始终在事务外执行。
type Coordinator struct {
	lastChecked atomic.Pointer[string]
	Store       *store.Store
	Config      Config
	Gateway     Gateway
	Now         func() time.Time
}

func (c *Coordinator) read(ctx context.Context, id string) (Attempt, error) {
	a := Attempt{ID: id}
	err := c.Store.Read.QueryRowContext(ctx, `SELECT resource,phase,fingerprint,COALESCE(remote_id,''),state
   FROM attempts WHERE attempt_id=? AND engine='spark'`, id).Scan(&a.Resource, &a.Phase, &a.Fingerprint, &a.RemoteID, &a.State)
	return a, err
}

// record 拒绝迟到的观察覆盖其他操作已确认的远端编号或终态。
func (c *Coordinator) record(ctx context.Context, a Attempt, state Status) (Attempt, error) {
	if state.RemoteID != "" && !appID.MatchString(state.RemoteID) || a.RemoteID != "" && a.RemoteID != state.RemoteID {
		return a, ErrReconcile
	}
	err := c.Store.Write(ctx, func(tx *sql.Conn) error {
		return store.One(tx.ExecContext(ctx, `UPDATE attempts SET state=?,remote_id=NULLIF(?,''),updated_us=?
   WHERE attempt_id=? AND engine='spark' AND state=? AND COALESCE(remote_id,'')=?`, state.State, state.RemoteID, c.Now().UnixMicro(), a.ID, a.State, a.RemoteID))
	})
	if err == nil {
		a.Status = state
	}
	return a, err
}

func (c *Coordinator) uncertain(a Attempt) (Attempt, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := c.record(ctx, a, Status{a.RemoteID, "reconciling"})
	return result, errors.Join(ErrReconcile, err)
}

func freeze(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		old, readErr := metadata(context.Background(), filepath.Dir(path), filepath.Base(path), 2<<20)
		if readErr == nil && digest(old) == digest(data) {
			return nil
		}
		return invalidEvidence
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func (c *Coordinator) load(ctx context.Context, a Attempt) (Job, error) {
	raw, err := metadata(ctx, c.Config.Root, a.ID, 2<<20)
	if err != nil {
		return Job{}, err
	}
	signature, err := metadata(ctx, c.Store.Dir, filepath.Join("spark-attempts", a.ID+".sha256"), 128)
	if err != nil || string(signature) != digest(raw) {
		return Job{}, invalidEvidence
	}
	j, err := ParseJob(raw)
	if err != nil || j.Fingerprint != a.Fingerprint || j.AttemptID != a.ID || j.Owner+"/"+j.OwnerID != a.Resource || j.Phase != a.Phase {
		return Job{}, invalidEvidence
	}
	return j, nil
}

func (c *Coordinator) register(ctx context.Context, j Job, raw []byte) error {
	dir := filepath.Join(c.Store.Dir, "spark-attempts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(c.Config.Root, j.Output)); !os.IsNotExist(err) {
		return invalidEvidence
	}
	if err := freeze(filepath.Join(dir, "out-"+j.Output+".lock"), []byte(j.AttemptID)); err != nil {
		return err
	}
	if err := freeze(filepath.Join(dir, j.AttemptID+".sha256"), []byte(j.EnvelopeDigest)); err != nil {
		return err
	}
	if err := freeze(filepath.Join(c.Config.Root, j.AttemptID), raw); err != nil {
		return err
	}
	return c.Store.Write(ctx, func(tx *sql.Conn) error {
		var active, attempts int
		resource := j.Owner + "/" + j.OwnerID
		if err := eligible(ctx, tx, resource); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM attempts WHERE state IN ('registered','submitted','running','reconciling')),
    (SELECT COUNT(*) FROM attempts WHERE resource=? AND phase=? AND fingerprint=?)`, resource, j.Phase, j.Fingerprint).Scan(&active, &attempts)
		if err != nil {
			return err
		}
		if active != 0 {
			return errors.New("BUSY")
		}
		if attempts >= 3 {
			return errors.New("RETRY_LIMIT")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO attempts(attempt_id,resource,phase,engine,fingerprint,updated_us,state)
    VALUES(?,?,?,'spark',?,?,'registered')`, j.AttemptID, resource, j.Phase, j.Fingerprint, c.Now().UnixMicro())
		return err
	})
}

// Submit 在启动之前固化封套及尝试号。同号重放仅返回已有记录，未知状态由 Poll 接管。
func (c *Coordinator) Submit(ctx context.Context, raw []byte) (Attempt, error) {
	j, err := ParseJob(raw)
	if err != nil {
		return Attempt{}, err
	}
	replay := func() (Attempt, error) {
		a, err := c.read(ctx, j.AttemptID)
		if err != nil {
			return a, err
		}
		existing, err := c.load(ctx, a)
		if err != nil || existing.EnvelopeDigest != j.EnvelopeDigest {
			return Attempt{}, errors.New("IDEMPOTENCY_CONFLICT")
		}
		return a, nil
	}
	if found, err := replay(); !errors.Is(err, sql.ErrNoRows) {
		return found, err
	}
	if err := c.authorize(ctx, j); err != nil {
		return Attempt{}, err
	}
	if commands, ok := c.Gateway.(Commands); ok {
		if _, err := commands.args(j); err != nil {
			return Attempt{}, err
		}
	}
	if err := c.register(ctx, j, raw); err != nil {
		if found, e := replay(); !errors.Is(e, sql.ErrNoRows) {
			return found, e
		}
		return Attempt{}, err
	}
	a, err := c.read(ctx, j.AttemptID)
	if err != nil {
		return a, err
	}
	remote, err := c.Gateway.Start(ctx, j)
	if err != nil || !appID.MatchString(remote) {
		return c.uncertain(a)
	}
	return c.record(ctx, a, Status{remote, "submitted"})
}

// Poll 按标签核实提交、取消和失联状态。成功时在本机数据域检查每份引用。
func (c *Coordinator) Poll(ctx context.Context, id string) (Attempt, error) {
	a, err := c.read(ctx, id)
	if err != nil || a.done() {
		return a, err
	}
	state, err := c.Gateway.Lookup(ctx, id, a.RemoteID)
	if err != nil || !appID.MatchString(state.RemoteID) || a.RemoteID != "" && a.RemoteID != state.RemoteID {
		return c.uncertain(a)
	}
	switch state.State {
	case "succeeded":
		job, err := c.load(ctx, a)
		if err != nil {
			return c.uncertain(a)
		}
		var result Result
		if err = c.authorize(ctx, job); err == nil {
			if err = eligible(ctx, c.Store.Read, a.Resource); err == nil {
				result, err = c.Config.VerifyResult(ctx, job)
			}
		}
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, os.ErrNotExist) {
				return c.uncertain(a)
			}
			state.State = "failed"
			a, writeErr := c.record(ctx, a, state)
			return a, errors.Join(invalidEvidence, writeErr)
		}
		// 在成功终态前固定远端结果，即使进程在两次持久化之间退出，也只接受同一份证据。
		if err = c.pin(ctx, job, state.RemoteID, result); err != nil {
			return c.uncertain(a)
		}
	case "running", "submitted", "cancelled", "failed":
		if state.State == "submitted" && a.State == "running" {
			return a, nil
		}
	default:
		return c.uncertain(a)
	}
	return c.record(ctx, a, state)
}

// Cancel 只向匹配标签的在途作业发出停止信号。必须由后续 Poll 确认终态。
func (c *Coordinator) Cancel(ctx context.Context, id string) (Attempt, error) {
	a, err := c.Poll(ctx, id)
	if err != nil || a.done() {
		return a, err
	}
	if err = c.Gateway.Kill(ctx, a.ID, a.RemoteID); err != nil {
		return c.uncertain(a)
	}
	return c.record(ctx, a, Status{a.RemoteID, "reconciling"})
}

// Result 逐次复核授权和分片，不能凭历史成功状态直接读取变更后的产物。
func (c *Coordinator) Result(ctx context.Context, id string) (Result, error) {
	_, _, result, err := c.verified(ctx, id)
	return result, err
}

func (c *Coordinator) verified(ctx context.Context, id string) (Attempt, Job, Result, error) {
	a, err := c.read(ctx, id)
	if err != nil {
		return a, Job{}, Result{}, err
	}
	if a.State != "succeeded" || !appID.MatchString(a.RemoteID) {
		return a, Job{}, Result{}, ErrReconcile
	}
	if err := eligible(ctx, c.Store.Read, a.Resource); err != nil {
		return a, Job{}, Result{}, err
	}
	j, err := c.load(ctx, a)
	if err != nil {
		return a, Job{}, Result{}, err
	}
	if err := c.authorize(ctx, j); err != nil {
		return a, j, Result{}, err
	}
	r, err := c.Config.VerifyResult(ctx, j)
	if err != nil {
		return a, j, Result{}, err
	}
	saved, err := metadata(ctx, c.Store.Dir, proofPath(id), 4096)
	if err != nil || string(saved) != proofDigest(j, a.RemoteID, r) {
		return a, j, Result{}, invalidEvidence
	}
	return a, j, r, nil
}

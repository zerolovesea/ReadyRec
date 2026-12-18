package warehouse

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// Decision 是受信操作员执行的一次审批或指针变更。签名密钥只留在本机账本。
type Decision struct {
	Action      string `json:"action"`
	Reviewer    string `json:"reviewer"`
	At          int64  `json:"at_us"`
	Attempt     string `json:"attempt_id"`
	Fingerprint string `json:"fingerprint"`
	Manifest    string `json:"manifest_digest"`
	Digest      string `json:"result_digest"`
	Generation  int64  `json:"generation,omitempty"`
	AsOf        int64  `json:"as_of_us,omitempty"`
	Previous    string `json:"previous_attempt,omitempty"`
	Paused      bool   `json:"paused,omitempty"`
	Catalog     string `json:"catalog_attempt,omitempty"`
	CatalogAsOf int64  `json:"catalog_as_of_us,omitempty"`
	BuildFloor  int64  `json:"through_prediction_row,omitempty"`
	Signature   string `json:"signature,omitempty"`
}

const livePath = "spark-live.json"

// 目录锁排除其他进程。单进程中串行执行人工核验、撤销和指针替换。
var decisions sync.Mutex

func (c *Coordinator) signingKey(ctx context.Context, create bool) ([]byte, error) {
	const name = "spark-control.key"
	key, err := metadata(ctx, c.Store.Dir, name, 32)
	if create && errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		_, err = immutable(ctx, filepath.Join(c.Store.Dir, name), func(w io.Writer) error { _, e := w.Write(key); return e })
	}
	if err != nil || len(key) != 32 {
		return nil, invalidEvidence
	}
	return key, nil
}

func (d Decision) sign(key []byte) string {
	d.Signature = ""
	b, _ := json.Marshal(d)
	mac := hmac.New(sha256.New, key)
	mac.Write(b)
	return hex.EncodeToString(mac.Sum(nil))
}

func (c *Coordinator) decision(ctx context.Context, name string) (Decision, error) {
	var d Decision
	b, err := metadata(ctx, c.Store.Dir, name, 4096)
	if err != nil {
		return d, err
	}
	key, err := c.signingKey(ctx, false)
	if err != nil || json.Unmarshal(b, &d) != nil || !hmac.Equal([]byte(d.Signature), []byte(d.sign(key))) {
		return Decision{}, invalidEvidence
	}
	canonical, _ := json.Marshal(d)
	if string(canonical) != string(b) {
		return Decision{}, invalidEvidence
	}
	return d, nil
}

func (c *Coordinator) save(ctx context.Context, name string, d Decision) (Decision, error) {
	key, err := c.signingKey(ctx, d.Action == "approve")
	if err != nil {
		return Decision{}, err
	}
	d.Signature = d.sign(key)
	raw, err := json.Marshal(d)
	if err != nil {
		return Decision{}, err
	}
	path := filepath.Join(c.Store.Dir, name)
	if name != livePath {
		_, err = immutable(ctx, path, func(w io.Writer) error { _, err := w.Write(raw); return err })
	} else {
		err = replace(ctx, path, raw)
	}
	return d, err
}

func replace(ctx context.Context, path string, raw []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".live-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Sync(), tmp.Close(), ctx.Err()); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func approvalPath(id string) string { return filepath.Join("spark-approvals", id+".json") }
func revokePath(id string) string   { return filepath.Join("spark-revoked", id+".json") }

func (d Decision) matches(p Publication) bool {
	// 已交给读者的版本必须仍可消费。未附代次的封存证据可用于恢复前的内部核验。
	if p.Generation > 0 && (d.Paused || d.Catalog != "" || d.Action == "disable") {
		return false
	}
	return d.Attempt == p.Job.AttemptID && d.Digest == p.Result.resultDigest && d.Fingerprint == p.Job.Fingerprint && d.Manifest == p.Manifest.Digest
}

func (c *Coordinator) checkRevocation(id string) error {
	if _, err := os.Lstat(filepath.Join(c.Store.Dir, revokePath(id))); !errors.Is(err, os.ErrNotExist) {
		return invalidEvidence
	}
	return nil
}

// ModelApproved 以签名记录检查 API 资源是否仍获准使用。预测、预览和发布仍须重验完整产物。
func (c *Coordinator) ModelApproved(ctx context.Context, id, fingerprint, manifest string) bool {
	if !validID.MatchString(id) || c.checkRevocation(id) != nil {
		return false
	}
	d, err := c.decision(ctx, approvalPath(id))
	return err == nil && d.Action == "approve" && d.Attempt == id && d.Fingerprint == fingerprint && d.Manifest == manifest
}
func (c *Coordinator) approved(ctx context.Context, p Publication) error {
	if err := c.checkRevocation(p.Job.AttemptID); err != nil {
		return err
	}
	d, err := c.decision(ctx, approvalPath(p.Job.AttemptID))
	if err != nil || d.Action != "approve" || !d.matches(p) {
		return errors.New("MODEL_NOT_APPROVED")
	}
	return nil
}

// Review 执行一次受信人工操作。撤销只依赖原审批记录，即使训练数据已过期也能撤销。
func (c *Coordinator) Review(ctx context.Context, action, id, reviewer string) (Decision, error) {
	return c.ReviewGeneration(ctx, action, id, reviewer, 0)
}

// ReviewGeneration 用同一签名指针接收工作区代次。0 只供独立命令自动递增。
func (c *Coordinator) ReviewGeneration(ctx context.Context, action, id, reviewer string, generation int64) (Decision, error) {
	decisions.Lock()
	defer decisions.Unlock()
	if !validID.MatchString(reviewer) || !validID.MatchString(id) && !(id == "" && action == "rollback") {
		return Decision{}, invalidJob
	}
	d := Decision{Action: action, Reviewer: reviewer, Attempt: id, At: c.Now().UnixMicro()}
	switch action {
	case "approve":
		p, err := c.sealed(ctx, id, "fit")
		if err != nil {
			return Decision{}, err
		}
		if err := c.checkModel(ctx, p); err != nil {
			return Decision{}, err
		}
		if _, err := os.Lstat(filepath.Join(c.Store.Dir, revokePath(id))); !errors.Is(err, os.ErrNotExist) {
			return Decision{}, invalidEvidence
		}
		if prev, err := c.decision(ctx, approvalPath(id)); err == nil && prev.matches(p) && prev.Action == action {
			return prev, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return Decision{}, invalidEvidence
		}
		d.Manifest, d.Digest, d.Fingerprint = p.Manifest.Digest, p.Result.resultDigest, p.Job.Fingerprint
		return c.save(ctx, approvalPath(id), d)
	case "revoke":
		prev, err := c.decision(ctx, approvalPath(id))
		if err != nil || prev.Action != "approve" || prev.Attempt != id {
			return Decision{}, invalidEvidence
		}
		if old, err := c.decision(ctx, revokePath(id)); err == nil && old.Action == action && old.Attempt == id {
			return old, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return Decision{}, invalidEvidence
		}
		d.Manifest, d.Digest, d.Fingerprint = prev.Manifest, prev.Digest, prev.Fingerprint
		return c.save(ctx, revokePath(id), d)
	case "publish", "rollback", "disable", "resume", "refresh":
		prev, err := c.decision(ctx, livePath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Decision{}, err
		}
		if err == nil && prev.Action != "publish" && prev.Action != "rollback" && prev.Action != "disable" && prev.Action != "resume" && prev.Action != "refresh" {
			return Decision{}, invalidEvidence
		}
		if generation > 0 && prev.Generation == generation && prev.Action == action && prev.Attempt == id {
			return prev, nil
		}
		if generation < 0 || generation > 0 && generation <= prev.Generation {
			return Decision{}, invalidEvidence
		}
		managed := generation > 0
		paused := prev.Paused || prev.Action == "disable"
		if !managed {
			generation = prev.Generation + 1
		}
		if action == "disable" || action == "resume" || action == "refresh" {
			if prev.Attempt != id || action == "resume" && (!paused || prev.Catalog != "") || action == "disable" && paused {
				return Decision{}, invalidEvidence
			}
			if action == "resume" || action == "refresh" && !paused {
				fresh, err := c.release(ctx, id)
				if err != nil || !prev.matches(fresh) {
					return Decision{}, invalidEvidence
				}
			}
			prev.Paused = action == "disable" || action == "refresh" && paused
			prev.Action, prev.Generation, prev.At, prev.Reviewer = action, generation, d.At, reviewer
			return c.save(ctx, livePath, prev)
		}
		if action == "rollback" {
			if prev.Previous == "" || id != "" && id != prev.Previous {
				return Decision{}, invalidEvidence
			}
			// 纯主体工作区保留最新目录。回退后的旧池只用于审计，
			// 不得通过恢复开关或交付接口重新消费。
			current, e := c.release(ctx, prev.Attempt)
			if e != nil || !prev.matches(current) {
				return Decision{}, invalidEvidence
			}
			d.Paused, d.Catalog, d.CatalogAsOf = true, prev.Attempt, current.Job.AsOf.UnixMicro()
			if err := c.Store.Read.QueryRowContext(ctx, `SELECT COALESCE(MAX(rowid),0) FROM attempts
				WHERE engine='spark' AND phase='predict'`).Scan(&d.BuildFloor); err != nil || d.BuildFloor == 0 {
				return Decision{}, invalidEvidence
			}
			id = prev.Previous
			d.Attempt = id
		}
		if action == "publish" && !c.afterRollback(ctx, id, prev.BuildFloor) {
			return Decision{}, invalidEvidence
		}
		p, err := c.release(ctx, id)
		if err != nil {
			return Decision{}, err
		}
		if prev.matches(p) {
			return prev, nil
		}
		d.Generation, d.AsOf = generation, p.Job.AsOf.UnixMicro()
		if action == "publish" {
			// 旧指针未带业务时点时，从原始封套取得。普通发布不能绕过显式回退。
			if prev.Attempt != "" {
				previous := max(prev.AsOf, prev.CatalogAsOf)
				if previous == 0 {
					old, err := c.read(ctx, prev.Attempt)
					if err != nil {
						return Decision{}, err
					}
					job, err := c.load(ctx, old)
					if err != nil {
						return Decision{}, err
					}
					previous = job.AsOf.UnixMicro()
				}
				if d.AsOf < previous {
					return Decision{}, invalidEvidence
				}
			}
			if !managed || prev.AsOf == d.AsOf {
				d.Previous = prev.Attempt
			}
			d.Paused, d.BuildFloor = paused, prev.BuildFloor
		}
		d.Manifest, d.Digest, d.Fingerprint = p.Manifest.Digest, p.Result.resultDigest, p.Job.Fingerprint
		return c.save(ctx, livePath, d)
	default:
		return Decision{}, invalidJob
	}
}

// 回退时冻结预测尝试的登记顺序。旧名单即使重新封存也不能当作新预测。
func (c *Coordinator) afterRollback(ctx context.Context, attempt string, floor int64) bool {
	if floor == 0 {
		return true
	}
	var fresh bool
	err := c.Store.Read.QueryRowContext(ctx, `SELECT rowid>? FROM attempts
		WHERE engine='spark' AND phase='predict' AND attempt_id=?`, floor, attempt).Scan(&fresh)
	return err == nil && fresh
}

func (c *Coordinator) previewAllowed(ctx context.Context, attempt string) bool {
	d, err := c.decision(ctx, livePath)
	return errors.Is(err, os.ErrNotExist) || err == nil && c.afterRollback(ctx, attempt, d.BuildFloor)
}

// PausedAt 检查未启用的管理端工作区和签名指针仍绑定同一版名单及目录。
func (c *Coordinator) PausedAt(ctx context.Context, attempt, catalog string, generation int64) bool {
	decisions.Lock()
	defer decisions.Unlock()
	d, err := c.decision(ctx, livePath)
	return err == nil && (d.Paused || d.Action == "disable") && d.Generation == generation && d.Attempt == attempt && d.Catalog == catalog
}

// CheckPrediction 在控制端将资源标为 ready 前核验策略和结果，不改变审批或发布指针。
func (c *Coordinator) CheckPrediction(ctx context.Context, id string, expected Strategy) error {
	p, err := c.release(ctx, id)
	if err != nil {
		return err
	}
	if p.Strategy != expected {
		return invalidEvidence
	}
	return nil
}

func (c *Coordinator) release(ctx context.Context, id string) (Publication, error) {
	p, err := c.sealed(ctx, id, "predict")
	if err != nil {
		return Publication{}, err
	}
	var sc scope
	if err := c.document(ctx, p.Job, "scope", &sc); err != nil || p.Manifest.Rows["coverage"] != sc.Rows {
		return Publication{}, ErrCoverage
	}
	if err := c.walk(ctx, p, "", nil); err != nil {
		return Publication{}, err
	}
	var grant permission
	if err := c.document(ctx, p.Job, "grant", &grant); err != nil {
		return Publication{}, err
	}
	p.Purpose, p.ValidUntil = grant.Purpose, grant.Until
	if c.Config.Expires.Before(p.ValidUntil) {
		p.ValidUntil = c.Config.Expires
	}
	if !p.ValidUntil.After(c.Now()) {
		return Publication{}, invalidEvidence
	}
	return p, nil
}

// Published 读取本地人工发布指针。每次重验原始证据和审批，撤销后不再返回旧构建。
func (c *Coordinator) Published(ctx context.Context) (Publication, error) {
	decisions.Lock()
	defer decisions.Unlock()
	d, err := c.decision(ctx, livePath)
	if err != nil {
		return Publication{}, err
	}
	if d.Paused || d.Catalog != "" || d.Action != "publish" && d.Action != "rollback" && d.Action != "resume" && d.Action != "refresh" || d.Generation < 1 {
		return Publication{}, invalidEvidence
	}
	p, err := c.release(ctx, d.Attempt)
	if err != nil {
		return Publication{}, err
	}
	if !d.matches(p) {
		return Publication{}, invalidEvidence
	}
	p.Generation, p.Reviewer = d.Generation, d.Reviewer
	return p, nil
}

// Package handoff 将人工发布的 Spark 课程名单交给已登记目标，不向调用方暴露主体或物理路径。
package handoff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"readyrec/internal/sink"
	"readyrec/internal/warehouse"
)

var (
	ErrDenied  = errors.New("交付资格、审批或目标不匹配")
	ErrPending = errors.New("接收端提交待核实，请使用相同参数查询回执")
	deliveryID = regexp.MustCompile("^delivery_[a-f0-9]{64}$")
	replayRoot = regexp.MustCompile("^readyrec-[a-f0-9]{24}$")
)

// 唯一写进程持有控制目录的独占锁。即便发送后断电，也只能按同一交付号查收。
type source interface {
	Published(context.Context) (warehouse.Publication, error)
	Walk(context.Context, warehouse.Publication, func(int, string, []string, []string) error) error
}
type receiver interface {
	ConfigHash(string) string
	Allowed(sink.Spec) bool
	ReplayTarget(string, string) bool
	Commit(context.Context, string, sink.Batch) (string, error)
	Lookup(context.Context, sink.Batch) (string, error)
}

type Request struct {
	Attempt    string
	Generation int64
	Sink       string
	Date       string
	Mode       string
	// TopK 为零时沿用已发布名单的 K，保持独立命令的默认行为。
	TopK           int
	HiveDateFormat string
	// BeforeCommit 供管理服务在远端调用前复核资格并持久化行数和摘要。
	// 回执查询不再触发此回调。
	BeforeCommit func(context.Context, sink.Batch) error
}

type Receipt struct {
	ID                 string `json:"delivery_id"`
	Generation         int64  `json:"generation"`
	TopK               int    `json:"top_k,omitempty"`
	Keys               int    `json:"keys"`
	Empty              int    `json:"empty"`
	Rows               int    `json:"row_count"`
	Digest             string `json:"digest"`
	Remote             string `json:"receipt,omitempty"`
	ReconciliationOnly bool   `json:"reconciliation_only,omitempty"`
}

// Deliver 只接受由本机发布指针、部署登记和显式代次共同确定的目标。
func Deliver(ctx context.Context, c *warehouse.Coordinator, registry *sink.Registry, req Request) (Receipt, error) {
	if os.Getenv("RR_SUBJECT_EXPORT") != "true" || registry == nil {
		return Receipt{}, ErrDenied
	}
	return run(ctx, c, registry, filepath.Join(c.Store.Dir, "spark-deliveries"), c.Config.WorkerRoot, req)
}

func run(ctx context.Context, src source, dest receiver, dir, worker string, req Request) (Receipt, error) {
	var out Receipt
	pub, err := src.Published(ctx)
	if err != nil || req.Generation < 1 || pub.Generation != req.Generation || pub.Job.AttemptID != req.Attempt || pub.Job.AsOf.IsZero() || req.Date != pub.Job.AsOf.Format(time.DateOnly) || !pub.ValidUntil.After(time.Now()) {
		return out, ErrDenied
	}
	switch pub.Purpose {
	case "public_replay":
		if !replayRoot.MatchString(worker) || req.Mode != "append" || !dest.ReplayTarget(req.Sink, worker+"/deliveries") {
			return out, ErrDenied
		}
	case "recommendation":
	default:
		return out, ErrDenied
	}
	if !pub.Strategy.Valid() || req.TopK < 0 || req.TopK > pub.Strategy.TopK {
		return out, ErrDenied
	}
	k := req.TopK
	if k == 0 {
		k = pub.Strategy.TopK
	}
	spec := sink.Spec{HiveDateFormat: req.HiveDateFormat, Sink: req.Sink, Mode: req.Mode, By: "subject", Scene: "home", K: k, Date: req.Date, Build: pub.Job.OwnerID, Generation: pub.Generation}
	if !dest.Allowed(spec) || dest.ConfigHash(req.Sink) == "" {
		return out, ErrDenied
	}
	// 交付号不含易变的连接配置。目标登记改变时拒绝复用旧意图，也不另起一次提交。
	key, _ := json.Marshal([]any{pub.Job.Fingerprint, pub.Manifest.Digest, spec})
	batch := sink.Batch{ID: fmt.Sprintf("delivery_%x", sha256.Sum256(key)), Spec: spec, Until: pub.ValidUntil.UTC(), ConfigHash: dest.ConfigHash(req.Sink)}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return out, err
	}
	if req.BeforeCommit == nil {
		// 独立命令持有控制库独占锁，不经过管理服务的目标级未决索引。
		if pending, err := checkTarget(ctx, dir, batch); err != nil {
			return pending, err
		}
	}
	temp, err := os.MkdirTemp(dir, ".stage-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(temp)
	local := sink.Local{Root: temp}
	// 原始结果须与封存全量一致，交付覆盖中的数量按逐主体截断后的结果重算。
	var sourceRows, outputRows int64
	err = local.Stage(ctx, &batch, func(emit sink.Emit) error {
		return src.Walk(ctx, pub, func(_ int, id string, items, reasons []string) error {
			if len(items) != len(reasons) || len(items) > pub.Strategy.TopK {
				return ErrDenied
			}
			n := min(k, len(items))
			sourceRows += int64(len(items))
			outputRows += int64(n)
			return emit(id, items[:n], reasons[:n])
		})
	})
	if err != nil || int64(batch.Keys) != pub.Manifest.Rows["coverage"] || sourceRows != pub.Manifest.Rows["results"] || int64(batch.Rows) != outputRows {
		return out, ErrDenied
	}
	latest, err := src.Published(ctx)
	if err != nil || latest.Strategy != pub.Strategy || latest.Generation != pub.Generation || latest.Job.AttemptID != req.Attempt || latest.Manifest.Digest != pub.Manifest.Digest || !latest.ValidUntil.Equal(pub.ValidUntil) || !batch.Until.After(time.Now()) {
		return out, ErrDenied
	}
	// 先绑定不可变目标。提交意图独立落盘，只有接收方明确拒绝时才允许原号重试。
	if _, err = freeze(dir, batch.ID+".intent", batch); err != nil {
		return out, err
	}
	first, err := freeze(dir, batch.ID+".json", batch)
	if err != nil {
		return out, err
	}
	if !first {
		return confirm(ctx, dest, dir, batch)
	}
	if req.BeforeCommit != nil {
		if err := req.BeforeCommit(ctx, batch); err != nil {
			if os.Remove(filepath.Join(dir, batch.ID+".json")) != nil {
				return Receipt{ID: batch.ID}, ErrPending
			}
			return Receipt{ID: batch.ID}, err
		}
	}
	receipt, err := dest.Commit(ctx, temp, batch)
	if errors.Is(err, sink.ErrRejected) {
		if e := os.Remove(filepath.Join(dir, batch.ID+".json")); e != nil {
			return Receipt{ID: batch.ID}, ErrPending
		}
		return Receipt{ID: batch.ID}, sink.ErrRejected
	}
	return record(dir, batch, receipt, err)
}

// Lookup 只核对原投递是否完成。即使名单已失效，也不重新取名单、发布或投递。
func Lookup(ctx context.Context, registry *sink.Registry, ledger, id string) (Receipt, error) {
	if registry == nil {
		return Receipt{}, ErrDenied
	}
	return lookup(ctx, registry, filepath.Join(ledger, "spark-deliveries"), id)
}

func lookup(ctx context.Context, dest receiver, dir, id string) (Receipt, error) {
	batch, err := pinned(dir, id)
	if err != nil || batch.ConfigHash != dest.ConfigHash(batch.Spec.Sink) || !dest.Allowed(batch.Spec) {
		return Receipt{}, ErrDenied
	}
	out, err := confirm(ctx, dest, dir, batch)
	out.ReconciliationOnly = true
	return out, err
}

func pinned(dir, id string) (sink.Batch, error) {
	if !deliveryID.MatchString(id) {
		return sink.Batch{}, ErrDenied
	}
	var batch sink.Batch
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil || len(data) > 65536 || json.Unmarshal(data, &batch) != nil || batch.ID != id || batch.Spec.By != "subject" || batch.ConfigHash == "" || batch.Spec.Sink == "" || batch.Spec.K < 1 || batch.Spec.K > 20 {
		return sink.Batch{}, ErrDenied
	}
	pin, err := os.ReadFile(filepath.Join(dir, id+".intent"))
	if err != nil || !bytes.Equal(pin, data) {
		return sink.Batch{}, ErrDenied
	}
	return batch, nil
}

// checkTarget 允许同号查收，禁止通过更换 K 或代次绕过同目标未决提交。
func checkTarget(ctx context.Context, dir string, next sink.Batch) (Receipt, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return Receipt{}, err
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return Receipt{}, err
		}
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || id == next.ID {
			continue
		}
		prev, err := pinned(dir, id)
		if err != nil {
			return Receipt{}, err
		}
		if prev.Spec.Sink != next.Spec.Sink {
			continue
		}
		var got Receipt
		raw, err := os.ReadFile(filepath.Join(dir, id+".receipt"))
		if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &got) != nil || got.Remote == "" || !matches(raw, receiptFor(prev, got.Remote)) {
			return Receipt{ID: id, TopK: prev.Spec.K}, ErrPending
		}
	}
	return Receipt{}, nil
}

func confirm(ctx context.Context, dest receiver, dir string, batch sink.Batch) (Receipt, error) {
	receipt, err := dest.Lookup(ctx, batch)
	return record(dir, batch, receipt, err)
}

func receiptFor(batch sink.Batch, remote string) Receipt {
	return Receipt{ID: batch.ID, Generation: batch.Spec.Generation, TopK: batch.Spec.K, Keys: batch.Keys, Empty: batch.Empty, Rows: batch.Rows, Digest: batch.Digest, Remote: remote}
}

func matches(raw []byte, want Receipt) bool {
	expected, _ := json.Marshal(want)
	if bytes.Equal(raw, expected) {
		return true
	}
	// 历史回执未冗余记录 K。仅允许其余字节完全相同，K 从已核对的原始意图读取。
	want.TopK = 0
	legacy, _ := json.Marshal(want)
	return bytes.Equal(raw, legacy)
}

func record(dir string, batch sink.Batch, receipt string, err error) (Receipt, error) {
	if err != nil || receipt == "" {
		return Receipt{ID: batch.ID}, ErrPending
	}
	out := receiptFor(batch, receipt)
	if _, err = freeze(dir, batch.ID+".receipt", out); err != nil {
		old, readErr := os.ReadFile(filepath.Join(dir, batch.ID+".receipt"))
		if !errors.Is(err, ErrDenied) || readErr != nil || !matches(old, out) {
			return Receipt{ID: batch.ID}, ErrPending
		}
	}
	return out, nil
}

// freeze 在同卷独占创建并同步父目录。已存在时逐字节对账。
func freeze(dir, name string, doc any) (bool, error) {
	raw, err := json.Marshal(doc)
	if err != nil {
		return false, err
	}
	f, err := os.CreateTemp(dir, ".record-")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return false, err
	}
	path := filepath.Join(dir, name)
	if err = os.Link(f.Name(), path); errors.Is(err, os.ErrExist) {
		old, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(old, raw) {
			return false, ErrDenied
		}
		return false, nil
	} else if err != nil {
		return false, err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return false, err
	}
	return true, errors.Join(parent.Sync(), parent.Close())
}

// PreviewHive 仅通过已封存的请求、交付意图和签收记录定位目标分区。
func PreviewHive(ctx context.Context, registry *sink.Registry, ledger, id string, spec sink.Spec, remote, digest string, rows int) (map[string]any, error) {
	dir := filepath.Join(ledger, "spark-deliveries")
	b, err := pinned(dir, id)
	if err != nil || b.Spec != spec || b.Digest != digest || b.Rows != rows || !b.Until.After(time.Now()) ||
		registry == nil || registry.ConfigHash(spec.Sink) != b.ConfigHash || os.Getenv("RR_SUBJECT_EXPORT") != "true" {
		return nil, ErrDenied
	}
	raw, err := os.ReadFile(filepath.Join(dir, id+".receipt"))
	if err != nil || !matches(raw, receiptFor(b, remote)) {
		return nil, ErrDenied
	}
	return registry.PreviewHive(ctx, b, remote)
}

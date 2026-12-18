package handoff

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"readyrec/internal/sink"
	"readyrec/internal/warehouse"
)

const scope = "readyrec-111111111111111111111111"

type fixture struct {
	warehouse.Publication
	reject           bool
	commits, lookups int
	lose, change     bool
	changeK          bool
	hash             string
	items, reasons   []string
	check            func(string, sink.Batch)
}

func newFixture() *fixture {
	p := warehouse.Publication{
		Strategy: warehouse.DefaultStrategy(),
		Purpose:  "public_replay", ValidUntil: time.Now().Add(time.Hour), Generation: 4,
		Job:      warehouse.Job{AsOf: time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("east", 28800)), AttemptID: "prediction", OwnerID: "build", Fingerprint: "a"},
		Manifest: warehouse.SealReport{Digest: "b", Rows: map[string]int64{"coverage": 2, "results": 1}},
	}
	return &fixture{Publication: p, hash: "c", items: []string{"A"}, reasons: []string{"ITEM_CF"}}
}
func (f *fixture) Published(context.Context) (warehouse.Publication, error) {
	return f.Publication, nil
}
func (f *fixture) Walk(_ context.Context, _ warehouse.Publication, emit func(int, string, []string, []string) error) error {
	if err := emit(0, "x", nil, nil); err != nil {
		return err
	}
	if f.change {
		f.Generation++
	}
	if f.changeK {
		f.Strategy.TopK++
	}
	return emit(1, "y", f.items, f.reasons)
}
func (f *fixture) ConfigHash(string) string { return f.hash }
func (f *fixture) Allowed(s sink.Spec) bool {
	return s.By == "subject" && s.K > 0 && s.K <= 20 && s.Scene == "home" && s.Sink == "test"
}
func (f *fixture) ReplayTarget(_ string, path string) bool { return path == scope+"/deliveries" }
func (f *fixture) Commit(_ context.Context, root string, b sink.Batch) (string, error) {
	f.commits++
	if f.reject {
		return "", sink.ErrRejected
	}
	if _, err := (sink.Local{Root: root}).Commit(b); err != nil {
		return "", err
	}
	if f.check != nil {
		f.check(root, b)
	}
	if f.lose {
		return "", errors.New("remote commit timed out")
	}
	return "signed", nil
}
func (f *fixture) Lookup(context.Context, sink.Batch) (string, error) {
	f.lookups++
	return "signed", nil
}

var request = Request{Attempt: "prediction", Generation: 4, Sink: "test", Date: "2026-01-01", Mode: "append"}

func TestTruncatePerSubject(t *testing.T) {
	f, dir := newFixture(), t.TempDir()
	f.Strategy.TopK = 3
	f.Manifest.Rows["results"] = 3
	f.items = []string{"B", "A", "C"}
	f.reasons = []string{"CONTENT", "ITEM_CF", "POPULAR"}
	req := request
	full, err := run(t.Context(), f, f, dir, scope, req)
	if err != nil || full.TopK != 3 || full.Rows != 3 {
		t.Fatal(full, err)
	}
	f.check = func(root string, b sink.Batch) {
		read := func(name string) [][]string {
			data, err := os.Open(filepath.Join(root, b.ID, name))
			if err != nil {
				t.Fatal(err)
			}
			defer data.Close()
			rows, err := csv.NewReader(data).ReadAll()
			if err != nil {
				t.Fatal(err)
			}
			return rows[1:]
		}
		rows, coverage := read("result.csv"), read("coverage.csv")
		if b.Spec.K != 2 || len(rows) != 2 || !reflect.DeepEqual(rows[0][3:7], []string{"y", "B", "1", "CONTENT"}) ||
			!reflect.DeepEqual(rows[1][3:7], []string{"y", "A", "2", "ITEM_CF"}) ||
			!reflect.DeepEqual(coverage, [][]string{{"x", "0"}, {"y", "2"}}) {
			t.Fatal(b, rows, coverage)
		}
	}
	req.TopK = 2
	part, err := run(t.Context(), f, f, dir, scope, req)
	if err != nil || part.TopK != 2 || part.Rows != 2 || part.Keys != 2 || part.Empty != 1 || part.ID == full.ID || part.Digest == full.Digest {
		t.Fatal(part, err)
	}
	if replay, err := run(t.Context(), f, f, dir, scope, req); err != nil || replay != part || f.commits != 2 || f.lookups != 1 {
		t.Fatal(replay, err)
	}
	if replay, err := lookup(t.Context(), f, dir, part.ID); err != nil || replay.TopK != 2 || !replay.ReconciliationOnly || replay.Digest != part.Digest || f.commits != 2 {
		t.Fatal(replay, err)
	}
	// 不得用截断后的数量替代对完整上游封存的校验。
	f.Manifest.Rows["results"] = 2
	if _, err := run(t.Context(), f, f, dir, scope, req); !errors.Is(err, ErrDenied) || f.lookups != 2 {
		t.Fatal(err)
	}
	f.Manifest.Rows["results"] = 3
	f.reasons = f.reasons[:2]
	if _, err := run(t.Context(), f, f, dir, scope, req); !errors.Is(err, ErrDenied) || f.lookups != 2 {
		t.Fatal(err)
	}
}

func TestDeliveryKBoundsAndLegacyReceipt(t *testing.T) {
	f, dir := newFixture(), t.TempDir()
	f.Strategy.TopK = 3
	req := request
	for _, k := range []int{-1, 4} {
		req.TopK = k
		if _, err := run(t.Context(), f, f, dir, scope, req); !errors.Is(err, ErrDenied) || f.commits != 0 {
			t.Fatal(k, err)
		}
	}
	full, err := run(t.Context(), f, f, dir, scope, request)
	if err != nil {
		t.Fatal(err)
	}
	legacy := full
	legacy.TopK = 0
	raw, _ := json.Marshal(legacy)
	path := filepath.Join(dir, full.ID+".receipt")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	req.TopK = 3
	if got, err := run(t.Context(), f, f, dir, scope, req); err != nil || got != full || f.commits != 1 {
		t.Fatal(got, err)
	}
	legacy.TopK = 1
	raw, _ = json.Marshal(legacy)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := lookup(t.Context(), f, dir, full.ID); !errors.Is(err, ErrPending) || f.commits != 1 {
		t.Fatal("错误 K 的回执不得认领", err)
	}
}

func TestFrozenK(t *testing.T) {
	f, dir := newFixture(), t.TempDir()
	f.Strategy.TopK = 7
	req := request
	req.BeforeCommit = func(ctx context.Context, b sink.Batch) error {
		if b.Spec.K != 7 {
			t.Fatal("different K in commit", b.Spec.K)
		}
		return nil
	}
	if _, err := run(t.Context(), f, f, dir, scope, req); err != nil || f.commits != 1 {
		t.Fatal(err)
	}
	f.changeK = true
	if _, err := run(t.Context(), f, f, dir, scope, req); !errors.Is(err, ErrDenied) || f.commits != 1 || f.lookups != 0 {
		t.Fatal("changed K accepted", err, f.commits, f.lookups)
	}
}

func TestUnknownCommitOnlyReconciles(t *testing.T) {
	f, dir := newFixture(), t.TempDir()
	f.lose = true
	if _, err := run(t.Context(), f, f, dir, scope, request); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		r, err := run(t.Context(), f, f, dir, scope, request)
		if err != nil || r.Keys != 2 || r.Empty != 1 || r.Rows != 1 || r.Remote != "signed" || f.commits != 1 || f.lookups != i+1 {
			t.Fatal(r, err)
		}
	}
	f.hash = "changed"
	if _, err := run(t.Context(), f, f, dir, scope, request); !errors.Is(err, ErrDenied) || f.commits != 1 || f.lookups != 2 {
		t.Fatal(err)
	}
}

func TestUnknownBlocksOtherKUntilLookup(t *testing.T) {
	f, dir := newFixture(), t.TempDir()
	f.lose = true
	req := request
	req.TopK = 3
	pending, err := run(t.Context(), f, f, dir, scope, req)
	if !errors.Is(err, ErrPending) || pending.ID == "" {
		t.Fatal(pending, err)
	}
	f.lose = false
	req.TopK = 2
	if got, err := run(t.Context(), f, f, dir, scope, req); !errors.Is(err, ErrPending) || got.ID != pending.ID || got.TopK != 3 || f.commits != 1 || f.lookups != 0 {
		t.Fatal("未决同目标不允许更换 K 再次提交", got, err)
	}
	if got, err := checkTarget(t.Context(), dir, sink.Batch{Spec: sink.Spec{Sink: "other"}}); err != nil {
		t.Fatal("未决状态不应锁住其他目标", got, err)
	}
	found, err := lookup(t.Context(), f, dir, pending.ID)
	if err != nil || found.TopK != 3 || f.lookups != 1 || f.commits != 1 {
		t.Fatal(found, err)
	}
	sent, err := run(t.Context(), f, f, dir, scope, req)
	if err != nil || sent.ID == found.ID || sent.Digest == found.Digest || sent.TopK != 2 || f.commits != 2 {
		t.Fatal("即便实发行数相同也要按交付 K 区分交付和摘要", sent, err)
	}
}

func TestPrivateReplayAndPublicationGate(t *testing.T) {
	for _, cause := range []string{"stale", "expired", "changed", "wrong-scope", "missing-coverage", "purpose"} {
		t.Run(cause, func(t *testing.T) {
			f, worker := newFixture(), scope
			switch cause {
			case "stale":
				f.Generation++
			case "expired":
				f.ValidUntil = time.Now().Add(-time.Second)
			case "changed":
				f.change = true
			case "wrong-scope":
				worker = "production"
			case "missing-coverage":
				f.Manifest.Rows["coverage"]++
			case "purpose":
				f.Purpose = "fixture"
			}
			if _, err := run(t.Context(), f, f, t.TempDir(), worker, request); !errors.Is(err, ErrDenied) || f.commits != 0 || f.lookups != 0 {
				t.Fatal(err)
			}
		})
	}
}

func TestBoundDateAndReadOnlyReceipt(t *testing.T) {
	f, dir := newFixture(), t.TempDir()
	bad := request
	bad.Date = "2025-12-31"
	if _, err := run(t.Context(), f, f, dir, scope, bad); !errors.Is(err, ErrDenied) || f.commits != 0 {
		t.Fatal(err)
	}
	f.reject = true
	rejected, err := run(t.Context(), f, f, dir, scope, request)
	if !errors.Is(err, sink.ErrRejected) {
		t.Fatal(err)
	}
	if _, err = lookup(t.Context(), f, dir, rejected.ID); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	f.reject = false
	f.lose = true
	pending, err := run(t.Context(), f, f, dir, scope, request)
	if !errors.Is(err, ErrPending) || pending.ID != rejected.ID || f.commits != 2 {
		t.Fatal(pending, err)
	}
	f.Generation++
	f.ValidUntil = time.Now().Add(-time.Minute)
	r, err := lookup(t.Context(), f, dir, pending.ID)
	if err != nil || !r.ReconciliationOnly || r.Generation != 4 || r.Rows != 1 || f.lookups != 1 || f.commits != 2 {
		t.Fatal(r, err)
	}
	f.hash = "different"
	if _, err = lookup(t.Context(), f, dir, pending.ID); !errors.Is(err, ErrDenied) || f.lookups != 1 {
		t.Fatal(err)
	}
}

func TestBeforeCommitGuardAndReadOnlyLookup(t *testing.T) {
	f, dir := newFixture(), t.TempDir()
	q := request
	q.BeforeCommit = func(ctx context.Context, b sink.Batch) error {
		if b.Rows != 1 || len(b.Digest) != 64 || b.Spec.Generation != q.Generation || b.Keys != 2 {
			t.Fatal(b)
		}
		return ErrDenied
	}
	if _, err := run(t.Context(), f, f, dir, scope, q); !errors.Is(err, ErrDenied) || f.commits != 0 || f.lookups != 0 {
		t.Fatal(err, f.commits, f.lookups)
	}
	count := 0
	q.BeforeCommit = func(ctx context.Context, b sink.Batch) error {
		count++
		return nil
	}
	for i := 0; i < 2; i++ {
		if _, err := run(t.Context(), f, f, dir, scope, q); err != nil {
			t.Fatal(err)
		}
	}
	if count != 1 || f.commits != 1 || f.lookups != 1 {
		t.Fatal(count, f.commits, f.lookups)
	}
}

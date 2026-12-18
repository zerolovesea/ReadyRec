package sink

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
)

func mounted(t *testing.T) (*Registry, string, string) {
	t.Helper()
	root := t.TempDir()
	private := t.TempDir()
	file := filepath.Join(private, "mount.json")
	raw, err := json.Marshal(map[string]string{"mount_path": root})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RR_SINK_ARCHIVE_FILE", file)
	config := filepath.Join(private, "sinks.yaml")
	const template = `sinks:
  archive:
    driver: hdfs
    connection_ref: archive
    modes: [append]
    by: [subject]
    scenes: [home]
    max_k: 20
`
	if err = os.WriteFile(config, []byte(template), 0600); err != nil {
		t.Fatal(err)
	}
	registry, err := OpenRegistry(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	return registry, root, config
}

func stageHDFS(t *testing.T, reg *Registry, dir, id string, generation int64) Batch {
	t.Helper()
	b := Batch{ID: id, ConfigHash: reg.ConfigHash("archive"), CatalogID: "catalog",
		Spec: Spec{Sink: "archive", Mode: "append", By: "subject", Scene: "home", K: 20, Date: "2026-12-15", Build: "build", Generation: generation}, Until: time.Now().Add(time.Hour).UTC()}
	return stageHDFSKeys(t, dir, b, "001")
}

func stageHDFSKeys(t *testing.T, dir string, b Batch, emptyKey string) Batch {
	t.Helper()
	err := (Local{Root: dir}).Stage(t.Context(), &b, func(emit Emit) error {
		if err := emit(emptyKey, nil, nil); err != nil {
			return err
		}
		for i := 0; i < 1400; i++ {
			if err := emit(fmt.Sprintf("%04d", i), []string{"001", "1", "003"}, []string{"ITEM_CF", "INTEREST_MATCH", "POPULAR"}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// 两次封存只改变空键。两份结果表完全相同，远端版本自身也能通过所有文件核验。
func checkFrozenCoverage(t *testing.T, r *Registry, b Batch) {
	t.Helper()
	different := stageHDFSKeys(t, t.TempDir(), Batch{
		ID: b.ID, Spec: b.Spec, ConfigHash: b.ConfigHash, CatalogID: b.CatalogID, Until: b.Until,
	}, "different-empty-key")
	if different.Digest != b.Digest || different.Coverage == b.Coverage || different.Keys != b.Keys || different.Empty != b.Empty {
		t.Fatal("未构造出仅空键不同的交付批次")
	}
	if got, err := r.Lookup(t.Context(), different); got != "" || !errors.Is(err, errUnknown) {
		t.Fatal("空键不同仍签收", got, err)
	}
	if got, err := r.Lookup(t.Context(), b); got == "" || err != nil {
		t.Fatal("原始交付意图无法签收", err)
	}
}

func TestHDFSCommitAndLookup(t *testing.T) {
	r, remote, _ := mounted(t)
	local := t.TempDir()
	b := stageHDFS(t, r, local, "daily_1", 7)
	ctx := t.Context()
	ack, err := r.Commit(ctx, local, b)
	if err != nil || !strings.HasPrefix(ack, "hdfs-") {
		t.Fatal("commit", ack, err)
	}
	if replay, err := r.Commit(ctx, local, b); err != nil || ack != replay {
		t.Fatal("replay", replay, err)
	}
	checkFrozenCoverage(t, r, b)
	for _, mutate := range []func(*Batch){
		func(batch *Batch) { batch.Keys++ },
		func(batch *Batch) { batch.Empty++ },
		func(batch *Batch) { batch.CatalogID = "other" },
		func(batch *Batch) { batch.Until = batch.Until.Add(time.Second) },
		func(batch *Batch) { batch.Coverage = "" },
	} {
		bad := b
		mutate(&bad)
		if receipt, err := r.Lookup(ctx, bad); receipt != "" || !errors.Is(err, errUnknown) {
			t.Fatal("交付意图不匹配仍签收", receipt, err)
		}
	}
	minimal := Batch{ID: b.ID, Spec: b.Spec, Digest: b.Digest, Rows: b.Rows, ConfigHash: b.ConfigHash}
	if receipt, err := r.Lookup(ctx, minimal); err != nil || receipt != ack {
		t.Fatal("lookup", receipt, err)
	}
	dir := filepath.Join(remote, "versions", b.ID)
	part := filepath.Join(dir, "data", "part-00000.parquet")
	rows, err := parquet.ReadFile[detail](part)
	if err != nil || len(rows) != 4095 || rows[0].Item != "001" || rows[1].Item != "1" || rows[0].Until != b.Until.UnixMicro() || rows[len(rows)-1].Rank != 3 {
		t.Fatal("data fragment", len(rows), err)
	}
	keys, err := parquet.ReadFile[keyCount](filepath.Join(dir, "coverage", "part-00000.parquet"))
	if err != nil || len(keys) != 1366 || keys[0].Key != "001" || keys[0].Count != 0 {
		t.Fatal("coverage", len(keys), err)
	}
	stale := stageHDFS(t, r, local, "older", 6)
	if _, err := r.Commit(ctx, local, stale); !errors.Is(err, ErrRejected) {
		t.Fatal("old generation accepted", err)
	}
	if _, err := os.Stat(filepath.Join(remote, "versions", "older")); !os.IsNotExist(err) {
		t.Fatal("uncommitted version left behind")
	}
	if err := os.WriteFile(part, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Lookup(ctx, minimal); !errors.Is(err, errUnknown) {
		t.Fatal("altered output accepted")
	}
}

func TestHDFSScope(t *testing.T) {
	reg, remote, config := mounted(t)
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	duplicate := string(raw) + strings.Replace(strings.TrimPrefix(string(raw), "sinks:\n"), "  archive:", "  duplicate:", 1)
	for _, changed := range []string{duplicate, strings.Replace(string(raw), "append", "upsert", 1)} {
		if err := os.WriteFile(config, []byte(changed), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = OpenRegistry(t.Context(), config); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
	local := t.TempDir()
	b := stageHDFS(t, reg, local, "daily_2", 8)
	if err := os.Symlink(t.TempDir(), filepath.Join(remote, "versions")); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Commit(t.Context(), local, b); !errors.Is(err, ErrRejected) {
		t.Fatal("redirect accepted", err)
	}
}

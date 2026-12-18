package store_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"readyrec/internal/store"
	"readyrec/internal/store/parts"
)

func setupBackup(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	key := filepath.Join(dir, "domain.key")
	for path, value := range map[string][]byte{key: make([]byte, 32), filepath.Join(dir, "protocol"): {2}} {
		if err := os.WriteFile(path, value, 0600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	defer s.Close()
	output, err := parts.New(ctx, dir, "attempt", "catalog", 2)
	if err != nil {
		t.Fatal(err)
	}
	type cell struct{ Value string }
	if err = parts.Append(ctx, output, 1, []cell{{"a"}}, func(c cell) string { return c.Value }); err != nil {
		t.Fatal(err)
	}
	if err = output.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	err = s.Write(ctx, func(c *sql.Conn) error {
		if _, err := c.ExecContext(ctx, `
   INSERT INTO datasets(dataset_id,mode,spec,status,stage,observed_us,valid_until_us,created_us,actor,request_hash,protocol)
    VALUES('d','materialize','{}','cancelled','cancelled',1,3,1,'admin','x',2);
   INSERT INTO builds(build_id,dataset_id,status,stage,mapping,strategy,observed_us,valid_until_us,created_us,actor,request_hash)
    VALUES('b','d','cancelled','cancelled','{}','{}',1,3,1,'admin','x');
   UPDATE workspace SET generation=1,active_id='b',catalog_id='b',enabled=1;
   INSERT INTO blocks(scope,entity_id,blocked_us) VALUES('item','001',123);`); err != nil {
			return err
		}
		return output.Seal(ctx, c, "dataset", "d", "hash", 2)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dir, key
}

func TestBackupRestore(t *testing.T) {
	dir, key := setupBackup(t)
	root := t.TempDir()
	ctx := t.Context()
	backup, ledger := filepath.Join(root, "backup"), filepath.Join(root, "ledger.json")
	if err := store.Backup(ctx, dir, backup, ledger); err != nil {
		t.Fatal(err)
	}
	checkPrivate(t, ledger)
	if err := filepath.WalkDir(backup, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			checkPrivate(t, path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(backup, "domain.key")); !os.IsNotExist(err) {
		t.Fatal("key in snapshot")
	}
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(root, "latest.json")
	if err = store.SaveLedger(ctx, dir, current); err == nil {
		t.Fatal("did not respect workspace lock")
	}
	if err = s.Write(ctx, func(c *sql.Conn) error {
		_, err := c.ExecContext(ctx, `
   INSERT INTO blocks(scope,entity_id,blocked_us) VALUES('subject','opaque',125);
   INSERT INTO invalidations VALUES('dataset/d','SUBJECT_REVOKED',125,'pending');
   UPDATE workspace SET generation=2,enabled=0;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = store.SaveLedger(ctx, dir, current); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "new")
	wrong := filepath.Join(root, "bad.key")
	if err = os.WriteFile(wrong, []byte("12345678901234567890123456789012"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err = store.Restore(ctx, backup, target, wrong, current, now); err == nil {
		t.Fatal("wrong key accepted")
	}
	if err = store.Restore(ctx, backup, target, key, current, now); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	live, err := store.State(ctx, restored.Read)
	if err != nil || live.Enabled || live.Generation != 3 {
		t.Fatal(live, err)
	}
	var blocked, invalid int
	if err = restored.Read.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM blocks),(SELECT COUNT(*) FROM invalidations)").Scan(&blocked, &invalid); err != nil || blocked != 2 || invalid != 1 {
		t.Fatal(blocked, invalid, err)
	}
	if err = store.Restore(ctx, backup, target, key, current, now); err == nil {
		t.Fatal("overwrote restore")
	}
	piece := filepath.Join(backup, "parts", "attempt", "catalog", "00001-00000.parquet")
	if err = os.WriteFile(piece, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	target = filepath.Join(root, "incomplete")
	if err = store.Restore(ctx, backup, target, key, current, now); err == nil {
		t.Fatal("corrupt output accepted")
	}
	if _, err = os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("partial recovery visible")
	}
	if err = os.Remove(filepath.Join(dir, "parts", "attempt", "catalog", "00000.json")); err != nil {
		t.Fatal(err)
	}
	if err = store.Backup(context.Background(), dir, filepath.Join(root, "missing"), filepath.Join(root, "bad.json")); err == nil {
		t.Fatal("missing empty bucket accepted")
	}
}

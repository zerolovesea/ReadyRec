package archive

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"readyrec/internal/studio/core"
)

func TestTransfer(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	src, dest, out := filepath.Join(root, "source"), filepath.Join(root, "archive"), filepath.Join(root, "history")
	db, err := core.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	b := []byte("movie data")
	d := checksum(b)
	file := "relation-" + d + ".json"
	if err = os.WriteFile(filepath.Join(db.Dir("p_public"), file), b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = db.Create(ctx, "p_public", "snapshot", "snap", map[string]any{"tables": []map[string]string{{"digest": d}}}); err != nil {
		t.Fatal(err)
	}
	if err = db.Create(ctx, "p_public", "endpoint_key", "private", struct{}{}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"extension_run", "report_run"} {
		if err = db.Create(ctx, "p_public", kind, "history", map[string]string{"state": "succeeded"}); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(src, "instance.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err = Transfer(ctx, "snapshot", src, dest, ""); err == nil {
		t.Fatal("live workspace accepted")
	}
	lock.Close()
	hash, err := Transfer(ctx, "snapshot", src, dest, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.Open(dest); err == nil {
		t.Fatal("archive writable")
	}
	if _, err = Transfer(ctx, "restore", dest, out, strings.Repeat("0", 64)); err == nil {
		t.Fatal("manifest changed")
	}
	if _, err = Transfer(ctx, "restore", dest, out, hash); err != nil {
		t.Fatal(err)
	}
	if _, err = Transfer(ctx, "restore", dest, out, hash); err == nil {
		t.Fatal("overwrote restore")
	}
	restored, err := core.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if !restored.HistoryOnly {
		t.Fatal("missing quarantine")
	}
	var n int
	if err = restored.DB.QueryRow("SELECT count(*) FROM resources WHERE kind='endpoint_key'").Scan(&n); err != nil || n != 0 {
		t.Fatal("credential survived")
	}
	var runKind string
	if err = restored.DB.QueryRow("SELECT group_concat(kind) FROM resources WHERE kind GLOB '*_run'").Scan(&runKind); err != nil || runKind != "report_run" {
		t.Fatal("unexpected extension data or missing report history", err)
	}
	part := filepath.Join(dest, "artifacts", "p_public", file)
	if err = os.WriteFile(part, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Transfer(ctx, "restore", dest, out+"2", hash); err == nil {
		t.Fatal("modified artifact accepted")
	}
	if err = os.Remove(part); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(src, "artifacts", "p_public", file), part); err != nil {
		t.Fatal(err)
	}
	if _, err = Transfer(ctx, "restore", dest, out+"3", hash); err == nil {
		t.Fatal("linked artifact accepted")
	}
}

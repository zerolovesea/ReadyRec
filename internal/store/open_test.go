package store_test

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"readyrec/docs/reference"
	"readyrec/internal/store"
)

func database(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	return db
}

func checkPrivate(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Errorf("%s mode %o, expected 600", filepath.Base(path), got)
	}
}

func integer(t *testing.T, q store.Reader, query string) int {
	t.Helper()
	var n int
	if err := q.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func createV2(t *testing.T, dir string) {
	t.Helper()
	db := database(t, filepath.Join(dir, "control.db"))
	defer db.Close()
	for _, file := range []string{"db/001_initial.sql", "db/002_delivery.sql"} {
		raw, err := reference.Assets.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(t.Context(), string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `
 INSERT INTO datasets(dataset_id,mode,spec,status,stage,progress,digest,report,observed_us,valid_until_us,created_us,actor,request_hash)
 VALUES('d','materialize','{}','ready','ready',100,'data','{}',1,500,1,'admin','request');
 INSERT INTO builds(build_id,dataset_id,status,stage,progress,mapping,strategy,observed_us,valid_until_us,catalog_digest,sha256,report,created_us,actor,request_hash)
 VALUES('b','d','ready','ready',100,'{}','{}',1,500,'catalog','model','{}',2,'admin','request');
 UPDATE workspace SET active_id='b', catalog_id='b',enabled=1,generation=9;
 INSERT INTO blocks(scope,entity_id,blocked_us) VALUES('subject','blocked',4);`); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeTwoToCurrent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "课程 ?# 工作区")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	createV2(t, dir)
	for range 2 {
		s, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		live, err := store.State(t.Context(), s.Read)
		if err != nil || live.Enabled || live.Generation != 10 || live.Active != "b" || live.Catalog != "b" {
			t.Fatal("expected disabled upgrade", live, err)
		}
		for query, want := range map[string]int{
			"PRAGMA user_version":                                                                  4,
			"SELECT protocol FROM datasets WHERE dataset_id='d'":                                   1,
			"SELECT catalog_complete FROM builds WHERE build_id='b'":                               0,
			"SELECT COUNT(*) FROM live_log WHERE generation=10 AND action='upgrade' AND enabled=0": 1,
			"SELECT COUNT(*) FROM blocks WHERE entity_id='blocked'":                                1,
		} {
			if got := integer(t, s.Read, query); got != want {
				t.Errorf("%s got %d expected %d", query, got, want)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var snapshots []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "upgrade_") && strings.HasSuffix(entry.Name(), ".db") {
			snapshots = append(snapshots, entry.Name())
		}
	}
	if len(snapshots) != 1 {
		t.Fatalf("upgrade snapshots %v", snapshots)
	}
	path := filepath.Join(dir, snapshots[0])
	checkPrivate(t, path)
	backup := database(t, path)
	defer backup.Close()
	if integer(t, backup, "PRAGMA user_version") != 2 || integer(t, backup, "SELECT generation FROM workspace WHERE enabled=1") != 9 || integer(t, backup, "SELECT COUNT(*) FROM blocks") != 1 {
		t.Fatal("upgrade backup missing original state")
	}
}

func TestFutureSchemaRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "control.db")
	db := database(t, path)
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version=5"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if s, err := store.Open(dir); err == nil {
			s.Close()
			t.Fatal("future version accepted")
		} else if !strings.Contains(err.Error(), "unsupported schema version") {
			t.Fatal(err)
		}
	}
	db = database(t, path)
	defer db.Close()
	if integer(t, db, "PRAGMA user_version") != 5 || integer(t, db, "SELECT COUNT(*) FROM sqlite_master") != 0 {
		t.Fatal("future control schema modified")
	}
}

func TestStoreLockAndWAL(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	checkPrivate(t, filepath.Join(dir, "control.db"))
	checkPrivate(t, filepath.Join(dir, ".lock"))
	if other, err := store.Open(dir); err == nil {
		other.Close()
		t.Fatal("directory lock not held")
	}
	ctx := t.Context()
	if got := s.Read.Stats().MaxOpenConnections; got != 4 {
		t.Fatal("unexpected read pool", got)
	}
	for _, q := range []string{"PRAGMA query_only", "PRAGMA foreign_keys"} {
		if integer(t, s.Read, q) != 1 {
			t.Fatal(q)
		}
	}
	if _, err := s.Read.ExecContext(ctx, "UPDATE workspace SET generation=1"); err == nil {
		t.Fatal("read connection allowed writes")
	}
	if err := s.View(ctx, func(q store.Reader) error {
		state, err := store.State(ctx, q)
		if err != nil {
			return err
		}
		if state.Generation != 0 || state.Enabled {
			t.Fatal(state)
		}
		if err = s.Write(ctx, func(c *sql.Conn) error {
			var mode string
			if err := c.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
				return err
			}
			if mode != "wal" || integer(t, c, "PRAGMA synchronous") != 2 || integer(t, c, "PRAGMA busy_timeout") != 5000 || integer(t, c, "PRAGMA foreign_keys") != 1 {
				t.Fatal("invalid writer configuration", mode)
			}
			return store.One(c.ExecContext(ctx, "UPDATE workspace SET generation=1 WHERE generation=0"))
		}); err != nil {
			return err
		}
		if integer(t, q, "SELECT generation FROM workspace") != 0 {
			t.Fatal("read view observed a newer generation")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if integer(t, s.Read, "SELECT generation FROM workspace") != 1 {
		t.Fatal("missing committed change")
	}
}

func TestWriteRollback(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, name := range []string{"caller", "cancel", "constraint", "conflict", "panic"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cause := errors.New("abort")
			defer func() {
				recovered := recover()
				if name == "panic" && recovered != cause || name != "panic" && recovered != nil {
					t.Fatal("panic mismatch", recovered)
				}
				if integer(t, s.Read, "SELECT generation FROM workspace") != 0 {
					t.Fatal("partially committed")
				}
				if err := s.Write(t.Context(), func(c *sql.Conn) error {
					return store.One(c.ExecContext(t.Context(), "UPDATE workspace SET generation=0 WHERE generation=0"))
				}); err != nil {
					t.Fatal("connection not reusable after rollback", err)
				}
			}()
			err := s.Write(ctx, func(c *sql.Conn) error {
				if err := store.One(c.ExecContext(ctx, "UPDATE workspace SET generation=1")); err != nil {
					return err
				}
				switch name {
				case "caller":
					return cause
				case "cancel":
					cancel()
					return nil
				case "constraint":
					return store.One(c.ExecContext(ctx, "UPDATE workspace SET enabled=1"))
				case "conflict":
					return store.One(c.ExecContext(ctx, "UPDATE workspace SET generation=2 WHERE generation=0"))
				default:
					panic(cause)
				}
			})
			if err == nil || name == "caller" && !errors.Is(err, cause) || name == "cancel" && !errors.Is(err, context.Canceled) || name == "conflict" && !errors.Is(err, store.ErrConflict) {
				t.Fatal("unexpected rollback error", err)
			}
		})
	}
}

// 已有 v3 账本升级只新增 Spark 控制表，保留原有发布指针和代次。
func TestUpgradeSparkLedger(t *testing.T) {
	dir := t.TempDir()
	createV2(t, dir)
	ctx := t.Context()
	old := database(t, filepath.Join(dir, "control.db"))
	migration, err := reference.Assets.ReadFile("db/003_batch.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.ExecContext(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}
	if _, err = old.ExecContext(ctx, "UPDATE workspace SET generation=17,enabled=1"); err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if integer(t, db.Read, "PRAGMA user_version") != 4 || integer(t, db.Read, "SELECT generation FROM workspace WHERE enabled=1") != 17 ||
		integer(t, db.Read, "SELECT COUNT(*) FROM spark_api_control WHERE id=1 AND doc='{}'") != 1 {
		t.Fatal("v3 upgrade changed active workspace or omitted Spark control")
	}
	apply := func(stmt string) error {
		return db.Write(ctx, func(tx *sql.Conn) error { _, err := tx.ExecContext(ctx, stmt); return err })
	}
	if err = apply(`INSERT INTO spark_api_keys VALUES ('admin','dataset','once','digest','d');
	INSERT INTO spark_api_jobs(id,kind,status,doc) VALUES('d','dataset','running','{}');`); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"INSERT INTO spark_api_keys VALUES('admin','build','missing','digest','ghost')",
		"INSERT INTO spark_api_jobs(id,kind,status,doc) VALUES('b','delivery','staging','{}')",
		"UPDATE spark_api_jobs SET doc='[]' WHERE id='d'",
	} {
		if apply(stmt) == nil {
			t.Fatal("invalid Spark ledger mutation accepted", stmt)
		}
	}
	if err = apply(`INSERT INTO spark_api_jobs(id,kind,status,doc)
 VALUES('b','delivery','unknown','{"Spec":{"sink_id":"target"}}');
 UPDATE spark_api_jobs SET status='ready' WHERE id='d';`); err != nil {
		t.Fatal(err)
	}
	if apply(`INSERT INTO spark_api_jobs(id,kind,status,doc)
 VALUES('c','delivery','pending','{"Spec":{"sink_id":"target"}}')`) == nil {
		t.Fatal("delivery to unresolved destination accepted")
	}
	if integer(t, db.Read, "SELECT COUNT(*) FROM spark_api_keys") != 1 {
		t.Fatal("orphan key")
	}
}

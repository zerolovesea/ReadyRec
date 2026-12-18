// Package store 管理独占目录、本地控制库和事务。一个目录只对应一个工作区。
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
	"readyrec/docs/reference"
)

// Store 持有目录锁和读写分离的连接池。关闭前必须先停止工作线程。
type Store struct {
	Dir   string
	Read  *sql.DB
	write *sql.DB
	lock  *os.File
}

// ID 返回带用途前缀的随机资源号。
func ID(prefix string) string {
	var b [16]byte
	rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

// Open 独占数据目录，依次迁移并核验外键。文件需在本机支持 WAL 的卷上。
func Open(dir string) (*Store, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("workspace locked: %w", err)
	}
	s := &Store{Dir: dir, lock: lock}
	ok := false
	defer func() {
		if !ok {
			s.Close()
		}
	}()
	path := filepath.Join(dir, "control.db")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: path}).String() + "?_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)"
	s.write, err = sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s.write.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err = migrate(ctx, s.write, dir); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	s.Read, err = sql.Open("sqlite", dsn+"&_pragma=query_only(ON)")
	if err != nil {
		return nil, err
	}
	s.Read.SetMaxOpenConns(4)
	if err = s.Read.PingContext(ctx); err != nil {
		return nil, err
	}
	ok = true
	return s, nil
}

func migrate(ctx context.Context, db *sql.DB, dir string) error {
	files := []string{"001_initial", "002_delivery", "003_batch", "004_spark"}
	var version, major, minor, patch int
	var runtime string
	if err := db.QueryRowContext(ctx, "SELECT sqlite_version()").Scan(&runtime); err != nil {
		return err
	}
	if _, err := fmt.Sscanf(runtime, "%d.%d.%d", &major, &minor, &patch); err != nil || major*1000000+minor*1000+patch < 3051003 {
		return fmt.Errorf("SQLite %s below 3.51.3", runtime)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(files) || version < 0 {
		return errors.New("unsupported schema version")
	}
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return errors.New("workspace requires WAL")
	}
	if version > 0 && version < len(files) {
		// 先在私有暂存目录执行与离线备份相同的 SQLite 页级复制。
		// 只有完整副本可见，迁移失败后仍能找到原版本。
		tmp, err := os.MkdirTemp(dir, ".upgrade-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		dbPath := filepath.Join(tmp, "control.db")
		if _, err := saveDatabase(ctx, db, dbPath); err != nil {
			return fmt.Errorf("backup before upgrade: %w", err)
		}
		if err := os.Rename(dbPath, filepath.Join(dir, ID("upgrade")+".db")); err != nil {
			return err
		}
	}
	for i := version; i < len(files); i++ {
		body, err := reference.Assets.ReadFile("db/" + files[i] + ".sql")
		if err != nil {
			return err
		}
		if _, err = db.ExecContext(ctx, string(body)); err != nil {
			return fmt.Errorf("apply %s: %w", files[i], err)
		}
		if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != i+1 {
			return errors.New("migration version mismatch")
		}
	}
	var bad int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&bad); err != nil {
		return err
	}
	if bad != 0 {
		return errors.New("foreign key violation")
	}
	return nil
}

// Write 独占固定连接，回调只执行短 SQL。取消和失败时在同一连接回滚。
func (s *Store) Write(ctx context.Context, fn func(*sql.Conn) error) error {
	c, err := s.write.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err = c.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = c.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	if err = fn(c); err != nil {
		return err
	}
	_, err = c.ExecContext(ctx, "COMMIT")
	committed = err == nil
	return err
}

// Close 释放两个连接池及系统文件锁。
func (s *Store) Close() error {
	var err error
	for _, db := range []*sql.DB{s.Read, s.write} {
		if db != nil {
			err = errors.Join(err, db.Close())
		}
	}
	return errors.Join(err, s.lock.Close())
}

// Package core owns project-scoped metadata and private artifact directories.
package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Store serializes small control writes. Blobs and training data stay outside SQLite.
type Store struct {
	DB          *sql.DB
	root        string
	HistoryOnly bool
}

// Open creates an independent v3 control database, never migrating a v1 or v2 workspace.
func Open(root string) (*Store, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(root)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return nil, errors.New("工作区必须是仅当前用户可访问的独立目录")
	}
	for _, marker := range []string{"manifest.json", ".incomplete"} {
		if _, e := os.Lstat(filepath.Join(root, marker)); !os.IsNotExist(e) {
			return nil, errors.New("请先将完整备份恢复到新目录")
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "studio.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA busy_timeout=5000;
 PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA foreign_keys=ON;
 CREATE TABLE IF NOT EXISTS resources(project TEXT NOT NULL, kind TEXT NOT NULL,id TEXT NOT NULL,body BLOB NOT NULL,created_us INTEGER NOT NULL,updated_us INTEGER NOT NULL,PRIMARY KEY(project,kind,id));
 CREATE INDEX IF NOT EXISTS by_kind ON resources(project,kind,created_us DESC,id DESC);
 CREATE TABLE IF NOT EXISTS requests(key TEXT PRIMARY KEY, digest TEXT NOT NULL, status INTEGER NOT NULL, result BLOB, created_us INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS audit(seq INTEGER PRIMARY KEY, project TEXT NOT NULL, action TEXT NOT NULL, status INTEGER NOT NULL, trace TEXT NOT NULL, at_us INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS links(name TEXT PRIMARY KEY, expires INTEGER NOT NULL);
 PRAGMA user_version=1;`)
	if err != nil {
		db.Close()
		return nil, err
	}
	var history int
	if err = db.QueryRow("SELECT count(*) FROM resources WHERE project='' AND kind='system' AND id='history'").Scan(&history); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db, root: root, HistoryOnly: history > 0}, nil
}

// Close releases the control connection after workers stop.
func (s *Store) Close() error { return s.DB.Close() }

// Dir returns only a verified project directory, never a client-supplied path.
func (s *Store) Dir(project string) string {
	if !filepath.IsLocal(project) || project == "." || strings.ContainsAny(project, "/\\\x00") {
		panic("invalid project")
	}
	path := filepath.Join(s.root, "artifacts", project)
	if err := os.MkdirAll(path, 0700); err != nil {
		panic(err)
	}
	return path
}

// ID returns an opaque resource identifier with a caller-provided domain prefix.
func ID(prefix string) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return strings.TrimSuffix(prefix, "_") + "_" + hex.EncodeToString(b[:])
}

type writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func save(ctx context.Context, db writer, p, k, id string, v any, update bool) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	stmt := "INSERT INTO resources(project,kind,id,body,created_us,updated_us) VALUES(?,?,?,?,?,?)"
	if update {
		stmt += " ON CONFLICT(project,kind,id) DO UPDATE SET body=excluded.body,updated_us=excluded.updated_us"
	}
	now := time.Now().UTC().UnixMicro()
	_, err = db.ExecContext(ctx, stmt, p, k, id, b, now, now)
	return err
}

// Create fails if an immutable identifier already exists.
func (s *Store) Create(ctx context.Context, p, k, id string, v any) error {
	return save(ctx, s.DB, p, k, id, v, false)
}

// Put replaces mutable metadata within one project.
func (s *Store) Put(ctx context.Context, p, k, id string, v any) error {
	return save(ctx, s.DB, p, k, id, v, true)
}

// Get decodes a scoped object or returns sql.ErrNoRows.
func (s *Store) Get(ctx context.Context, p, k, id string, dst any) error {
	var raw []byte
	if err := s.DB.QueryRowContext(ctx, "SELECT body FROM resources WHERE project=? AND kind=? AND id=?", p, k, id).Scan(&raw); err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

// List returns typed metadata newest first. No artifact data belongs in this table.
func (s *Store) List(ctx context.Context, p, k string, dst any) error {
	rows, err := s.DB.QueryContext(ctx, "SELECT body FROM resources WHERE project=? AND kind=? ORDER BY created_us DESC,id DESC", p, k)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := make([]json.RawMessage, 0)
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return err
		}
		items = append(items, b)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	b, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// Delete removes a metadata record, leaving artifacts to their owner's retention policy.
func (s *Store) Delete(ctx context.Context, p, k, id string) error {
	_, err := s.DB.ExecContext(ctx, "DELETE FROM resources WHERE project=? AND kind=? AND id=?", p, k, id)
	return err
}

// JSON responds with a typed control-plane result.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Error returns a safe message without exposing raw storage or network errors.
func Error(w http.ResponseWriter, status int, code, message string) {
	JSON(w, status, map[string]any{"code": code, "message": message, "trace_id": w.Header().Get("X-Trace-ID"), "issues": []any{}, "retryable": status == 429 || status == 503})
}

// Read rejects unknown fields and trailing data. Callers return immediately on failure.
func Read(w http.ResponseWriter, r *http.Request, dst any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		Error(w, 422, "INVALID_BODY", "请检查请求字段和类型。")
		return false
	}
	return true
}

// Package parts 将本机有界 Parquet 文件、子清单和控制库摘要绑定。
package parts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/parquet-go/parquet-go"
	"readyrec/internal/store"
)

var corrupt = errors.New("INVALID_ARTIFACT")

type file struct {
	Name  string `json:"name"`
	SHA   string `json:"sha256"`
	Rows  int    `json:"rows"`
	Bytes int    `json:"bytes"`
	First string `json:"first_key"`
	Last  string `json:"last_key"`
}

type partition struct {
	Number int    `json:"bucket"`
	Path   string `json:"relative_path"`
	Digest string `json:"digest"`
	Bytes  int    `json:"bytes"`
	Rows   int    `json:"rows"`
	files  []file
}

// Manifest 仅归一个阶段所有。编写完成后只允许只读操作。
type Manifest struct {
	dir     string
	role    string
	attempt string
	buckets []partition
	Digest  string
}

// New 在本次尝试的私有目录下创建角色。role 和 attempt 必须由服务端生成。
func New(ctx context.Context, dir, attempt, role string, n int) (*Manifest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root := filepath.Join("parts", attempt, role)
	if err := os.MkdirAll(filepath.Join(dir, root), 0700); err != nil {
		return nil, err
	}
	m := &Manifest{dir: dir, role: role, attempt: attempt, buckets: make([]partition, n)}
	for i := range m.buckets {
		m.buckets[i] = partition{Number: i, Path: filepath.Join(root, fmt.Sprintf("%05d.json", i)), files: []file{}}
	}
	return m, nil
}

func output(path string, body []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Append 追加一个已排序块。每个物理文件最多 4096 行和 32 MiB。
func Append[T any](ctx context.Context, m *Manifest, bucket int, rows []T, key func(T) string) error {
	if m.Digest != "" || bucket < 0 || bucket >= len(m.buckets) {
		return corrupt
	}
	b := &m.buckets[bucket]
	for len(rows) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(len(rows), 4096)
		var buf bytes.Buffer
		if err := parquet.Write(&buf, rows[:n]); err != nil {
			return fmt.Errorf("write %s: %w", m.role, err)
		}
		if buf.Len() > 32<<20 {
			return errors.New("BUDGET_EXCEEDED")
		}
		name := fmt.Sprintf("%05d-%05d.parquet", bucket, len(b.files))
		if err := output(filepath.Join(m.dir, filepath.Dir(b.Path), name), buf.Bytes()); err != nil {
			return err
		}
		b.files = append(b.files, file{name, digest(buf.Bytes()), n, buf.Len(), key(rows[0]), key(rows[n-1])})
		b.Rows += n
		b.Bytes += buf.Len()
		rows = rows[n:]
	}
	return nil
}

func (m *Manifest) root() string {
	raw, _ := json.Marshal(m.buckets)
	return digest(raw)
}

// Finish 为每个桶写子清单，包括空桶。成功后调用方才能在短事务内 Seal。
func (m *Manifest) Finish(ctx context.Context) error {
	for i := range m.buckets {
		if err := ctx.Err(); err != nil {
			return err
		}
		b := &m.buckets[i]
		raw, err := json.Marshal(b.files)
		if err != nil {
			return err
		}
		b.Digest = digest(raw)
		if err := output(filepath.Join(m.dir, b.Path), raw); err != nil {
			return err
		}
	}
	m.Digest = m.root()
	return nil
}

// Seal 在持有者的 ready 事务中封存，触发器再次验证空桶和连续编号。
func (m *Manifest) Seal(ctx context.Context, c *sql.Conn, kind, id, fingerprint string, now int64) error {
	if m.Digest == "" {
		return corrupt
	}
	var dataset, model, build any
	switch kind {
	case "dataset":
		dataset = id
	case "model":
		model = id
	case "build":
		build = id
	default:
		return corrupt
	}
	mid := store.ID("manifest")
	_, err := c.ExecContext(ctx, `INSERT INTO manifests(manifest_id,dataset_id,model_id,build_id,role,spec,fingerprint,expected_parts)
 VALUES(?,?,?,?,?,'{"format":"parquet","version":1,"root":"parts"}',?,?)`, mid, dataset, model, build, m.role, fingerprint, len(m.buckets))
	if err != nil {
		return err
	}
	for _, b := range m.buckets {
		if _, err = c.ExecContext(ctx, "INSERT INTO parts(manifest_id,bucket,attempt_id,relative_path,rows,bytes,digest) VALUES(?,?,?,?,?,?,?)", mid, b.Number, m.attempt, b.Path, b.Rows, b.Bytes, b.Digest); err != nil {
			return err
		}
	}
	_, err = c.ExecContext(ctx, "UPDATE manifests SET digest=?,sealed_us=? WHERE manifest_id=?", m.Digest, now, mid)
	return err
}

// Load 仅加载受信控制库登记的连续桶并校验根摘要。
func Load(ctx context.Context, s *store.Store, kind, id, role string) (*Manifest, error) {
	col := map[string]string{"dataset": "dataset_id", "model": "model_id", "build": "build_id"}[kind]
	if col == "" {
		return nil, corrupt
	}
	var mid string
	var n int
	m := &Manifest{dir: s.Dir, role: role}
	err := s.Read.QueryRowContext(ctx, "SELECT manifest_id,digest,expected_parts FROM manifests WHERE "+col+"=? AND role=? AND sealed_us IS NOT NULL", id, role).Scan(&mid, &m.Digest, &n)
	if err != nil {
		return nil, corrupt
	}
	rows, err := s.Read.QueryContext(ctx, "SELECT bucket,relative_path,digest,bytes,rows FROM parts WHERE manifest_id=? ORDER BY bucket", mid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b partition
		if err := rows.Scan(&b.Number, &b.Path, &b.Digest, &b.Bytes, &b.Rows); err != nil {
			return nil, err
		}
		if b.Number != len(m.buckets) || !filepath.IsLocal(b.Path) {
			return nil, corrupt
		}
		m.buckets = append(m.buckets, b)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if n != len(m.buckets) || m.root() != m.Digest {
		return nil, corrupt
	}
	return m, nil
}

// Len 返回逻辑桶数，包含空桶。
func (m *Manifest) Len() int { return len(m.buckets) }

func read(dir, path, hash string, limit int) ([]byte, error) {
	f, err := os.OpenInRoot(dir, path)
	if err != nil {
		return nil, corrupt
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, corrupt
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || digest(data) != hash {
		return nil, corrupt
	}
	return data, nil
}

// Scan 校验子清单、文件长度和摘要后逐块解码，避免检查和读取间隙的文件替换。
func Scan[T any](ctx context.Context, m *Manifest, i int, visit func([]T) error) error {
	if i < 0 || i >= len(m.buckets) {
		return corrupt
	}
	b := m.buckets[i]
	raw, err := read(m.dir, b.Path, b.Digest, 8<<20)
	if err != nil {
		return err
	}
	var files []file
	if err = json.Unmarshal(raw, &files); err != nil {
		return corrupt
	}
	count, size := 0, 0
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.Rows > 4096 || f.Bytes > 32<<20 || filepath.Base(f.Name) != f.Name {
			return corrupt
		}
		data, err := read(m.dir, filepath.Join(filepath.Dir(b.Path), f.Name), f.SHA, f.Bytes)
		if err != nil || len(data) != f.Bytes {
			return corrupt
		}
		rows, err := parquet.Read[T](bytes.NewReader(data), int64(len(data)))
		if err != nil || len(rows) != f.Rows {
			return corrupt
		}
		if err := visit(rows); err != nil {
			return err
		}
		count += f.Rows
		size += f.Bytes
	}
	if count != b.Rows || size != b.Bytes {
		return corrupt
	}
	return nil
}

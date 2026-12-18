package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"modernc.org/sqlite"
)

// 备份只读本机控制库。复用进程锁但不调用 Open，避免在备份之前升级旧库。
type offline struct {
	db       *sql.DB
	lock     *os.File
	dir      string
	key      []byte
	protocol byte
}

func (o *offline) close() error {
	var err error
	if o.db != nil {
		err = o.db.Close()
	}
	return errors.Join(err, o.lock.Close())
}

func openOffline(ctx context.Context, dir string) (*offline, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	source := &offline{dir: dir, lock: lock}
	ok := false
	defer func() {
		if !ok {
			source.close()
		}
	}()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.New("请停止服务并确认没有其他备份操作")
	}
	if engine, e := os.ReadFile(filepath.Join(dir, "engine")); e == nil && string(engine) == "spark" {
		return nil, errors.New("Spark 工作区须在域内一致备份审批、作业、交付证据与独立密钥")
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	source.key, err = os.ReadFile(filepath.Join(dir, "domain.key"))
	if err != nil || len(source.key) != 32 {
		return nil, errors.New("缺少有效的域密钥")
	}
	protocol, err := os.ReadFile(filepath.Join(dir, "protocol"))
	if err != nil || len(protocol) != 1 || protocol[0] != 1 && protocol[0] != 2 {
		return nil, errors.New("工作区协议无效")
	}
	source.protocol = protocol[0]
	dsn := (&url.URL{Scheme: "file", Path: filepath.Join(dir, "control.db"), RawQuery: "mode=ro"}).String()
	source.db, err = sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if err = checkDB(ctx, source.db); err != nil {
		return nil, err
	}
	ok = true
	return source, nil
}

func checkDB(ctx context.Context, db *sql.DB) error {
	var version, foreignKeys, unresolved int
	var state string
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 3 && version != 4 {
		return errors.New("仅支持结构版本 3 或 4")
	}
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&state); err != nil || state != "ok" {
		return errors.New("控制库完整性检查失败")
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&foreignKeys); err != nil || foreignKeys != 0 {
		return errors.New("控制库外键检查失败")
	}
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM attempts WHERE state IN ('registered','submitted','running','reconciling'))
 OR EXISTS(SELECT 1 FROM deliveries WHERE status IN ('pending','staging','committing','unknown'))
 OR EXISTS(SELECT 1 FROM datasets WHERE status='running')
 OR EXISTS(SELECT 1 FROM models WHERE status='running')
 OR EXISTS(SELECT 1 FROM builds WHERE status='running')`).Scan(&unresolved); err != nil {
		return err
	}
	if unresolved != 0 {
		return errors.New("请先完成运行中作业和未决交付对账")
	}
	return nil
}

type snapshotFile struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Hash  string `json:"sha256"`
}

type backupManifest struct {
	Protocol   byte           `json:"protocol"`
	Generation int64          `json:"generation"`
	Files      []snapshotFile `json:"files"`
}

func checkCopy(ctx context.Context, from, to string, spec snapshotFile) error {
	if !filepath.IsLocal(spec.Path) || filepath.Clean(spec.Path) != spec.Path || spec.Path != "control.db" && !strings.HasPrefix(spec.Path, "parts/") {
		return errors.New("备份路径不合法")
	}
	in, err := os.OpenInRoot(from, spec.Path)
	if err != nil {
		return fmt.Errorf("读取备份引用: %w", err)
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != spec.Bytes {
		return errors.New("引用文件大小不符")
	}
	path := filepath.Join(to, spec.Path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(hash, out), cancelReader{ctx, in})
	if err == nil && hex.EncodeToString(hash.Sum(nil)) != spec.Hash {
		err = errors.New("引用文件摘要不符")
	}
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

type cancelReader struct {
	ctx   context.Context
	input io.Reader
}

func (r cancelReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.input.Read(b)
}

// saveDatabase 以固定页数推进 SQLite 在线备份。Finish 负责释放驱动持有的目标连接。
func saveDatabase(ctx context.Context, db *sql.DB, path string) (snapshotFile, error) {
	var spec snapshotFile
	// SQLite 默认创建模式受 umask 影响。先独占创建 0600 文件，避免复制期间权限过宽。
	reserved, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return spec, err
	}
	if err = reserved.Close(); err != nil {
		return spec, err
	}
	c, err := db.Conn(ctx)
	if err != nil {
		return spec, err
	}
	defer c.Close()
	type backuper interface {
		NewBackup(string) (*sqlite.Backup, error)
	}
	err = c.Raw(func(raw any) error {
		driver, ok := raw.(backuper)
		if !ok {
			return errors.New("数据库驱动缺少备份接口")
		}
		backup, err := driver.NewBackup((&url.URL{Scheme: "file", Path: path}).String())
		if err != nil {
			return err
		}
		for more := true; more && err == nil; {
			if err = ctx.Err(); err != nil {
				break
			}
			more, err = backup.Step(256)
		}
		return errors.Join(err, backup.Finish())
	})
	if err != nil {
		return spec, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		return spec, err
	}
	file, err := os.Open(path)
	if err != nil {
		return spec, err
	}
	defer file.Close()
	h := sha256.New()
	n, err := io.Copy(h, cancelReader{ctx, file})
	return snapshotFile{"control.db", n, hex.EncodeToString(h.Sum(nil))}, err
}

func (o *offline) copyParts(ctx context.Context, to string, m *backupManifest) error {
	var broken int
	err := o.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM manifests m WHERE m.sealed_us IS NULL OR
 (SELECT COUNT(*) FROM parts p WHERE p.manifest_id=m.manifest_id)<>m.expected_parts OR
 (SELECT MAX(p.bucket) FROM parts p WHERE p.manifest_id=m.manifest_id)>=m.expected_parts`).Scan(&broken)
	if err != nil {
		return err
	}
	if broken != 0 {
		return errors.New("存在缺片或未封存的清单")
	}
	rows, err := o.db.QueryContext(ctx, "SELECT relative_path,digest,rows,bytes FROM parts ORDER BY manifest_id,bucket")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var spec snapshotFile
		var count, size int64
		if err := rows.Scan(&spec.Path, &spec.Hash, &count, &size); err != nil {
			return err
		}
		file, err := os.OpenInRoot(o.dir, spec.Path)
		if err != nil {
			return err
		}
		st, err := file.Stat()
		file.Close()
		if err != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 {
			return errors.New("分片清单无效")
		}
		spec.Bytes = st.Size()
		if err := checkCopy(ctx, o.dir, to, spec); err != nil {
			return err
		}
		m.Files = append(m.Files, spec)
		raw, err := os.ReadFile(filepath.Join(to, spec.Path))
		if err != nil {
			return err
		}
		var parts []struct {
			Name  string `json:"name"`
			Rows  int64  `json:"rows"`
			Bytes int64  `json:"bytes"`
			Hash  string `json:"sha256"`
		}
		if err := json.Unmarshal(raw, &parts); err != nil {
			return err
		}
		for _, p := range parts {
			if filepath.Base(p.Name) != p.Name || !strings.HasSuffix(p.Name, ".parquet") || p.Bytes < 0 || p.Rows < 0 {
				return errors.New("分片名称或大小无效")
			}
			part := snapshotFile{filepath.Join(filepath.Dir(spec.Path), p.Name), p.Bytes, p.Hash}
			if err := checkCopy(ctx, o.dir, to, part); err != nil {
				return err
			}
			m.Files = append(m.Files, part)
			size -= p.Bytes
			count -= p.Rows
		}
		if count != 0 || size != 0 {
			return errors.New("清单行数或字节数不符")
		}
	}
	return rows.Err()
}

type envelope struct {
	Payload json.RawMessage `json:"payload"`
	Tag     []byte          `json:"signature"`
}

func signature(key []byte, purpose string, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("readyrec-backup-v1/" + purpose + "\x00"))
	mac.Write(data)
	return mac.Sum(nil)
}

func signedFile(path string, key []byte, purpose string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(envelope{data, signature(key, purpose, data)})
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func readSigned(path string, key []byte, purpose string, value any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 128<<20))
	if err != nil {
		return err
	}
	var env envelope
	if len(raw) >= 128<<20 || json.Unmarshal(raw, &env) != nil || !hmac.Equal(env.Tag, signature(key, purpose, env.Payload)) {
		return errors.New("签名核对失败，密钥或备份内容不匹配")
	}
	return json.Unmarshal(env.Payload, value)
}

func staged(dir string, work func(string) error) error {
	dest, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return errors.New("目标目录已存在或不可用")
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".readyrec-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := work(tmp); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

// Backup 独占停写目录，只复制已登记的本地分片。密钥不进入副本。
// 拒绝记录必须单独保存，任一目标存在时失败，禁止覆盖已有恢复点。
func Backup(ctx context.Context, dir, dest, ledger string) error {
	o, err := openOffline(ctx, dir)
	if err != nil {
		return err
	}
	defer o.close()
	return staged(dest, func(tmp string) error {
		state, err := o.ledger(ctx)
		if err != nil {
			return err
		}
		db, err := saveDatabase(ctx, o.db, filepath.Join(tmp, "control.db"))
		if err != nil {
			return err
		}
		m := backupManifest{Protocol: o.protocol, Generation: state.Generation, Files: []snapshotFile{db}}
		if err := o.copyParts(ctx, tmp, &m); err != nil {
			return err
		}
		if err := signedFile(filepath.Join(tmp, "manifest.json"), o.key, "snapshot", m); err != nil {
			return err
		}
		return signedFile(ledger, o.key, "ledger", state)
	})
}

// Restore 仅向新目录恢复。密钥、最新拒绝记录缺失或签名错误时不会出现可启动的新副本。
func Restore(ctx context.Context, backup, dir, keyPath, ledger string, now time.Time) error {
	key, err := os.ReadFile(keyPath)
	if err != nil || len(key) != 32 {
		return errors.New("缺少有效的独立域密钥")
	}
	var m backupManifest
	if err := readSigned(filepath.Join(backup, "manifest.json"), key, "snapshot", &m); err != nil {
		return err
	}
	var latest refusals
	if err := readSigned(ledger, key, "ledger", &latest); err != nil {
		return err
	}
	if m.Protocol != latest.Protocol || latest.Generation < m.Generation || len(m.Files) == 0 || m.Files[0].Path != "control.db" {
		return errors.New("拒绝记录代次过旧或协议不匹配")
	}
	return staged(dir, func(tmp string) error {
		for _, spec := range m.Files {
			if err := checkCopy(ctx, backup, tmp, spec); err != nil {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(tmp, "protocol"), []byte{m.Protocol}, 0600); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tmp, "domain.key"), key, 0600); err != nil {
			return err
		}
		s, err := Open(tmp)
		if err != nil {
			return err
		}
		err = checkDB(ctx, s.Read)
		if err == nil {
			err = s.Write(ctx, func(c *sql.Conn) error { return latest.replay(ctx, c, m.Generation, now) })
		}
		if err == nil {
			err = checkDB(ctx, s.Read)
		}
		return errors.Join(err, s.Close())
	})
}

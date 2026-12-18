// Package archive snapshots an offline personal workspace and restores a
// history-only copy. The independently retained manifest hash is the trust root.
package archive

import (
	"context"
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
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

type entry struct {
	Path   string `json:"path"`
	Digest string `json:"sha256"`
}
type manifest struct {
	Version int       `json:"version"`
	Created time.Time `json:"created_at"`
	Runtime string    `json:"runtime"`
	Entries []entry   `json:"entries"`
}

var component = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,150}$`)
var digest = regexp.MustCompile(`^[a-f0-9]{64}$`)

func checksum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func privateRoot(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("源必须是私有目录")
	}
	return os.OpenRoot(dir)
}

func copyEntry(from *os.Root, to string, e entry) error {
	if !filepath.IsLocal(e.Path) || filepath.Clean(e.Path) != e.Path || !digest.MatchString(e.Digest) || (e.Path != "studio.db" && !strings.HasPrefix(e.Path, "artifacts/")) {
		return errors.New("无效的文件清单")
	}
	parts := strings.Split(e.Path, "/")
	for i := range parts {
		fi, err := from.Lstat(strings.Join(parts[:i+1], "/"))
		if err != nil || (i < len(parts)-1 && !fi.IsDir()) || (i == len(parts)-1 && !fi.Mode().IsRegular()) {
			return errors.New("工件缺失或路径不是普通文件")
		}
	}
	f, err := from.Open(e.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	path := filepath.Join(to, e.Path)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	dest, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(dest, h), f)
	if err == nil {
		err = dest.Sync()
	}
	if closeErr := dest.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != e.Digest {
		return errors.New("文件摘要不匹配")
	}
	return nil
}

func included(ctx context.Context, db *sql.DB) ([]entry, error) {
	rows, err := db.QueryContext(ctx, `SELECT project,kind,id,body FROM resources WHERE kind IN ('snapshot','release','delivery','run')
 AND project NOT IN (SELECT project FROM resources WHERE kind='hive_history')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := map[string]string{}
	for rows.Next() {
		var p, k, id string
		var raw []byte
		var obj struct {
			Digest string `json:"digest"`
			Data   string `json:"data_digest"`
			State  string `json:"state"`
			Tables []struct {
				Digest string `json:"digest"`
			} `json:"tables"`
		}
		if rows.Scan(&p, &k, &id, &raw) != nil || json.Unmarshal(raw, &obj) != nil || !component.MatchString(p) || !component.MatchString(id) {
			return nil, errors.New("无效的工件引用")
		}
		root := "artifacts/" + p + "/"
		switch k {
		case "snapshot":
			for _, t := range obj.Tables {
				items[root+"relation-"+t.Digest+".json"] = t.Digest
			}
		case "run":
			if obj.State == "succeeded" {
				items[root+id+".model.json"] = strings.TrimPrefix(obj.Digest, "sha256:")
			}
		case "release":
			if obj.Data != "" {
				items[root+id+"-"+obj.Data+".json"] = obj.Data
			}
		case "delivery":
			if obj.Digest != "" {
				items[root+id+"-"+obj.Digest] = obj.Digest
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	list := make([]entry, 0, len(items))
	for name, d := range items {
		list = append(list, entry{name, d})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	return list, nil
}

func database(path string, readonly bool) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw"}
	if readonly {
		u.RawQuery = "mode=ro"
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var v int
	var msg string
	if db.QueryRow("PRAGMA user_version").Scan(&v) != nil || v != 1 || db.QueryRow("PRAGMA integrity_check").Scan(&msg) != nil || msg != "ok" {
		db.Close()
		return nil, errors.New("工作区版本或数据库完整性校验失败")
	}
	return db, nil
}

// Extension-specific job records may carry private data. Keep only the
// supported report history from this family of resources.
const extensionRun = "(kind GLOB '*_run' AND kind <> 'report_run')"

func snapshot(ctx context.Context, dir, dest string, from *os.Root) (string, error) {
	lock, err := from.Open("instance.lock")
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return "", errors.New("请先关闭要备份的个人工作台进程")
	}
	info, err := from.Lstat("studio.db")
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("缺少工作区控制库")
	}
	db, err := database(filepath.Join(dir, "studio.db"), true)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var busy int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM resources WHERE
 ((kind='run' OR `+extensionRun+`) AND coalesce(json_extract(CAST(body AS TEXT),'$.state'),'') NOT IN ('succeeded','failed','cancelled'))
 OR (kind='spark_graph' AND coalesce(json_extract(CAST(body AS TEXT),'$.state'),'') NOT IN ('trained','approved','predicted','published','delivered','benchmarked','rejected','failed','cancelled'))`).Scan(&busy); err != nil || busy != 0 {
		return "", errors.New("请先核对未结束的训练或 Spark 作业")
	}
	// With the instance lock held the checkpointed image and immutable files
	// are from one generation. Never copy a transient WAL or launcher link.
	path := filepath.Join(dest, "studio.db")
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return "", err
	}
	if err = os.Chmod(path, 0600); err != nil {
		return "", err
	}
	clean, err := database(path, false)
	if err != nil {
		return "", err
	}
	_, err = clean.ExecContext(ctx, `PRAGMA journal_mode=DELETE; PRAGMA secure_delete=ON;
 DELETE FROM requests; DELETE FROM links;
 DELETE FROM resources WHERE kind IN ('gateway','endpoint_key','gpu_registration','event_consumer','upload','upload_chunk','upload_session','spark_plan','spark_version','spark_draft') OR `+extensionRun+`;
 INSERT INTO resources VALUES('','system','history',CAST('true' AS BLOB),0,0);`)
	if err == nil {
		err = projectSpark(ctx, db, clean)
	}
	if err == nil {
		err = checkSparkHistory(ctx, clean)
	}
	if err == nil {
		err = projectHive(ctx, clean)
	}
	if err == nil {
		err = checkHiveHistory(ctx, clean)
	}
	// Enumerate files from the sanitized database. A projected project must
	// not carry its tables, derived predictions, models or delivery files.
	var files []entry
	if err == nil {
		files, err = included(ctx, clean)
	}
	if err == nil {
		_, err = clean.ExecContext(ctx, "VACUUM")
	}
	if closeErr := clean.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if err = copyEntry(from, dest, f); err != nil {
			return "", err
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	files = append(files, entry{"studio.db", hex.EncodeToString(h.Sum(nil))})
	b, err := json.Marshal(manifest{1, time.Now().UTC(), runtime.Version(), files})
	if err != nil {
		return "", err
	}
	return checksum(b), os.WriteFile(filepath.Join(dest, "manifest.json"), b, 0600)
}

func restore(ctx context.Context, from *os.Root, dest, want string) error {
	if !digest.MatchString(want) {
		return errors.New("恢复必须提供备份时单独保留的清单 SHA-256")
	}
	info, err := from.Lstat("manifest.json")
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
		return errors.New("清单不可读")
	}
	b, err := from.ReadFile("manifest.json")
	var m manifest
	if err != nil || checksum(b) != want || json.Unmarshal(b, &m) != nil || m.Version != 1 {
		return errors.New("备份清单校验失败")
	}
	for _, e := range m.Entries {
		if err = copyEntry(from, dest, e); err != nil {
			return err
		}
	}
	db, err := database(filepath.Join(dest, "studio.db"), true)
	if err != nil {
		return err
	}
	defer db.Close()
	var ro string
	if err = db.QueryRowContext(ctx, "SELECT body FROM resources WHERE project='' AND kind='system' AND id='history'").Scan(&ro); err != nil || ro != "true" {
		return errors.New("备份缺少历史模式标记")
	}
	if err = checkSparkHistory(ctx, db); err != nil {
		return err
	}
	if err = checkHiveHistory(ctx, db); err != nil {
		return err
	}
	check, err := included(ctx, db)
	if err != nil || len(check)+1 != len(m.Entries) {
		return errors.New("清单与历史库不一致")
	}
	for i, e := range check {
		if e != m.Entries[i] {
			return errors.New("工件清单缺失或重复")
		}
	}
	return nil
}

// Transfer never writes to an existing destination. A failed attempt only
// removes its own newly created, private staging directory.
func Transfer(ctx context.Context, mode, source, target, want string) (string, error) {
	if source == "" || target == "" || mode != "snapshot" && mode != "restore" {
		return "", errors.New("需要 snapshot 或 restore、源目录和新目标目录")
	}
	src, err := filepath.Abs(source)
	if err != nil {
		return "", err
	}
	dest, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(dest, src+string(filepath.Separator)) {
		return "", errors.New("备份目标不能在源目录中")
	}
	from, err := privateRoot(src)
	if err != nil {
		return "", err
	}
	defer from.Close()
	if err = os.Mkdir(dest, 0700); err != nil {
		return "", err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dest)
		}
	}()
	if err = os.WriteFile(filepath.Join(dest, ".incomplete"), nil, 0600); err != nil {
		return "", err
	}
	var hash string
	if mode == "snapshot" {
		hash, err = snapshot(ctx, src, dest, from)
	} else {
		hash = want
		err = restore(ctx, from, dest, want)
	}
	if err == nil {
		err = os.Remove(filepath.Join(dest, ".incomplete"))
	}
	keep = err == nil
	return hash, err
}

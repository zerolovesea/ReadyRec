package sink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

type hiveConfig struct {
	URL, User, Password, Table, Location, Java, Classpath string
}

var hiveTable = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}[.][a-z][a-z0-9_]{0,63}$`)
var hiveLocation = regexp.MustCompile(`^(file:/|hdfs://[a-zA-Z0-9._:-]+/)[a-zA-Z0-9/_.-]+$`)

func hiveScope(t *target) (string, error) {
	h := t.credentials.Hive
	if h == nil || !filepath.IsAbs(h.Java) || h.Classpath == "" || !strings.HasPrefix(h.URL, "jdbc:hive2://") ||
		!hiveTable.MatchString(h.Table) || !hiveLocation.MatchString(h.Location) ||
		strings.Contains(h.Location, "..") || strings.HasSuffix(h.Location, "/") || len(t.By) != 1 {
		return "", badConfig
	}
	scope, err := hdfsScope(t)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(h.Location, "file:") && h.Location != "file:"+t.credentials.Mount {
		return "", badConfig
	}
	return scope, nil
}

// hiveDetail 与预建表非分区列顺序一致，日期、场景、交付号只写入分区元数据。
type hiveDetail struct {
	Seed       string `parquet:"seed_id"`
	Item       string `parquet:"item_id"`
	Rank       int32  `parquet:"pos"`
	Reason     string `parquet:"reason"`
	Build      string `parquet:"build_id"`
	Generation int64  `parquet:"generation"`
	Until      string `parquet:"valid_until"`
}

func writeHivePart(dir string, i int, data []detail, b Batch) (hdfsPart, error) {
	rows := make([]hiveDetail, len(data))
	for j, v := range data {
		rows[j] = hiveDetail{v.Key, v.Item, v.Rank, v.Reason, v.Build, v.Generation, b.Until.UTC().Format(time.RFC3339Nano)}
	}
	return parquetPart(dir, "data", i, rows)
}

func (m hdfsManifest) readHivePart(dir string, i int, p hdfsPart) ([]detail, error) {
	rows, err := readPart[hiveDetail](dir, "data", i, p)
	if err != nil {
		return nil, err
	}
	out := make([]detail, len(rows))
	for j, v := range rows {
		if v.Until != m.Until.UTC().Format(time.RFC3339Nano) || v.Generation != m.Spec.Generation || v.Build != m.Spec.Build {
			return nil, errUnknown
		}
		out[j] = detail{m.Spec.Date, m.Spec.Scene, m.ID, v.Seed, v.Item, v.Rank, v.Reason, v.Build, v.Generation, m.Until.UnixMicro()}
	}
	return out, nil
}

// 匿名管道承载 JDBC 登录信息，子进程不继承服务令牌。提交超时不代表登记失败。
func hiveJDBC(ctx context.Context, t *target, b Batch, action string) bool {
	h := t.credentials.Hive
	request, err := json.Marshal(map[string]any{
		"url": h.URL, "user": h.User, "password": h.Password, "action": action, "table": h.Table,
		"dt": strings.ReplaceAll(b.Spec.Date, "-", ""), "scene": b.Spec.Scene, "id": b.ID,
		"location": h.Location + "/versions/" + b.ID + "/data", "until": b.Until.UTC().Format(time.RFC3339Nano),
		"rows": b.Rows, "build": b.Spec.Build, "generation": b.Spec.Generation,
	})
	if err != nil {
		return false
	}
	cmd := exec.CommandContext(ctx, h.Java, "-Xmx256m", "-cp", h.Classpath, "org.readyrec.batch.HiveDelivery")
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{"LANG=en_US.UTF-8"}
	cmd.Stdin = bytes.NewReader(request)
	output, err := cmd.Output()
	return err == nil && string(output) == "VERIFIED\n"
}

func commitHive(ctx context.Context, t *target, from string, b Batch) (string, error) {
	root := t.credentials.Mount
	versions := filepath.Join(root, "versions")
	if b.ConfigHash != t.hash || b.Spec.Generation < 0 || !mountDir(root, false) || !mountDir(versions, true) {
		return "", ErrRejected
	}
	dir := filepath.Join(versions, b.ID)
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return lookupHive(ctx, t, b)
	}
	stage, err := os.MkdirTemp(versions, ".stage-")
	if err != nil {
		return "", ErrRejected
	}
	defer os.RemoveAll(stage)
	if !mountDir(filepath.Join(stage, "data"), true) || !mountDir(filepath.Join(stage, "coverage"), true) {
		return "", ErrRejected
	}
	m, err := project(ctx, from, stage, b, 2)
	if err != nil || m.audit(ctx, stage) != nil {
		return "", ErrRejected
	}
	raw, err := json.Marshal(m)
	marker := fmt.Sprintf("%x", sha256.Sum256(raw))
	if err != nil || len(raw) > 8<<20 || write(filepath.Join(stage, "manifest.json"), raw) != nil || write(filepath.Join(stage, "_READY"), []byte(marker)) != nil {
		return "", ErrRejected
	}
	release, err := fence(root, b.Spec)
	if err != nil {
		return "", err
	}
	// 一旦可能已提交，保留锁等待查证，避免晚到的旧代次覆盖后续授权。
	unresolved := false
	defer func() {
		if !unresolved {
			release()
		}
	}()
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return lookupHive(ctx, t, b)
	}
	if !hiveJDBC(ctx, t, b, "prepare") || ctx.Err() != nil || !b.Until.After(time.Now()) {
		return "", ErrRejected
	}
	if err := os.Rename(stage, dir); err != nil {
		return "", errUnknown
	}
	actual, err := checksum(filepath.Join(dir, "manifest.json"))
	seal, readErr := mountedRead(dir, "_READY", 64)
	if err != nil || readErr != nil || actual != marker || string(seal) != marker || !hiveFiles(ctx, dir, m) {
		return "", errUnknown
	}
	unresolved = true
	if !hiveJDBC(ctx, t, b, "commit") {
		return "", errUnknown
	}
	unresolved = false
	return "hive-" + marker, nil
}

// Hive 会扫描目录中的所有可见文件，必须拒绝清单之外的文件和目录重定向。
func hiveFiles(ctx context.Context, dir string, m hdfsManifest) bool {
	if m.Format != 2 {
		return false
	}
	for _, role := range []string{"data", "coverage"} {
		folder := filepath.Join(dir, role)
		if !mountDir(folder, false) {
			return false
		}
		entries, err := os.ReadDir(folder)
		if err != nil || 2*len(entries) != len(m.Parts) {
			return false
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() {
				return false
			}
		}
	}
	return m.audit(ctx, dir) == nil
}

func lookupHive(ctx context.Context, t *target, b Batch) (string, error) {
	root := t.credentials.Mount
	versions := filepath.Join(root, "versions")
	dir := filepath.Join(versions, b.ID)
	if t.hash != b.ConfigHash || !mountDir(root, false) || !mountDir(versions, false) || !mountDir(dir, false) {
		return "", errUnknown
	}
	raw, err := mountedRead(dir, "manifest.json", 8<<20)
	if err != nil {
		return "", errUnknown
	}
	marker, err := mountedRead(dir, "_READY", 64)
	var m hdfsManifest
	if err != nil || string(marker) != fmt.Sprintf("%x", sha256.Sum256(raw)) || json.Unmarshal(raw, &m) != nil ||
		!m.matches(b) ||
		!hiveFiles(ctx, dir, m) || !hiveJDBC(ctx, t, m.Batch, "lookup") {
		return "", errUnknown
	}
	return "hive-" + string(marker), nil
}

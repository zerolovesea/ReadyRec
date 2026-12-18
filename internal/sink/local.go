// Package sink 将已审核长表写到隔离目录，只有带摘要的完成标记才代表本地提交。
package sink

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Spec 是冻结后的交付范围，目录永远由部署方指定，不接收请求路径。
type Spec struct {
	Sink           string `json:"sink_id"`
	Mode           string `json:"mode"`
	By             string `json:"by"`
	Scene          string `json:"scene"`
	K              int    `json:"top_k"`
	Date           string `json:"business_date"`
	Build          string `json:"build_id"`
	Generation     int64  `json:"expected_generation"`
	HiveDateFormat string `json:"hive_date_format,omitempty"`
}

// Batch 包括接收方核对整批及空键所需的证明。
type Batch struct {
	CatalogID  string    `json:"catalog_id,omitempty"`
	ConfigHash string    `json:"config_hash,omitempty"`
	ID         string    `json:"delivery_id"`
	Spec       Spec      `json:"spec"`
	Until      time.Time `json:"valid_until"`
	Rows       int       `json:"row_count"`
	Keys       int       `json:"keys"`
	Empty      int       `json:"empty"`
	Digest     string    `json:"digest"`
	Coverage   string    `json:"coverage_digest"`
}

// Emit 对每个获准查询键调用一次，含空结果。两个数组严格按名次对齐。
type Emit = func(string, []string, []string) error

// Local 只管理一个受信私有根目录。
type Local struct{ Root string }

func checksum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func write(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}

func (l Local) path(id string) string { return filepath.Join(l.Root, id) }

// Stage 逐键写数据及覆盖文件，失败只清理本次独占目录。
func (l Local) Stage(ctx context.Context, b *Batch, produce func(Emit) error) error {
	if err := os.MkdirAll(l.Root, 0700); err != nil {
		return err
	}
	dir := l.path(b.ID)
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(dir)
		}
	}()
	data := filepath.Join(dir, "result.csv")
	coverage := filepath.Join(dir, "coverage.csv")
	f, err := os.OpenFile(data, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	g, err := os.OpenFile(coverage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		f.Close()
		return err
	}
	rows, keys := csv.NewWriter(f), csv.NewWriter(g)
	err = rows.Write([]string{"business_date", "scene", "delivery_id", "query_key", "item_id", "rank", "reason", "build_id", "generation", "valid_until"})
	if err == nil {
		err = keys.Write([]string{"query_key", "count"})
	}
	seen := map[string]bool{}
	if err == nil {
		err = produce(func(key string, items, reasons []string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if key == "" || seen[key] || len(items) != len(reasons) || len(items) > b.Spec.K {
				return errors.New("invalid coverage")
			}
			seen[key] = true
			b.Keys++
			if len(items) == 0 {
				b.Empty++
			}
			if err := keys.Write([]string{key, strconv.Itoa(len(items))}); err != nil {
				return err
			}
			ids := map[string]bool{}
			for i, item := range items {
				if ids[item] || item == "" || reasons[i] == "" {
					return errors.New("invalid candidate")
				}
				ids[item] = true
				if err := rows.Write([]string{b.Spec.Date, b.Spec.Scene, b.ID, key, item, strconv.Itoa(i + 1), reasons[i], b.Spec.Build, strconv.FormatInt(b.Spec.Generation, 10), b.Until.UTC().Format(time.RFC3339Nano)}); err != nil {
					return err
				}
				b.Rows++
			}
			return nil
		})
	}
	rows.Flush()
	keys.Flush()
	if err = errors.Join(err, rows.Error(), keys.Error(), f.Sync(), g.Sync(), f.Close(), g.Close()); err != nil {
		return err
	}
	if b.Rows == 0 {
		return errors.New("empty delivery")
	}
	if b.Digest, err = checksum(data); err != nil {
		return err
	}
	if b.Coverage, err = checksum(coverage); err != nil {
		return err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if err = write(filepath.Join(dir, "manifest.json"), raw); err != nil {
		return err
	}
	ok = true
	return nil
}

func (l Local) verify(b Batch) error {
	dir := l.path(b.ID)
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return err
	}
	var got Batch
	if json.Unmarshal(raw, &got) != nil || got.ID != b.ID || got.Spec != b.Spec || got.Digest != b.Digest || got.Rows != b.Rows || got.Keys < 1 || got.Empty >= got.Keys {
		return errors.New("manifest mismatch")
	}
	if (b.ConfigHash != "" && got.ConfigHash != b.ConfigHash) || (b.CatalogID != "" && got.CatalogID != b.CatalogID) || (b.Coverage != "" && (got.Coverage != b.Coverage || got.Keys != b.Keys || got.Empty != b.Empty || !got.Until.Equal(b.Until))) {
		return errors.New("delivery evidence mismatch")
	}
	for name, want := range map[string]string{"result.csv": b.Digest, "coverage.csv": got.Coverage} {
		actual, err := checksum(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if actual != want {
			return errors.New("delivery checksum mismatch")
		}
	}
	return nil
}

// Commit 先核对封存文件，再原子创建不可覆盖的完成标记。应答不明时仅可 Lookup。
func (l Local) Commit(b Batch) (string, error) {
	if err := l.verify(b); err != nil {
		return "", err
	}
	dir := l.path(b.ID)
	marker := filepath.Join(dir, "_READY")
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return "", err
	}
	if err = write(marker, []byte(fmt.Sprintf("%x", sha256.Sum256(raw)))); err != nil {
		return "", err
	}
	if err = os.Link(marker, filepath.Join(dir, "_SUCCESS")); err != nil {
		return "", err
	}
	return l.Lookup(b)
}

// Lookup 只读核对提交标记及原始内容，缺证据不能判成功。
func (l Local) Lookup(b Batch) (string, error) {
	dir := l.path(b.ID)
	mark, err := os.ReadFile(filepath.Join(dir, "_SUCCESS"))
	if err != nil {
		return "", err
	}
	actual, err := checksum(filepath.Join(dir, "manifest.json"))
	if err != nil || actual != string(mark) {
		return "", errors.New("receipt mismatch")
	}
	if err = l.verify(b); err != nil {
		return "", err
	}
	return "local-" + actual, nil
}

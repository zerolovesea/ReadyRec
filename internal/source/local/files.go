// Package local 从受信登记目录读取课程批次。HTTP 请求不提供文件位置、摘要或授权。
package local

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"readyrec/internal/dataset/history"
)

// File 包含源版本及水位。Complete 表示用该批次历史可严格回放的最晚截止。
type File struct {
	Path     string    `json:"path"`
	SHA      string    `json:"sha256"`
	Start    time.Time `json:"from"`
	Complete time.Time `json:"complete_through"`
	Received time.Time `json:"received_at"`
}

// Batch 由本机登记决定数据源、允许的场景和合法时限。
type Batch struct {
	Source history.Source  `json:"source"`
	Scenes []string        `json:"scenes"`
	Budget string          `json:"budget_ref"`
	Files  map[string]File `json:"files"`
	dir    string
}

// Lookup 只放行完全相符的投影。参考任务文件可直接用于三表静态演示。
func Lookup(ctx context.Context, path string, p history.Prepare) (Batch, error) {
	var config struct {
		Batches []Batch `json:"batches"`
		history.Prepare
	}
	fail := errors.New("SOURCE_NOT_REGISTERED")
	if err := ctx.Err(); err != nil {
		return Batch{}, err
	}
	if p.Source.Driver != "local" || p.Execution.Features != "go" || p.Execution.Score != "go" || p.Execution.Fit != "go" {
		return Batch{}, errors.New("MODEL_UNAVAILABLE")
	}
	if p.Execution.Buckets < 1 || p.Execution.Buckets > 256 {
		return Batch{}, errors.New("BUDGET_EXCEEDED")
	}
	f, err := os.Open(path)
	if err != nil {
		return Batch{}, fail
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil || len(data) >= 4<<20 || json.Unmarshal(data, &config) != nil {
		return Batch{}, fail
	}
	if len(config.Batches) == 0 && config.Source.Evidence == "fixture" {
		config.Source.Driver = "local"
		config.Batches = []Batch{{Source: config.Source, Scenes: config.Samples.History, Budget: config.Execution.Budget, Files: map[string]File{
			"subjects": {Path: "dim_user.csv"}, "catalog": {Path: "dim_course.csv"}, "interactions": {Path: "dwd_user_behavior.csv"},
		}}}
	}
	var result Batch
	for _, b := range config.Batches {
		if b.Source.Batch != p.Source.Batch {
			continue
		}
		if result.Source.Batch != "" || !reflect.DeepEqual(b.Source, p.Source) || b.Budget != p.Execution.Budget {
			return Batch{}, fail
		}
		for _, group := range [][]string{p.Samples.History, p.Samples.Exclude} {
			for _, name := range group {
				if !slices.Contains(b.Scenes, name) {
					return Batch{}, fail
				}
			}
		}
		for role := range b.Source.Roles {
			file := b.Files[role]
			if !filepath.IsLocal(file.Path) {
				return Batch{}, fail
			}
			if b.Source.Evidence == "historical" && (len(file.SHA) != 64 || file.Start.IsZero() || file.Start.After(b.Source.At.AddDate(0, 0, -p.Source.Days)) ||
				file.Complete.Before(b.Source.At) || file.Received.IsZero() || file.Received.Before(file.Complete) || file.Received.After(b.Source.At)) {
				return Batch{}, errors.New("HISTORY_UNPROVEN")
			}
		}
		result = b
	}
	if result.Source.Batch == "" {
		return Batch{}, fail
	}
	result.dir = filepath.Dir(path)
	return result, nil
}

// Scan 对一份投影逐行消费。返回前复核字节摘要，任何错误要求调用方丢弃暂存产物。
func (b Batch) Scan(ctx context.Context, role string, visit func(map[string]string) error) (string, error) {
	file := b.Files[role]
	f, err := os.OpenInRoot(b.dir, file.Path)
	if err != nil {
		return "", errors.New("MISSING_PART")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<30 {
		return "", errors.New("BUDGET_EXCEEDED")
	}
	hash := sha256.New()
	// 限制每一物理行，避免恶意单行吞掉大批内存。课程投影不接受跨行字段。
	scanner := bufio.NewScanner(io.TeeReader(io.LimitReader(f, st.Size()+1), hash))
	if !scanner.Scan() {
		return "", errors.New("MISSING_PART")
	}
	header, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(scanner.Text(), "\ufeff"))).Read()
	if err != nil {
		return "", errors.New("UNKNOWN_COLUMN")
	}
	columns := map[string]int{}
	for i, name := range header {
		if _, ok := columns[name]; ok || name == "" {
			return "", errors.New("UNKNOWN_COLUMN")
		}
		columns[name] = i
	}
	fields := map[string]int{}
	for k, name := range b.Source.Roles[role] {
		if k == "table" || k == "active" {
			continue
		}
		i, ok := columns[name]
		if !ok {
			return "", errors.New("UNKNOWN_COLUMN")
		}
		fields[k] = i
	}
	row := map[string]string{}
	var size int64
	for i := 0; scanner.Scan(); i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if i >= 2_000_000 || role != "interactions" && i >= 500_000 {
			return "", errors.New("BUDGET_EXCEEDED")
		}
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols, err := csv.NewReader(strings.NewReader(line)).Read()
		if err != nil || len(cols) != len(header) || !utf8.ValidString(line) {
			return "", errors.New("INVALID_ROW")
		}
		for field, j := range fields {
			value := cols[j]
			if len(value) > 4096 || field != "tags" && utf8.RuneCountInString(value) > 128 {
				return "", errors.New("BUDGET_EXCEEDED")
			}
			size += int64(len(value))
			row[field] = value
		}
		if role != "interactions" && size > 64<<20 {
			return "", errors.New("BUDGET_EXCEEDED")
		}
		if err := visit(row); err != nil {
			return "", err
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read %s: %w", role, err)
	}
	got := fmt.Sprintf("%x", hash.Sum(nil))
	if file.SHA != "" && file.SHA != got {
		return "", errors.New("INVALID_ARTIFACT")
	}
	return got, nil
}

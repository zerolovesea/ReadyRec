package warehouse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"
)

// Config 只由部署节点提供，路径和每阶段角色不得由任务请求覆盖。
// WorkerRoot 是同一受控挂载点在 Driver 侧的 URI，默认使用本机 Root。
type Config struct {
	Root          string              `json:"root"`
	WorkerRoot    string              `json:"worker_root"`
	Jar           string              `json:"jar"`
	Submit        string              `json:"spark_submit"`
	Gateway       string              `json:"gateway"`
	Queue         string              `json:"queue"`
	Grant         string              `json:"grant_ref"`
	Feature       string              `json:"feature_ref"`
	FullScope     string              `json:"full_scope_ref"`
	Expires       time.Time           `json:"valid_until"`
	ApprovedModel string              `json:"approved_model_digest"`
	Roles         map[string][]string `json:"roles"`
}

func (c Config) roles(phase string) []string {
	if c.Roles != nil {
		return c.Roles[phase]
	}
	switch phase {
	case "prepare":
		return []string{"targets", "facts", "features.user", "features.item", "exclusions"}
	case "fit":
		return []string{"transformer", "neighbors", "popular", "content", "metrics"}
	case "predict":
		return []string{"candidates", "results", "coverage"}
	}
	return nil
}

type guardedReader struct {
	ctx context.Context
	src io.Reader
}

func (r guardedReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(buf)
}

// secureOpen 禁止重定向到其他作业输出。部署目录必须由同一私有挂载只读提供。
func secureOpen(root, name string) (*os.File, error) {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return nil, invalidEvidence
	}
	current := root
	for _, part := range strings.Split(name, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, invalidEvidence
		}
	}
	f, err := os.OpenInRoot(root, name)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, invalidEvidence
	}
	return f, nil
}

func metadata(ctx context.Context, root, name string, limit int64) ([]byte, error) {
	f, err := secureOpen(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(guardedReader{ctx, f}, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, invalidEvidence
	}
	return data, nil
}

func verifyFile(ctx context.Context, root, name, hash string, size, rows int64) error {
	f, err := secureOpen(root, name)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, guardedReader{ctx, f})
	if err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != hash || size >= 0 && size != n {
		return invalidEvidence
	}
	if rows >= 0 {
		p, err := parquet.OpenFile(f, n)
		if err != nil || p.NumRows() != rows {
			return invalidEvidence
		}
	}
	return nil
}

func (c Config) authorize(ctx context.Context, j Job, now time.Time) error {
	if !filepath.IsAbs(c.Root) || !filepath.IsAbs(c.Jar) || !c.Expires.After(now) || !c.Expires.After(j.AsOf) || len(c.roles(j.Phase)) == 0 {
		return invalidConfig
	}
	seen := map[string]bool{}
	for _, role := range c.roles(j.Phase) {
		if !validID.MatchString(role) || seen[role] {
			return invalidConfig
		}
		seen[role] = true
	}
	if len(seen) > 16 {
		return invalidConfig
	}
	if j.Phase == "predict" && j.Mode == "production" && c.ApprovedModel != "" && c.ApprovedModel != j.hashes["model"] {
		return errors.New("MODEL_NOT_APPROVED")
	}
	if err := verifyFile(ctx, filepath.Dir(c.Jar), filepath.Base(c.Jar), j.hashes["code"], -1, -1); err != nil {
		return err
	}
	refs := map[string]string{"grant": c.Grant, "feature": c.Feature, "scope": c.FullScope}
	for name, ref := range j.refs {
		if name != "output" {
			refs[name] = ref
		}
	}
	if j.Output == j.AttemptID {
		return invalidJob
	}
	for name, ref := range refs {
		if !validID.MatchString(ref) || ref == j.AttemptID || ref == j.Output {
			return invalidConfig
		}
		data, err := metadata(ctx, c.Root, ref, 16<<20)
		if err != nil {
			return err
		}
		doc, parseErr := decode(data)
		if digest(data) != j.hashes[name] || parseErr != nil {
			return invalidEvidence
		}
		if name == "plan" {
			plan, ok := doc.(map[string]any)
			if !ok || plan["grant_ref"] != c.Grant || plan["feature_ref"] != c.Feature || plan["scope_ref"] != refs["scope"] {
				return invalidEvidence
			}
			if plan["template"] == "course_home_v1" {
				if j.refs["scope"] != "" {
					return invalidConfig
				}
				when, err := time.Parse(time.RFC3339Nano, asText(plan["as_of"]))
				if err != nil || !when.Equal(j.AsOf) {
					return invalidEvidence
				}
			}
		}
		if name == "budget" {
			var budget struct {
				MaxBuckets int   `json:"max_buckets"`
				MaxRows    int64 `json:"max_rows"`
			}
			if json.Unmarshal(data, &budget) != nil || budget.MaxBuckets < j.BucketCount || budget.MaxRows <= 0 {
				return invalidConfig
			}
		}
	}
	return nil
}

func asText(v any) string { s, _ := v.(string); return s }

var relative = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*$`)

type child struct {
	Name   string `json:"name"`
	Digest string `json:"sha256"`
	Rows   int64  `json:"rows"`
	Bytes  int64  `json:"bytes"`
	First  string `json:"first_key,omitempty"`
	Last   string `json:"last_key,omitempty"`
}

func verifyBucket(ctx context.Context, root string, part Part, used map[string]bool) error {
	data, err := metadata(ctx, root, part.Path, 8<<20)
	if err != nil {
		return err
	}
	if digest(data) != part.Digest {
		return invalidEvidence
	}
	obj, err := decode(data)
	if err != nil {
		return invalidEvidence
	}
	files, ok := obj.([]any)
	if !ok || len(files) > 65536 {
		return invalidEvidence
	}
	var children []child
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&children); err != nil {
		return invalidEvidence
	}
	for _, f := range children {
		if !relative.MatchString(f.Name) || len(f.Name) > 512 || !strings.HasSuffix(f.Name, ".parquet") || f.Rows <= 0 || f.Bytes <= 0 || f.Rows > part.Rows || f.Bytes > part.Bytes {
			return invalidEvidence
		}
		path := filepath.Join(filepath.Dir(part.Path), f.Name)
		if used[path] {
			return invalidEvidence
		}
		used[path] = true
		if err := verifyFile(ctx, root, path, f.Digest, f.Bytes, f.Rows); err != nil {
			return err
		}
		part.Rows -= f.Rows
		part.Bytes -= f.Bytes
	}
	if part.Rows != 0 || part.Bytes != 0 {
		return invalidEvidence
	}
	return nil
}

// VerifyResult 在数据域逐文件验 SHA-256 和 Parquet 记录数。所有子清单通过后才返回。
func (c Config) VerifyResult(ctx context.Context, j Job) (Result, error) {
	var out Result
	if !validID.MatchString(j.Output) {
		return out, invalidJob
	}
	dir := filepath.Join(c.Root, j.Output)
	info, err := os.Lstat(dir)
	if err != nil {
		return out, err
	}
	if !info.IsDir() {
		return out, invalidEvidence
	}
	f, err := secureOpen(dir, "result.json")
	if err != nil {
		return out, err
	}
	defer f.Close()
	h := sha256.New()
	out, err = ParseResult(j, c.roles(j.Phase), io.TeeReader(guardedReader{ctx, f}, h))
	if err != nil {
		return out, err
	}
	metrics, err := metadata(ctx, dir, out.Metrics, 4<<20)
	if err != nil {
		return out, err
	}
	if _, err := decode(metrics); err != nil {
		return out, invalidEvidence
	}
	out.resultDigest, out.metricsDigest = hex.EncodeToString(h.Sum(nil)), digest(metrics)
	totals := map[string]int64{}
	for _, part := range out.Parts {
		if part.Rows > 1<<62-totals[part.Role] {
			return out, invalidEvidence
		}
		totals[part.Role] += part.Rows
	}
	for role, n := range totals {
		if reported, ok := out.Counts[role]; ok && n != reported {
			return out, invalidEvidence
		}
	}
	used := map[string]bool{out.Metrics: true, "result.json": true}
	for _, part := range out.Parts {
		used[part.Path] = true
	}
	for _, part := range out.Parts {
		if err := verifyBucket(ctx, dir, part, used); err != nil {
			return out, err
		}
	}
	return out, nil
}

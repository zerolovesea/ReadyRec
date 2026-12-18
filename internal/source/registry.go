package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"readyrec/internal/dataset"
)

// Input 是由服务端再次授权的逻辑投影，不能携带 URI、表名和 SQL。
type Input struct {
	BatchID  string `json:"batch_id"`
	Name     string
	SourceID string `json:"source_id"`
	Relation string
	Columns  []string
}

type relation struct {
	RootRef       string `yaml:"root_ref"`
	Format        string
	Template      string
	Source        string
	Partition     string
	View          string
	Path          string
	Columns       []string
	PageSize      int `yaml:"page_size"`
	MaxPages      int `yaml:"max_pages"`
	MaxBytes      int `yaml:"max_decoded_bytes"`
	Scene         string
	Action        string
	LookbackHours int `yaml:"lookback_hours"`
}

type connection struct {
	DSN    string `json:"dsn"`
	Origin string `json:"origin"`
	Bearer string `json:"bearer"`
}

type definition struct {
	lake        lakeConfig
	Driver      string
	Ref         string `yaml:"connection_ref"`
	Relations   map[string]relation
	credentials connection
	slot        chan struct{}
}

// Registry 保存部署时冻结的投影白名单。每个来源同时仅允许一个读取尝试。
type Registry struct {
	batches map[string]sealedBatch
	sources map[string]*definition
	client  *http.Client
	now     func() time.Time
}

var safeRef = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
var sqlIdentifier = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_]{0,127}$`)

func configError() error {
	return errors.New("请检查已登记的来源、投影及私有连接配置")
}

func boundedConfig(filename string, private bool) ([]byte, error) {
	info, err := os.Stat(filename)
	if err != nil || !info.Mode().IsRegular() || (private && info.Mode().Perm()&0077 != 0) || info.Size() > 1<<20 {
		return nil, configError()
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, configError()
	}
	return data, nil
}

func loadCredentials(driver, ref string) (connection, error) {
	var c connection
	if !safeRef.MatchString(ref) {
		return c, configError()
	}
	b, err := boundedConfig(os.Getenv("RR_SOURCE_"+strings.ToUpper(ref)+"_FILE"), true)
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
		return c, configError()
	}
	if driver == "http_json" {
		u, err := url.Parse(c.Origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || c.DSN != "" {
			return c, configError()
		}
	} else if c.DSN == "" || c.Origin != "" || c.Bearer != "" {
		return c, configError()
	}
	return c, nil
}

func validRelation(driver string, r relation) bool {
	if len(r.Columns) == 0 || len(r.Columns) > 64 {
		return false
	}
	for i, col := range r.Columns {
		if col == "" || len([]rune(col)) > 256 || slices.Contains(r.Columns[:i], col) {
			return false
		}
		if driver != "http_json" && !sqlIdentifier.MatchString(col) {
			return false
		}
	}
	if driver == "http_json" {
		return r.View == "" && strings.HasPrefix(r.Path, "/") && path.Clean(r.Path) == r.Path && !strings.ContainsAny(r.Path, "?#%\\") && r.MaxPages > 0 && r.MaxPages <= 100 && r.PageSize > 0 && r.PageSize <= 10000 && r.MaxBytes > 0 && r.MaxBytes <= dataset.MaxBytes
	}
	parts := strings.Split(r.View, ".")
	if r.Path != "" || len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		if !sqlIdentifier.MatchString(part) {
			return false
		}
	}
	return true
}

// OpenRegistry 仅读取本机登记和连接引用，网络请求延迟至作业开始。反馈来源由控制库单独授权。
func OpenRegistry(ctx context.Context, filename string, now func() time.Time) (*Registry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if filename == "" {
		return nil, nil
	}
	b, err := boundedConfig(filename, false)
	if err != nil {
		return nil, err
	}
	var config struct {
		Sources map[string]*definition
		Batches map[string]sealedBatch
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if dec.Decode(&config) != nil || dec.Decode(new(any)) != io.EOF || len(config.Sources) == 0 {
		return nil, configError()
	}
	if now == nil {
		now = time.Now
	}
	registry := &Registry{batches: config.Batches, sources: map[string]*definition{}, now: now, client: fixedClient()}
	for id, src := range config.Sources {
		if src == nil || !dataset.ValidID(id) || len(src.Relations) == 0 {
			return nil, configError()
		}
		if src.Driver == "feedback" {
			continue
		}
		if warehouseDriver(src.Driver) {
			if err := src.openLake(config.Sources); err != nil {
				return nil, err
			}
			src.slot = make(chan struct{}, 1)
			registry.sources[id] = src
			continue
		}
		if !slices.Contains([]string{"postgres", "mysql", "http_json"}, src.Driver) {
			return nil, configError()
		}
		for name, r := range src.Relations {
			if !dataset.ValidID(name) || !validRelation(src.Driver, r) {
				return nil, configError()
			}
		}
		src.credentials, err = loadCredentials(src.Driver, src.Ref)
		if err != nil {
			return nil, err
		}
		src.slot = make(chan struct{}, 1)
		registry.sources[id] = src
	}
	return registry, nil
}

// Allowed 在幂等查找及实际读取之前各检查一次投影。缺配置时拒绝。
func (r *Registry) Allowed(sourceID, relation string, columns []string) bool {
	if r == nil || len(columns) == 0 || len(columns) > 64 {
		return false
	}
	src := r.sources[sourceID]
	if src == nil {
		return false
	}
	permitted, ok := src.Relations[relation]
	if !ok {
		return false
	}
	for i, col := range columns {
		if !slices.Contains(permitted.Columns, col) || slices.Contains(columns[:i], col) {
			return false
		}
	}
	return true
}

// List 按逻辑源名和关系名排序，地址、凭据、实际表名均不返回。
func (r *Registry) List() []map[string]any {
	result := []map[string]any{}
	if r == nil {
		return result
	}
	for _, id := range slices.Sorted(maps.Keys(r.sources)) {
		src := r.sources[id]
		for _, name := range slices.Sorted(maps.Keys(src.Relations)) {
			result = append(result, map[string]any{"source_id": id, "relation": name, "driver": src.Driver, "columns": slices.Clone(src.Relations[name].Columns)})
		}
	}
	return result
}

// Read 将同一逻辑 SQL 源下的所有关系置于同一只读可重复读事务，失败不返回片段。
func (r *Registry) Read(ctx context.Context, specs []Input) (map[string]*dataset.Table, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	groups := map[string][]Input{}
	seen := map[string]bool{}
	for _, in := range specs {
		if seen[in.Name] || !r.Allowed(in.SourceID, in.Relation, in.Columns) {
			return nil, dataset.Problem("SOURCE_FORBIDDEN", "请核对逻辑表和列授权")
		}
		if err := r.CheckBatch(in); err != nil {
			return nil, err
		}
		groups[in.SourceID] = append(groups[in.SourceID], in)
		seen[in.Name] = true
	}
	out := map[string]*dataset.Table{}
	var size int64
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		if err := r.group(ctx, id, groups[id], out); err != nil {
			return nil, err
		}
		for _, in := range groups[id] {
			size += out[in.Name].Bytes
			if size > 4*dataset.MaxBytes {
				return nil, dataset.Problem("BUDGET_EXCEEDED", "输入总量超过 40 MiB")
			}
		}
	}
	return out, nil
}

func (r *Registry) group(ctx context.Context, id string, specs []Input, out map[string]*dataset.Table) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	def := r.sources[id]
	select {
	case def.slot <- struct{}{}:
		defer func() { <-def.slot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if warehouseDriver(def.Driver) {
		for _, in := range specs {
			t, err := r.fromLake(ctx, def, in)
			if err != nil {
				return err
			}
			out[in.Name] = t
		}
		return nil
	}
	if def.Driver != "http_json" {
		return r.readSQL(ctx, def, specs, out)
	}
	for _, in := range specs {
		table, err := r.readHTTP(ctx, def, in)
		if err != nil {
			return err
		}
		out[in.Name] = table
	}
	return nil
}

// GrantDigest 绑定此次使用的逻辑投影和登记版本，连接密码不参与授权摘要。
// 部署约定每个 connection_ref 只指向一个物理来源，改库时必须换引用。
func (r *Registry) GrantDigest(in Input) (string, error) {
	if err := r.CheckBatch(in); err != nil {
		return "", err
	}
	d := r.sources[in.SourceID]
	rel := d.Relations[in.Relation]
	rel.Columns = in.Columns
	key := []any{in.SourceID, in.Relation, d.Driver, d.Ref, rel, in.BatchID}
	if in.BatchID != "" {
		b, p := r.partition(in)
		key = append(key, b.Observed, b.Until, p, d.lake.Manifests[p.Manifest])
	}
	return dataset.Digest(key), nil
}

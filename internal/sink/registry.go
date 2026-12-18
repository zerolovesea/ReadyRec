package sink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
)

// ErrRejected 表示提交前已经拒绝，未向接收方发出提交操作。其他错误必须先对账。
var ErrRejected = errors.New("交付未提交，请核对目标、代次、暂存文件与权限")
var errUnknown = errors.New("交付结果未核实，请使用原交付号查询回执")

type target struct {
	Driver      string
	Ref         string `yaml:"connection_ref"`
	Path        string
	Prefix      string `yaml:"table_prefix"`
	Modes       []string
	By          []string
	Scenes      []string
	MaxK        int `yaml:"max_k"`
	credentials credentials
	client      *http.Client
	hash        string
}

type credentials struct {
	SparkHive *sparkHiveConfig `json:"spark_hive"`
	HDFS      string           `json:"hdfs_uri"`
	Gateway   string           `json:"gateway"`
	Hive      *hiveConfig      `json:"hive"`
	CAFile    string           `json:"ca_file"`
	Mount     string           `json:"mount_path"`
	DSN       string           `json:"dsn"`
	Origin    string           `json:"origin"`
	Bearer    string           `json:"bearer"`
}

// Registry 是不可变的接收目标登记。地址、连接信息、物理表名均不进入公开投影。
type Registry struct {
	targets map[string]*target
}

var (
	safeName    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	safeReceipt = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	safeRef     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
	badConfig   = errors.New("请核对交付目标配置、凭据权限与物理范围是否重复")
)

func readConfig(file string, private bool) ([]byte, error) {
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || (private && info.Mode().Perm()&0077 != 0) || info.Size() > 1<<20 {
		return nil, badConfig
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, badConfig
	}
	return raw, nil
}

func (t *target) validate() (string, error) {
	if t.MaxK < 1 || t.MaxK > 20 || !safeRef.MatchString(t.Ref) {
		return "", badConfig
	}
	for _, allowed := range [][]string{t.Modes, t.By, t.Scenes} {
		if len(allowed) == 0 {
			return "", badConfig
		}
		for i, value := range allowed {
			if !safeName.MatchString(value) || slices.Contains(allowed[:i], value) {
				return "", badConfig
			}
		}
	}
	for _, mode := range t.Modes {
		if !slices.Contains([]string{"append", "replace_partition", "upsert"}, mode) {
			return "", badConfig
		}
	}
	for _, entry := range t.By {
		if entry != "item" && entry != "subject" {
			return "", badConfig
		}
	}
	raw, err := readConfig(os.Getenv("RR_SINK_"+strings.ToUpper(t.Ref)+"_FILE"), true)
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&t.credentials) != nil || dec.Decode(new(any)) != io.EOF {
		return "", badConfig
	}
	if t.credentials.SparkHive != nil {
		return sparkHiveScope(t)
	}
	if t.credentials.HDFS != "" || t.credentials.Gateway != "" {
		return directScope(t)
	}
	if t.Driver == "hive" {
		return hiveScope(t)
	}
	if t.credentials.Hive != nil {
		return "", badConfig
	}
	if t.Driver == "hdfs" {
		return hdfsScope(t)
	}
	if t.credentials.Mount != "" || t.Driver != "http_upload" && t.credentials.CAFile != "" {
		return "", badConfig
	}
	if t.Driver == "http_upload" {
		u, err := url.Parse(t.credentials.Origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || t.credentials.DSN != "" || t.Prefix != "" || !strings.HasPrefix(t.Path, "/") || path.Clean(t.Path) != t.Path || strings.ContainsAny(t.Path, "?#%\\") {
			return "", badConfig
		}
		t.client, err = uploadClient(t.credentials.CAFile)
		if err != nil {
			return "", err
		}
		return strings.TrimSuffix(strings.ToLower(u.Host), ":443") + t.Path, nil
	}
	if t.Path != "" || !safeName.MatchString(t.Prefix) || t.credentials.DSN == "" || t.credentials.Origin != "" || t.credentials.Bearer != "" {
		return "", badConfig
	}
	return sqlScope(t)
}

// OpenRegistry 仅在启动时解析受信配置，禁止同一物理目标重复登记。
func OpenRegistry(ctx context.Context, file string) (*Registry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if file == "" {
		return nil, nil
	}
	raw, err := readConfig(file, false)
	if err != nil {
		return nil, err
	}
	var doc struct{ Sinks map[string]*target }
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if dec.Decode(&doc) != nil || dec.Decode(new(any)) != io.EOF || len(doc.Sinks) == 0 {
		return nil, badConfig
	}
	seen := map[string]bool{}
	for id, t := range doc.Sinks {
		if id == "local" || !safeName.MatchString(id) || t == nil {
			return nil, badConfig
		}
		scope, err := t.validate()
		if err != nil || seen[scope] {
			return nil, badConfig
		}
		if t.Driver == "hdfs" || t.Driver == "hive" {
			for other := range seen {
				if strings.HasPrefix(scope, other+"/") || strings.HasPrefix(other, scope+"/") {
					return nil, badConfig
				}
			}
		}
		seen[scope] = true
		if t.credentials.SparkHive != nil {
			raw, err := json.Marshal(t.credentials)
			if err != nil {
				return nil, badConfig
			}
			scope = scope + "@" + string(raw) + "@" + t.credentials.SparkHive.binaries
		} else if t.Driver == "hive" {
			h := t.credentials.Hive
			identity := "hive:" + h.URL + "/" + h.Table
			if seen[identity] {
				return nil, badConfig
			}
			seen[identity] = true
			scope = identity + "@" + scope + "@" + h.Location
		}
		serialized, err := json.Marshal([]any{id, scope, t})
		if err != nil {
			return nil, badConfig
		}
		digest := sha256.Sum256(serialized)
		t.hash = hex.EncodeToString(digest[:])
	}
	// 所有凭据都已读入，再做跨目标校验，不能依赖 map 的遍历顺序。
	n := 0
	for _, t := range doc.Sinks {
		if h := t.credentials.SparkHive; h != nil {
			n++
			if n > 256 || !validHiveParent(doc.Sinks[h.Parent], t) {
				return nil, badConfig
			}
		}
	}
	return &Registry{targets: doc.Sinks}, nil
}

// List 仅向管理端返回授权范围，不含实际连接或路径。
func (r *Registry) List() []map[string]any {
	result := []map[string]any{}
	if r == nil {
		return result
	}
	for _, id := range slices.Sorted(maps.Keys(r.targets)) {
		t := r.targets[id]
		// Spark Hive 子目标只经当前工作区的授权投影发现。
		if t.credentials.SparkHive != nil {
			continue
		}
		result = append(result, map[string]any{"sink_id": id, "driver": t.Driver, "modes": slices.Clone(t.Modes), "by": slices.Clone(t.By), "scenes": slices.Clone(t.Scenes), "max_k": t.MaxK})
	}
	return result
}

// Allowed 检查目标范围。实时资格、代次和主体交付许可仍由调用方在提交前复核。
func (r *Registry) Allowed(spec Spec) bool {
	if r == nil {
		return false
	}
	t := r.targets[spec.Sink]
	_, err := time.Parse(time.DateOnly, spec.Date)
	return t != nil && t.allowsDateFormat(spec.HiveDateFormat) && err == nil && spec.K > 0 && spec.K <= t.MaxK && slices.Contains(t.Modes, spec.Mode) && slices.Contains(t.By, spec.By) && slices.Contains(t.Scenes, spec.Scene)
}

// ConfigHash 绑定物理范围和授权。未登记返回空串，凭据内容不进入账本。
func (r *Registry) ConfigHash(sinkID string) string {
	if r == nil || r.targets[sinkID] == nil {
		return ""
	}
	return r.targets[sinkID].hash
}

// Commit 从本机封存副本发起一次提交。应答不明只能用 Lookup 核实，不能二次投递。
func (r *Registry) Commit(ctx context.Context, root string, b Batch) (string, error) {
	if !r.Allowed(b.Spec) || (b.ConfigHash != "" && b.ConfigHash != r.ConfigHash(b.Spec.Sink)) || !safeReceipt.MatchString(b.ID) || !b.Until.After(time.Now()) || b.Rows <= 0 || b.Keys < 1 || b.Empty >= b.Keys {
		return "", ErrRejected
	}
	local := Local{Root: root}
	if local.verify(b) != nil || ctx.Err() != nil {
		return "", ErrRejected
	}
	t := r.targets[b.Spec.Sink]
	if t.credentials.SparkHive != nil {
		return sparkHiveDelivery(ctx, t, local.path(b.ID), b)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if t.Driver == "http_upload" {
		return r.upload(ctx, t, local.path(b.ID), b)
	}
	if t.Driver == "hive" {
		return commitHive(ctx, t, local.path(b.ID), b)
	}
	if t.credentials.Gateway != "" {
		return directHDFS(ctx, t, local.path(b.ID), b)
	}
	if t.Driver == "hdfs" {
		return commitHDFS(ctx, t, local.path(b.ID), b)
	}
	return commitSQL(ctx, t, local.path(b.ID), b)
}

// Lookup 仅按原交付号查询并核对行数、摘要。调用方须先核对登记摘要未变化。
func (r *Registry) Lookup(ctx context.Context, b Batch) (string, error) {
	if !r.Allowed(b.Spec) || (b.ConfigHash != "" && b.ConfigHash != r.ConfigHash(b.Spec.Sink)) || !safeReceipt.MatchString(b.ID) || b.Rows <= 0 || len(b.Digest) != 64 {
		return "", errUnknown
	}
	if t := r.targets[b.Spec.Sink]; t.credentials.SparkHive != nil {
		return sparkHiveDelivery(ctx, t, "", b)
	}
	timeout := 15 * time.Second
	if r.targets[b.Spec.Sink].credentials.Gateway != "" {
		timeout = 2 * time.Minute
	} else if r.targets[b.Spec.Sink].Driver == "hive" {
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	t := r.targets[b.Spec.Sink]
	if t.Driver == "http_upload" {
		return r.receipt(ctx, t, b)
	}
	if t.Driver == "hive" {
		return lookupHive(ctx, t, b)
	}
	if t.credentials.Gateway != "" {
		return directHDFS(ctx, t, "", b)
	}
	if t.Driver == "hdfs" {
		return lookupHDFS(ctx, t, b)
	}
	return lookupSQL(ctx, t, b)
}

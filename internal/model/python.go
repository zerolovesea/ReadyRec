// Package model 管理可选的受信 CPU 单步训练进程。外部输入不能指定命令或执行文件。
package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"readyrec/docs/reference/models"
	"readyrec/internal/dataset"
	"readyrec/internal/engine"
)

//go:embed next.py
var entry []byte

// Python 暴露自检通过的工厂目录。初始化后只读，不保存训练尝试目录。
type Python struct {
	Catalog    []map[string]any
	executable string
	runtime    string
	models     map[string]factory
}

type factory struct {
	schema   *jsonschema.Schema
	defaults map[string]any
}

func unavailable() error {
	return dataset.Problem("TRAINING_UNAVAILABLE", "请检查 Python 3.12、PyTorch、jsonschema 与 CPU 自检结果")
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func factoryKey(name string, version int) string { return fmt.Sprintf("%s@%d", name, version) }

// Open 仅接受受信部署配置中的绝对路径，逐一运行微批自检。重复工厂或无效参数定义使注册失败。
func Open(ctx context.Context, path string) (*Python, error) {
	if !filepath.IsAbs(path) {
		return nil, unavailable()
	}
	p := &Python{executable: path, models: map[string]factory{}}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "readyrec-probe-")
	if err != nil {
		return nil, fmt.Errorf("create model probe: %w", err)
	}
	defer os.RemoveAll(dir)
	stdout, err := p.run(ctx, dir, "probe")
	if err != nil {
		return nil, unavailable()
	}
	var probe struct {
		Catalog []map[string]any
		Python  string
		Torch   string
	}
	if json.Unmarshal(stdout, &probe) != nil || len(probe.Catalog) == 0 || !strings.HasPrefix(probe.Python, "3.12.") || probe.Torch == "" {
		return nil, unavailable()
	}
	registry, _ := models.Files.ReadFile("registry.py")
	next, _ := models.Files.ReadFile("next_item.py")
	p.runtime = dataset.Digest([]any{"cpu", runtime.GOOS, runtime.GOARCH, probe.Python, probe.Torch, hash(entry), hash(registry), hash(next)})
	p.Catalog = probe.Catalog
	for _, descriptor := range p.Catalog {
		name, ok := descriptor["name"].(string)
		version, valid := descriptor["version"].(float64)
		if !ok || !valid || descriptor["slot"] != "next_item_v1" {
			return nil, unavailable()
		}
		key := factoryKey(name, int(version))
		if _, exists := p.models[key]; exists {
			return nil, unavailable()
		}
		raw, ok := descriptor["params_schema"].(map[string]any)
		if !ok {
			return nil, unavailable()
		}
		compiler := jsonschema.NewCompiler()
		if err := compiler.AddResource("params.json", raw); err != nil {
			return nil, unavailable()
		}
		schema, err := compiler.Compile("params.json")
		if err != nil {
			return nil, unavailable()
		}
		props, ok := raw["properties"].(map[string]any)
		if !ok {
			return nil, unavailable()
		}
		defaults := map[string]any{}
		for k, field := range props {
			definition, ok := field.(map[string]any)
			if !ok {
				return nil, unavailable()
			}
			defaults[k] = definition["default"]
		}
		if schema.Validate(defaults) != nil {
			return nil, unavailable()
		}
		p.models[key] = factory{schema: schema, defaults: defaults}
	}
	return p, nil
}

// Resolve 在进程启动前校验参数并冻结默认值。返回的环境摘要参与训练签名。
func (p *Python) Resolve(raw json.RawMessage) (json.RawMessage, string, error) {
	if p == nil {
		return nil, "", unavailable()
	}
	if len(raw) == 0 {
		raw = json.RawMessage(`{"name":"next_mlp","version":1,"params":{}}`)
	}
	var spec struct {
		Name    string         `json:"name"`
		Version int            `json:"version"`
		Params  map[string]any `json:"params"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&spec) != nil || spec.Params == nil {
		return nil, "", dataset.Problem("INVALID_MODEL_SPEC", "请核对模型名称、整数版本与参数")
	}
	model, ok := p.models[factoryKey(spec.Name, spec.Version)]
	if !ok {
		return nil, "", dataset.Problem("MODEL_UNAVAILABLE", "请选择已登记的单步实现版本")
	}
	if model.schema.Validate(spec.Params) != nil {
		return nil, "", dataset.Problem("INVALID_MODEL_PARAMS", "请按已登记的模型参数范围填写")
	}
	for k, v := range model.defaults {
		if _, ok := spec.Params[k]; !ok {
			spec.Params[k] = v
		}
	}
	frozen, err := json.Marshal(spec)
	return frozen, p.runtime, err
}

type bounded bytes.Buffer

func (b *bounded) Write(data []byte) (int, error) {
	target := (*bytes.Buffer)(b)
	if target.Len()+len(data) > 32768 {
		return 0, io.ErrShortBuffer
	}
	return target.Write(data)
}

func (p *Python) run(ctx context.Context, dir, arg string) ([]byte, error) {
	if err := os.Mkdir(filepath.Join(dir, "models"), 0700); err != nil {
		return nil, err
	}
	for _, name := range []string{"__init__.py", "registry.py", "next_item.py"} {
		raw, err := models.Files.ReadFile(name)
		if err != nil {
			return nil, err
		}
		if err = os.WriteFile(filepath.Join(dir, "models", name), raw, 0600); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "next.py"), entry, 0600); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, p.executable, "-I", "-B", "-u", "next.py", arg)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "TMPDIR=" + dir, "LC_ALL=C", "OMP_NUM_THREADS=1", "MKL_NUM_THREADS=1", "OPENBLAS_NUM_THREADS=1"}
	var stdout, stderr bounded
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, dataset.Problem("TRAINING_FAILED", "训练进程失败，请检查已安装环境、运行时间与内存上限")
	}
	return (*bytes.Buffer)(&stdout).Bytes(), nil
}

func invalidArtifact() error {
	return dataset.Problem("INVALID_ARTIFACT", "训练签名、输出形状或内容不一致，请检查模型版本并重新训练")
}

func readFile(dir, name string, limit int64) ([]byte, error) {
	path := filepath.Join(dir, name)
	meta, err := os.Lstat(path)
	if err != nil || !meta.Mode().IsRegular() || meta.Size() > limit || meta.Size() == 0 {
		return nil, invalidArtifact()
	}
	return os.ReadFile(path)
}

// Fit 只在本次新建的私有目录读写，最长 5 分钟。取消会终止并等待子进程，再清理尝试目录。
func (p *Python) Fit(ctx context.Context, input engine.TrainingInput) (engine.Trained, error) {
	var zero engine.Trained
	if p == nil {
		return zero, unavailable()
	}
	if input.Format != 1 || input.Model != "next_item_v1" || input.Count > 10000 || input.Count < 2 || len(input.Train)+len(input.Valid) > 10000 || len(input.Train) == 0 || len(input.Valid) == 0 || len(input.Digest) != 64 {
		return zero, invalidArtifact()
	}
	for _, pairs := range [][][2]int{input.Train, input.Valid} {
		for _, pair := range pairs {
			if pair[0] < 0 || pair[1] < 0 || pair[0] >= input.Count || pair[1] >= input.Count || pair[0] == pair[1] {
				return zero, invalidArtifact()
			}
		}
	}
	impl, _, err := p.Resolve(input.Implementation)
	if err != nil {
		return zero, err
	}
	input.Implementation = impl
	raw, err := json.Marshal(input)
	if err != nil {
		return zero, err
	}
	dir, err := os.MkdirTemp("", "readyrec-fit-")
	if err != nil {
		return zero, fmt.Errorf("create training directory: %w", err)
	}
	defer os.RemoveAll(dir)
	if err = os.WriteFile(filepath.Join(dir, "input.json"), raw, 0600); err != nil {
		return zero, fmt.Errorf("write training pairs: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	digest := hash(raw)
	stdout, err := p.run(ctx, dir, digest)
	if err != nil {
		return zero, err
	}
	result, err := readFile(dir, "result.json", 8<<20)
	if err != nil {
		return zero, err
	}
	weights, err := readFile(dir, "weights.pt", 32<<20)
	if err != nil {
		return zero, err
	}
	return verify(input, digest, result, weights, stdout)
}

func verify(input engine.TrainingInput, digest string, result, weights, stdout []byte) (engine.Trained, error) {
	var zero engine.Trained
	var output struct {
		Format    int
		InputSHA  string `json:"input_sha256"`
		Training  string `json:"training_digest"`
		WeightSHA string `json:"weights_sha256"`
		Epoch     int
		Loss      *float64 `json:"valid_loss"`
		Neighbors []struct {
			Seed  *int
			Items []int
		}
	}
	if json.Unmarshal(result, &output) != nil || output.Format != 1 || output.Training != input.Digest || output.InputSHA != digest || output.WeightSHA != hash(weights) || output.Loss == nil {
		return zero, invalidArtifact()
	}
	lines := bytes.Split(bytes.TrimSpace(stdout), []byte("\n"))
	if len(lines) != 10 {
		return zero, invalidArtifact()
	}
	best := 0
	var loss float64
	for i, line := range lines {
		var progress struct {
			Epoch int
			Loss  *float64 `json:"valid_loss"`
		}
		if json.Unmarshal(line, &progress) != nil || progress.Epoch != i+1 || progress.Loss == nil || *progress.Loss < 0 {
			return zero, invalidArtifact()
		}
		if best == 0 || *progress.Loss < loss {
			best = i + 1
			loss = *progress.Loss
		}
	}
	if output.Epoch != best || *output.Loss != loss {
		return zero, invalidArtifact()
	}
	seeds, targets := map[int]bool{}, map[int]bool{}
	for _, pair := range input.Train {
		seeds[pair[0]] = true
		targets[pair[1]] = true
	}
	if len(output.Neighbors) != len(seeds) {
		return zero, invalidArtifact()
	}
	last := -1
	pools := map[int][]int{}
	for _, row := range output.Neighbors {
		if row.Seed == nil || *row.Seed <= last || !seeds[*row.Seed] {
			return zero, invalidArtifact()
		}
		seed := *row.Seed
		expected := len(targets)
		if targets[seed] {
			expected--
		}
		if len(row.Items) != min(50, expected) {
			return zero, invalidArtifact()
		}
		used := map[int]bool{}
		for _, id := range row.Items {
			if !targets[id] || used[id] || id == seed {
				return zero, invalidArtifact()
			}
			used[id] = true
		}
		last = seed
		pools[seed] = row.Items
	}
	return engine.Trained{Weights: weights, Epoch: best, Loss: loss, Neighbors: pools}, nil
}

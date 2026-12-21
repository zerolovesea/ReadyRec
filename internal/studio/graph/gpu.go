package graph

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"readyrec/internal/studio/data"
	"readyrec/internal/studio/trainer"
)

// GPU permission is separate from a grant to read Hive on the gateway. Even
// with a valid project grant the exact source tables must be enabled here.
type gpuSite struct {
	Alias  string   `json:"alias"`
	Movie  bool     `json:"movielens"`
	Tables []string `json:"tables"`
}

// GPUInfo describes the accelerator identified during preflight.
type GPUInfo struct {
	Device    string `json:"device"`
	Version   string `json:"version"`
	Memory    int    `json:"memory_mb"`
	Code      string `json:"code_digest"`
	Site      string `json:"site_digest"`
	Secondary string `json:"secondary_digest,omitempty"`
}
type gpuStatus struct {
	GPUInfo
	Free       int    `json:"free_mb"`
	Enabled    bool   `json:"enabled"`
	Reason     string `json:"reason"`
	LLMRuntime bool   `json:"llm4rec_runtime"`
	LLMWeights bool   `json:"llm4rec_weights"`
}
type gpuProbe struct {
	sync.Mutex
	statusAt time.Time
	last     gpuStatus
}

// TorchProgress reports the latest measurements from the remote training worker.
type TorchProgress struct {
	Epochs  []metrics `json:"epochs"`
	Best    int       `json:"best_epoch"`
	Device  string    `json:"device"`
	Version string    `json:"torch_version"`
}

var gpuDenied = errors.New("请单独登记该来源的 GPU 数值投影授权")
var gpuOffline = errors.New("请检查 GPU 节点、PyTorch 环境与 SSH 连接")

//go:embed pytorch/runner.py pytorch/models.py pytorch/generative.py pytorch/evaluation.py pytorch/samples.py gpu-worker.sh
var torchFS embed.FS

func torchSources() map[string][]byte {
	files := make(map[string][]byte)
	for _, name := range []string{"pytorch/runner.py", "pytorch/models.py", "pytorch/generative.py", "pytorch/evaluation.py", "pytorch/samples.py", "gpu-worker.sh"} {
		b, _ := torchFS.ReadFile(name)
		files[filepath.Base(name)] = b
	}
	return files
}

var torchCode = digest(torchSources())

func gpuConfig() (gpuSite, error) {
	const path = ".rr-private/torch.json"
	var site gpuSite
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > 65536 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return site, gpuDenied
	}
	raw, err := os.ReadFile(path)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&site) != nil || dec.Decode(&struct{}{}) != io.EOF || !aliasRE.MatchString(site.Alias) {
		return gpuSite{}, gpuDenied
	}
	return site, nil
}
func secureShell(ctx context.Context, alias, cmd string, gpu bool) *exec.Cmd {
	args := []string{"-T", "-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=12", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"}
	{
		// OpenSSH adds a random suffix before binding. Stay below macOS sun_path.
		sock := ".rr-private/s-%C"
		if gpu {
			sock = ".rr-private/%C"
		}
		args = append(args, "-o", "ControlMaster=auto", "-o", "ControlPersist=300", "-o", "ControlPath="+sock)
	}
	return exec.CommandContext(ctx, "ssh", append(args, alias, cmd)...)
}
func (p *gpuProbe) status(ctx context.Context) gpuStatus {
	cfg, err := gpuConfig()
	if err != nil {
		return gpuStatus{Reason: "尚未登记 GPU 节点"}
	}
	p.Lock()
	defer p.Unlock()
	if p.last.Site == digest(cfg) && time.Since(p.statusAt) < 20*time.Second {
		return p.last
	}
	child, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	// Report optional LLM dependencies separately. The worker verifies the
	// pinned checksum when loading weights, never on the dashboard poll path.
	raw, err := secureShell(child, cfg.Alias, `cd "$HOME/.readyrec-studio-torch" && env/bin/python -I -B -c 'import torch,json,numpy,os
assert torch.cuda.is_available()
free,total=torch.cuda.mem_get_info(0)
try:
    from safetensors.torch import load
    runtime=hasattr(torch.nn.functional,"rms_norm") and hasattr(torch.nn.functional,"scaled_dot_product_attention")
except Exception:
    runtime=False
weights="SmolLM2-135M/model.safetensors"
print(json.dumps(dict(device=torch.cuda.get_device_name(0),version=str(torch.__version__),free_mb=free//1048576,memory_mb=total//1048576,
    llm4rec_runtime=runtime,llm4rec_weights=os.path.isfile(weights) and os.access(weights,os.R_OK))))'`, true).Output()
	var info gpuStatus
	valid := regexp.MustCompile("^[a-zA-Z0-9 +_.()/-]{1,96}$")
	if err != nil || len(raw) > 1024 || json.Unmarshal(raw, &info) != nil || !valid.MatchString(info.Device) || !valid.MatchString(info.Version) || info.Memory <= 0 || info.Free < 0 || info.Free > info.Memory {
		return gpuStatus{Reason: gpuOffline.Error()}
	}
	info.Enabled = true
	info.Code, info.Site = torchCode, digest(cfg)
	p.last, p.statusAt = info, time.Now()
	return info
}

func (s *service) authorizeGPU(ctx context.Context, project string, p Plan) error {
	cfg, err := gpuConfig()
	if err != nil || p.GPU == nil || p.GPU.Code != torchCode || p.GPU.Site != digest(cfg) || !trainer.IsTorch(p.Config.Algorithm) {
		return gpuDenied
	}
	if !p.Hive {
		if cfg.Movie && p.Rows == 100000 {
			return nil
		}
		return gpuDenied
	}
	var v data.FeatureVersion
	var snap data.Snapshot
	if s.st.Get(ctx, project, "feature_version", p.Config.FeatureVersion, &v) != nil || !v.Hive || s.st.Get(ctx, project, "snapshot", v.SnapshotID, &snap) != nil || len(snap.Tables) == 0 {
		return gpuDenied
	}
	if err := checkProjection(v.Recipe); err != nil {
		return err
	}
	for _, t := range snap.Tables {
		if t.Hive == nil || !slices.Contains(cfg.Tables, t.Hive.Database+"."+t.Hive.Table) || s.verifyGrant(ctx, project, *t.Hive, t.Columns) != nil {
			return gpuDenied
		}
	}
	return nil
}
func (s *service) prepareGPU(ctx context.Context, project string, p *Plan, d *data.Dataset, v data.FeatureVersion, draft bool) error {
	if p.Rows > 100000 {
		return errors.New("此 GPU 交换通道限单份数据，最多 10 万行")
	}
	var info GPUInfo
	if trainer.MultiTorch(p.Config.Algorithm) {
		id := p.Config.Params.Torch.SecondaryVersion
		var other data.SparkInput
		var err error
		if p.Hive {
			other, err = data.InspectHive(ctx, s.st, project, id)
		} else {
			other, err = data.InspectSpark(ctx, s.st, project, id, s.movie)
		}
		if err != nil || other.Version.ID == v.ID || v.SnapshotID != other.Version.SnapshotID || other.Version.LabelKind != "binary" || other.Rows != len(d.Rows) {
			return errors.New("第二目标须使用同一快照的独立二元标签版本")
		}
		aux, err := data.Load(ctx, s.st, project, id)
		if err != nil {
			return err
		}
		if err = pairedTargets(v.Recipe, other.Version.Recipe, d, aux, p.Config.Algorithm == "torch_esmm"); err != nil {
			return err
		}
		info.Secondary = other.Digest
	}
	if draft {
		return nil
	}
	gpu := s.torch.status(ctx)
	if !gpu.Enabled {
		return errors.New(gpu.Reason)
	}
	if p.Config.Algorithm == "torch_llm4rec" {
		if !gpu.LLMRuntime {
			return errors.New("请在 GPU 工作器环境安装 safetensors 和支持 RMSNorm、缩放点积注意力的 PyTorch")
		}
		if !gpu.LLMWeights {
			return errors.New("请在 GPU 工作器放置可读的 SmolLM2-135M 权重文件 ~/.readyrec-studio-torch/SmolLM2-135M/model.safetensors")
		}
	}
	gpu.Secondary = info.Secondary
	p.GPU = &gpu.GPUInfo
	return s.authorizeGPU(ctx, project, *p)
}
func pairedTargets(a, b data.Recipe, d, other *data.Dataset, esmm bool) error {
	if a.Label == b.Label && a.Threshold == b.Threshold || len(d.Rows) != len(other.Rows) {
		return errors.New("请使用不同的标签字段或正例阈值并保持同一切分")
	}
	for _, target := range []string{b.Label, b.LabelReady} {
		if target == "" || target == a.Label && target != b.LabelReady {
			continue
		}
		for _, node := range a.Nodes {
			if !node.FromFeature && node.Column == target || !node.OtherFeature && node.Other == target {
				return errors.New("第二目标不能作为输入特征")
			}
		}
		if slices.Contains([]string{a.User, a.Item, a.Weight, a.Group, a.Time, a.Available}, target) {
			return errors.New("第二目标不能作为输入键、样本权重或时间列")
		}
	}
	rows := make(map[string]data.Sample, len(other.Rows))
	for _, r := range other.Rows {
		rows[r.ID] = r
	}
	different, positive, negative := false, false, false
	for _, r := range d.Rows {
		v, ok := rows[r.ID]
		if !ok || v.Split != r.Split || v.User != r.User || v.Item != r.Item || v.Time != r.Time || v.Known != r.Known {
			return errors.New("双目标需按行号、主体、物品、时间、标签可知时间和数据切分对齐")
		}
		if esmm && r.Y < v.Y {
			return errors.New("ESMM 的转化正例必须同时是点击正例")
		}
		if r.Split == "train" && r.Weight > 0 {
			different = different || r.Y != v.Y
			positive = positive || v.Y == 1
			negative = negative || v.Y == 0
		}
	}
	if !positive || !negative {
		return errors.New("第二目标在有效训练行中必须同时含正负例")
	}
	if !different {
		return errors.New("两个目标在有效训练行中没有差异")
	}
	return nil
}

func checkProjection(r data.Recipe) error {
	key := func(c string) bool {
		return c != "" && (strings.EqualFold(c, r.User) || strings.EqualFold(c, r.Item) || strings.EqualFold(c, r.Group) || strings.EqualFold(c, "id") || strings.HasSuffix(strings.ToLower(c), "_id"))
	}
	if key(r.Weight) || key(r.Time) || key(r.Available) || key(r.LabelReady) || key(r.Label) && r.LabelKind == "regression" {
		return errors.New("GPU 投影禁止将标识字段用作权重、时间或回归标签")
	}
	for _, n := range r.Nodes {
		if slices.Contains([]string{"count", "hash", "missing", "cross"}, n.Op) {
			continue
		}
		if !n.FromFeature && key(n.Column) || !n.OtherFeature && key(n.Other) {
			return errors.New("GPU 投影禁止直接传送标识字段，请先做哈希编码")
		}
	}
	return nil
}

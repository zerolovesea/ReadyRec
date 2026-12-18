package graph

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"readyrec/internal/studio/core"
	"readyrec/internal/studio/trainer"
)

// Snapshot identifies a numeric projection already produced by the site.
// No local or remote path comes from a client request.
type Snapshot struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	FeatureDate string         `json:"feature_date"`
	LabelDate   string         `json:"label_date"`
	Columns     []string       `json:"columns"`
	Folds       map[string]int `json:"folds"`
	Positive    int            `json:"positive"`
	Negative    int            `json:"negative"`
	App         string         `json:"app"`
	Digest      string         `json:"digest"`
}

type snapshotGrant struct {
	Project  string   `json:"project"`
	Site     string   `json:"site_digest"`
	GPU      string   `json:"gpu_digest"`
	Snapshot Snapshot `json:"snapshot"`
}

type snapshotRequest struct {
	Digest    string  `json:"digest"`
	Version   string  `json:"version_name"`
	Epochs    int     `json:"epochs"`
	BatchSize int     `json:"batch_size"`
	Rate      float64 `json:"learning_rate"`
}

const snapshotDir = ".rr-private/gpu-snapshots"

var (
	snapshotID     = regexp.MustCompile(`^seed\.[a-zA-Z0-9]{8}$`)
	snapshotColumn = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

func snapshotName(v string, max int) bool {
	return v != "" && len(v) <= max && strings.TrimSpace(v) == v && !strings.ContainsAny(v, "/\\") &&
		v != "." && v != ".." && strings.IndexFunc(v, unicode.IsControl) < 0
}

func (v snapshotRequest) valid() bool {
	return hashRE.MatchString(v.Digest) && snapshotName(v.Version, 96) && utf8.RuneCountInString(v.Version) <= 32 &&
		v.Epochs >= 1 && v.Epochs <= 100 &&
		v.BatchSize >= 16 && v.BatchSize <= 1024 && v.Rate > 0 && v.Rate <= 1
}

func (v Snapshot) valid() bool {
	feature, err := time.Parse(time.DateOnly, v.FeatureDate)
	label, labelErr := time.Parse(time.DateOnly, v.LabelDate)
	if !snapshotID.MatchString(v.ID) || !snapshotName(v.Name, 120) || !hashRE.MatchString(v.Digest) ||
		!appRE.MatchString(v.App) || err != nil || labelErr != nil || !feature.Before(label) ||
		len(v.Columns) < 1 || len(v.Columns) > 32 || len(v.Folds) != 3 ||
		v.Positive < 1 || v.Positive > 100000 || v.Negative < 1 || v.Negative > 100000 {
		return false
	}
	seen := make(map[string]bool)
	for _, name := range v.Columns {
		key := strings.ToLower(name)
		if !snapshotColumn.MatchString(name) || seen[key] || key == "id" || strings.HasSuffix(key, "_id") {
			return false
		}
		seen[key] = true
	}
	total := 0
	for _, key := range []string{"train", "valid", "test"} {
		n := v.Folds[key]
		if n < 1 || n > 100000 {
			return false
		}
		total += n
	}
	return total <= 100000 && total == v.Positive+v.Negative
}

func snapshotMode(info os.FileInfo, mode os.FileMode) bool {
	if info == nil || info.Mode() != mode {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Getuid()) && (info.IsDir() || st.Nlink == 1)
}

// Reject ambiguous grants and requests. encoding/json normally accepts
// duplicate fields and case-insensitive aliases for the same struct field.
func decodeSnapshot(r io.Reader, dst any) bool {
	raw, err := io.ReadAll(io.LimitReader(r, 65537))
	if err != nil || len(raw) > 65536 || !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil && snapshotFields(raw)
}

func snapshotFields(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		k, err := d.Token()
		key, ok := k.(string)
		if err != nil || !ok || key != strings.ToLower(key) || seen[key] {
			return false
		}
		seen[key] = true
		var value json.RawMessage
		if d.Decode(&value) != nil || value[0] == '{' && !snapshotFields(value) {
			return false
		}
	}
	return true
}

func readGrant(root *os.Root, name string) (snapshotGrant, bool) {
	var g snapshotGrant
	before, err := root.Lstat(name)
	if err != nil || !snapshotMode(before, 0600) || before.Size() > 65536 {
		return g, false
	}
	f, err := root.Open(name)
	if err != nil {
		return g, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) || !snapshotMode(info, 0600) || info.Size() > 65536 {
		return g, false
	}
	ok := decodeSnapshot(f, &g)
	return g, ok
}

func (s *service) snapshots(project string) []Snapshot {
	out := []Snapshot{}
	if project == "" || s.reason != "" {
		return out
	}
	for _, dir := range []string{".rr-private", snapshotDir} {
		info, err := os.Lstat(dir)
		if err != nil || !snapshotMode(info, os.ModeDir|0700) {
			return out
		}
	}
	cfg, err := gpuConfig()
	if err != nil {
		return out
	}
	root, err := os.OpenRoot(snapshotDir)
	if err != nil {
		return out
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return out
	}
	gpu, site := digest(cfg), digest(s.g.site)
	for _, entry := range files {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || !snapshotID.MatchString(strings.TrimSuffix(name, ".json")) {
			continue
		}
		g, ok := readGrant(root, name)
		if ok && g.Project == project && g.GPU == gpu && g.Site == site && name == g.Snapshot.ID+".json" && g.Snapshot.valid() {
			out = append(out, g.Snapshot)
		}
	}
	return out
}

func (s *service) snapshotPlan(v Snapshot, input snapshotRequest, gpu GPUInfo, id string, expires time.Time) Plan {
	params := trainer.Params{
		Timeout: 1800, Epochs: input.Epochs, LearningRate: input.Rate, L2: .001, Tolerance: .0001,
		Threshold: .5, Loss: "bce", PositiveWeight: 1, Seed: 42, Intercept: true, Routes: []string{}, Hidden: []int{64, 32},
		Torch: &trainer.TorchOptions{Optimizer: "adamw", Scheduler: "none", BatchSize: input.BatchSize, EmbeddingDim: 64,
			Dropout: .1, Clip: 1, Patience: 3, SequenceLength: 20, Heads: 4, Layers: 2, Experts: 4, Temperature: .1, AMP: true,
			SessionGapMinutes: 30, SecondaryWeight: 1, Utility: .5, SceneIndex: -1, Sampling: "observed"},
	}
	config := trainer.Config{Name: v.Name, VersionName: input.Version, FeatureVersion: v.ID, Algorithm: "torch_mlp", Params: params}
	p := Plan{
		Request: Request{Config: config, Rows: v.Positive + v.Negative, Executors: 1, Cores: 1, Memory: 1024},
		ID:      id, GPU: &gpu, Snapshot: &v, Hive: true, FeatureName: v.Name, Columns: v.Columns, Folds: v.Folds,
		Signature: digest(v), Input: v.Digest, Worker: s.g.code, Site: digest(s.g.site), Expires: expires, Operators: []string{},
	}
	p.Digest = p.sealed()
	return p
}

func (s *service) verifySnapshot(project string, p Plan) bool {
	if p.Snapshot == nil || p.GPU == nil || p.GPU.Code != torchCode || p.GPU.Secondary != "" || p.GPU.Device == "" ||
		p.GPU.Version == "" || p.GPU.Memory <= 0 || !idRE.MatchString(p.ID) || p.Expires.IsZero() ||
		p.Config.Params.Torch == nil || p.Digest != p.sealed() {
		return false
	}
	cfg, err := gpuConfig()
	if err != nil || p.GPU.Site != digest(cfg) {
		return false
	}
	req := snapshotRequest{p.Input, p.Config.VersionName, p.Config.Params.Epochs, p.Config.Params.Torch.BatchSize, p.Config.Params.LearningRate}
	if !req.valid() {
		return false
	}
	for _, v := range s.snapshots(project) {
		if v.ID == p.Snapshot.ID {
			return p.Digest == s.snapshotPlan(v, req, *p.GPU, p.ID, p.Expires).Digest
		}
	}
	return false
}

func (s *service) snapshotTrain(w http.ResponseWriter, r *http.Request) {
	ctx, project, id := r.Context(), r.PathValue("project_id"), r.PathValue("id")
	var input snapshotRequest
	if !decodeSnapshot(r.Body, &input) || !snapshotID.MatchString(id) || !input.valid() {
		core.Error(w, 422, "CONFIG", "请核对快照、版本名、训练轮数、批大小和学习率")
		return
	}
	var v Snapshot
	for _, x := range s.snapshots(project) {
		if x.ID == id && x.Digest == input.Digest {
			v = x
			break
		}
	}
	if v.ID == "" {
		core.Error(w, 409, "INPUT", "快照或站点授权已变化，请刷新后重试")
		return
	}
	key := digest([]string{v.Name, input.Version})
	s.mu.Lock()
	defer s.mu.Unlock()
	var jobID string
	if err := s.st.Get(ctx, project, "spark_version", key, &jobID); err == nil {
		var j Job
		if s.st.Get(ctx, project, kind, jobID, &j) == nil && s.verifySnapshot(project, j.Plan) &&
			j.Plan.Digest == s.snapshotPlan(v, input, *j.Plan.GPU, j.Plan.ID, j.Plan.Expires).Digest {
			core.JSON(w, 200, s.visible(ctx, project, j))
			return
		}
		core.Error(w, 409, "VERSION", "模型版本已存在，请更换版本名")
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		core.Error(w, 503, "VERSION", "版本记录不可用")
		return
	}
	if s.active != "" {
		core.Error(w, 409, "BUSY", "default 队列已有本工作台提交的任务，请等待终态")
		return
	}
	gpu := s.torch.status(ctx)
	if !gpu.Enabled {
		core.Error(w, 422, "GPU", gpu.Reason)
		return
	}
	p := s.snapshotPlan(v, input, gpu.GPUInfo, core.ID("p"), time.Now().UTC().Add(30*time.Minute))
	if !s.verifySnapshot(project, p) {
		core.Error(w, 409, "INPUT", "快照或站点授权已变化，请刷新后重试")
		return
	}
	if s.st.Create(ctx, project, "spark_plan", p.ID, p) != nil {
		core.Error(w, 503, "PLAN", "保存训练计划失败")
		return
	}
	s.create(w, ctx, project, p, false, key)
}

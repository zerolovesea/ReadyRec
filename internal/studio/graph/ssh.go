package graph

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"readyrec/internal/studio/data"
	"readyrec/warehouse/spark"
)

//go:embed remote.sh
var remote string

//go:embed worker.sh
var worker []byte

type site struct{ Alias, Env, Java, Database, Prefix string }
type gateway struct {
	site
	sources map[string][]byte
	code    string
}

var aliasRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
var fileRE = regexp.MustCompile(`^/[a-zA-Z0-9._/-]+$`)

func configuration(ctx context.Context) (gateway, error) {
	var g gateway
	for _, file := range []string{".rr-private", ".rr-private/cluster.env", ".rr-private/hive.env"} {
		if fi, e := os.Lstat(file); e != nil || fi.Mode().Perm()&0077 != 0 ||
			fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) ||
			(file == ".rr-private" && !fi.IsDir()) || (file != ".rr-private" && !fi.Mode().IsRegular()) {
			return g, errors.New("请先登记私有集群及 Hive 授权配置")
		}
	}
	raw, err := exec.CommandContext(ctx, "/bin/bash", "-ec", `source .rr-private/cluster.env || exit 1; source .rr-private/hive.env || exit 1; [[ $RR_QUEUE == default ]] || exit 1; printf '%s\n' "$RR_SSH" "$RR_ENV" "$RR_JAVA_HOME" "$RR_HIVE_DATABASE" "$RR_HIVE_PREFIX"`).Output()
	lines := strings.Split(string(raw), "\n")
	if err != nil || len(lines) != 6 || !aliasRE.MatchString(lines[0]) || !fileRE.MatchString(lines[1]) || !fileRE.MatchString(lines[2]) || !regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$").MatchString(lines[3]) || !regexp.MustCompile("^[a-z][a-z0-9_]{0,25}$").MatchString(lines[4]) {
		return g, errors.New("请核对 default 队列与授权库表前缀")
	}
	g.site = site{lines[0], lines[1], lines[2], lines[3], lines[4]}
	g.sources = map[string][]byte{"worker.sh": worker}
	names, _ := fs.Glob(spark.Graph, "src/main/scala/org/readyrec/batch/Studio*.scala")
	hive, _ := fs.Glob(spark.Graph, "src/main/scala/org/readyrec/batch/HiveFeature*.scala")
	for _, n := range append(names, hive...) {
		b, e := spark.Graph.ReadFile(n)
		if e != nil {
			return g, e
		}
		g.sources[filepath.Base(n)] = b
	}
	g.code = digest(g.sources)
	return g, nil
}

// A completed run may use the reviewed prior worker. Re-load only its exact
// content-addressed sources. Never execute a digest supplied by a client.
func (g gateway) resolve(code string) (gateway, bool) {
	if code == g.code {
		return g, true
	}
	names := []string{"worker.sh", "StudioDelivery.scala", "StudioFeatures.scala", "StudioGraph.scala", "StudioModels.scala", "StudioRank.scala", "StudioRankMath.scala"}
	switch code {
	case "a5ed2914e30deb13c104c94fbe16c5ef729b99168ec4e768a4d4c4f79bae2ee6":
	case "8b71f5d121447afd5fcb0188b30e3788408006978579b08f899207cf133a929a", "998d45fcfa0bc9fb328b31b89c4412f66c338e360b1f2fb890770e24c6357c08":
		names = append(names, "StudioTorch.scala")
		fallthrough
	case "790c5cf284521411e946ac51754aa5b50d21da35d58added1250da0d32b6abc5":
		names = append(names, "StudioIsolation.scala", "StudioSelection.scala")
		fallthrough
	case "f3f58929e2a7a5dbd1794c65a7d369140b282d9ca9df965b35fe161d47dd54e6":
		names = append(names, "StudioTrees.scala", "StudioNetwork.scala", "HiveFeatures.scala", "HiveFeatureOps.scala")
	default:
		return gateway{}, false
	}
	g.sources = make(map[string][]byte)
	for _, name := range names {
		path := filepath.Join(".rr-private", "studio-workers", code, name)
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
			return gateway{}, false
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return gateway{}, false
		}
		g.sources[name] = b
	}
	g.code = digest(g.sources)
	return g, g.code == code
}

type packet struct {
	Cascade     *candidateStep `json:"cascade,omitempty"`
	ID          string         `json:"id"`
	Attempt     string         `json:"attempt"`
	Phase       string         `json:"phase"`
	Rows        int            `json:"rows"`
	Feature     string         `json:"feature_digest"`
	Config      any            `json:"config"`
	Train       string         `json:"train_id"`
	Predict     string         `json:"predict_id"`
	Model       string         `json:"model_digest"`
	Output      string         `json:"output_digest"`
	Target      Target         `json:"target"`
	Destination Destination    `json:"destination"`
	Delivery    string         `json:"delivery_id"`
	Generation  int            `json:"generation"`
	Database    string         `json:"database"`
	Prefix      string         `json:"prefix"`
	Hive        bool           `json:"hive,omitempty"`
}

func pack(g gateway, j record, dir string) ([]byte, error) {
	contents := map[string][]byte{}
	for n, b := range g.sources {
		contents[n] = b
	}
	p := j.Plan
	// Only parameters and integrity references leave the workstation, not free-form display names or approval notes.
	cfg := map[string]any{"algorithm": p.Config.Algorithm, "params": p.Config.Params}
	if p.GPU != nil {
		cfg["gpu"] = p.GPU
		cfg["effective_rows"] = p.Folds["train"] + p.Folds["valid"] + p.Folds["test"]
	}
	if p.selection() {
		order := make([]int, len(p.Columns))
		for i := range order {
			order[i] = i
		}
		slices.SortStableFunc(order, func(a, b int) int { return strings.Compare(p.Columns[a], p.Columns[b]) })
		cfg["order"] = order
	}
	req := packet{j.candidates, j.ID, j.Attempt, j.Phase, p.Rows, p.Input, cfg, j.TrainID, j.PredictID, j.ModelDigest, j.OutputDigest, j.Target, j.Destination, j.DeliveryID, j.Generation, g.Database, g.Prefix, p.Hive}
	b, e := json.Marshal(req)
	if e != nil {
		return nil, e
	}
	contents["request.json"] = b
	if j.Phase == "train" || j.Phase == "benchmark" {
		files := []string{"feature.json"}
		if p.GPU != nil && p.GPU.Secondary != "" {
			files = append(files, "secondary.json")
		}
		if !p.Hive {
			files = append(files, "ratings.jsonl", "movies.jsonl", "users.jsonl")
		}
		for _, file := range files {
			raw, e := os.ReadFile(filepath.Join(dir, file))
			if e != nil {
				return nil, e
			}
			contents[file] = raw
		}
	}
	return archiveFiles(contents)
}
func archiveFiles(contents map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for n, b := range contents {
		if err := tw.WriteHeader(&tar.Header{Name: n, Size: int64(len(b)), Mode: 0600}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(b); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *service) bundle(ctx context.Context, project string, j record) ([]byte, error) {
	g, ok := s.g.resolve(j.Plan.Worker)
	if !ok || j.Plan.Site != digest(s.g.site) || j.Plan.sealed() != j.Plan.Digest {
		return nil, errors.New("计划、执行器或登记授权已改变，请核对版本")
	}
	dir, err := os.MkdirTemp(s.st.Dir(project), "spark-export-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if j.Phase == "train" || j.Phase == "benchmark" {
		var in data.SparkInput
		if j.Plan.Hive {
			in, err = data.ExportHive(ctx, s.st, project, j.Plan.Config.FeatureVersion, dir)
		} else {
			in, err = data.ExportSpark(ctx, s.st, project, j.Plan.Config.FeatureVersion, s.movie, dir)
		}
		if err != nil || in.Digest != j.Plan.Input {
			return nil, errors.New("原始快照、特征版本或输入摘要不一致")
		}
	}
	if j.Plan.GPU != nil && (j.Phase == "train" || j.Phase == "predict") {
		if err := s.authorizeGPU(ctx, project, j.Plan); err != nil {
			return nil, err
		}
		if j.Phase == "train" && j.Plan.GPU.Secondary != "" {
			sub := filepath.Join(dir, "second")
			if err := os.Mkdir(sub, 0700); err != nil {
				return nil, err
			}
			var v data.SparkInput
			id := j.Plan.Config.Params.Torch.SecondaryVersion
			if j.Plan.Hive {
				v, err = data.ExportHive(ctx, s.st, project, id, sub)
			} else {
				v, err = data.ExportSpark(ctx, s.st, project, id, s.movie, sub)
			}
			if err != nil || v.Digest != j.Plan.GPU.Secondary {
				return nil, errors.New("第二目标版本已变更")
			}
			if err := os.Rename(filepath.Join(sub, "feature.json"), filepath.Join(dir, "secondary.json")); err != nil {
				return nil, err
			}
		}
	}
	return pack(g, j, dir)
}

func (g gateway) invoke(ctx context.Context, j record, mode string, payload []byte) (string, error) {
	if !hashRE.MatchString(j.Plan.Worker) || !strings.HasPrefix(j.ID, "g_") || !strings.HasPrefix(j.Attempt, "a_") || !idRE.MatchString(j.ID) || !idRE.MatchString(j.Attempt) || !slices.Contains([]string{"train", "predict", "deliver", "check", "benchmark"}, j.Phase) || !slices.Contains([]string{"submit", "status", "cancel"}, mode) || digest(g.site) != j.Plan.Site {
		return "", errors.New("无效执行域")
	}
	var cmd bytes.Buffer
	budget := 600
	if j.Phase == "train" {
		budget = j.Plan.Config.Params.Timeout
	}
	if j.Phase == "benchmark" {
		budget = 7200
	}
	fmt.Fprintf(&cmd, "export RR_ENV=%s JAVA_HOME=%s\nreadonly job=%s attempt=%s phase=%s mode=%s executors=%d cores=%d memory=%d budget=%d code=%s\n", g.Env, g.Java, j.ID, j.Attempt, j.Phase, mode, j.Plan.Executors, j.Plan.Cores, j.Plan.Memory, budget, j.Plan.Worker)
	if mode == "submit" {
		cmd.WriteString("unpack() { base64 -d <<'PAYLOAD' | tar -xzf - -C \"$1\"\n")
		src := base64.StdEncoding.EncodeToString(payload)
		for len(src) > 0 {
			n := min(128, len(src))
			cmd.WriteString(src[:n])
			cmd.WriteByte('\n')
			src = src[n:]
		}
		cmd.WriteString("PAYLOAD\n}\n")
	}
	cmd.WriteString(remote)
	sub, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	c := secureShell(sub, g.Alias, "bash -s", false)
	c.Stdin = &cmd
	b, err := c.Output()
	if err != nil || len(b) > 2<<20 {
		return "", errors.New("提交节点暂不可达")
	}
	return strings.TrimSpace(string(b)), nil
}

// reachable performs no staging or submission. A connection error here is
// distinguishable from losing the SSH response after a launcher may exist.
func (g gateway) reachable(ctx context.Context) bool {
	if !aliasRE.MatchString(g.Alias) || !fileRE.MatchString(g.Env) || !fileRE.MatchString(g.Java) {
		return false
	}
	sub, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	c := secureShell(sub, g.Alias, "bash -s", false)
	c.Stdin = strings.NewReader(fmt.Sprintf(`set -eo pipefail
export RR_ENV=%s JAVA_HOME=%s
source "$RR_ENV" >/dev/null
test -x "$JAVA_HOME/bin/java" && test -x "$SPARK_HOME/bin/spark-submit" && echo READY
`, g.Env, g.Java))
	raw, err := c.Output()
	return err == nil && strings.TrimSpace(string(raw)) == "READY"
}

package warehouse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Commands 仅支持受信的本地提交节点。执行前由 OpenCommands 绑定受信配置并设置 Ledger。
type Commands struct {
	Config         Config
	Ledger         string
	path, checksum string
}

// OpenCommands 在提交和交付两侧使用同一份严格配置解析，避免大小写别名覆盖授权范围。
func OpenCommands(path string) (Commands, error) {
	path, err := filepath.Abs(path)
	if err != nil || strings.ContainsAny(path, "\r\n\x00") {
		return Commands{}, invalidConfig
	}
	data, err := metadata(context.Background(), filepath.Dir(path), filepath.Base(path), 2<<20)
	if err != nil {
		return Commands{}, err
	}
	obj, err := decode(data)
	fields, ok := obj.(map[string]any)
	var cfg Config
	if err != nil || !ok || json.Unmarshal(data, &cfg) != nil {
		return Commands{}, invalidConfig
	}
	for key, value := range fields {
		// null 会被 Go 保留为零值，但 JVM 会把它转换成字面量路径 "null"。
		if value == nil && key != "roles" {
			return Commands{}, invalidConfig
		}
		switch key {
		case "root", "worker_root", "jar", "spark_submit", "gateway", "queue", "grant_ref",
			"feature_ref", "full_scope_ref", "valid_until", "approved_model_digest", "roles":
		default:
			return Commands{}, invalidConfig
		}
	}
	return Commands{Config: cfg, path: path, checksum: digest(data)}, nil
}

func (c Commands) args(j Job) ([]string, error) {
	cfg := c.Config
	root := cfg.WorkerRoot
	if root == "" {
		root = cfg.Root
	}
	if !filepath.IsAbs(cfg.Submit) || !filepath.IsAbs(cfg.Gateway) || !filepath.IsAbs(cfg.Jar) || !validID.MatchString(cfg.Queue) ||
		!validID.MatchString(j.AttemptID) || len(j.EnvelopeDigest) != 64 || strings.ContainsAny(root, "\n\r\x00") || root == "" {
		return nil, invalidConfig
	}
	return []string{"--master", "yarn", "--deploy-mode", "cluster", "--queue", cfg.Queue,
		"--class", "org.readyrec.batch.Main", "--conf", "spark.yarn.tags=" + j.AttemptID,
		"--conf", "spark.yarn.submit.waitAppCompletion=false", "--conf", "spark.readyrec.root=" + root,
		cfg.Jar, "--job-ref", j.AttemptID, "--job-digest", j.EnvelopeDigest}, nil
}

type bounded struct{ buf bytes.Buffer }

func (b *bounded) Write(p []byte) (int, error) {
	n := len(p)
	if b.buf.Len() < 1<<20 {
		_, _ = b.buf.Write(p[:min(n, (1<<20)-b.buf.Len())])
	}
	return n, nil
}

func (c Commands) run(ctx context.Context, timeout time.Duration, attempt, startDigest, program string, args ...string) ([]byte, error) {
	if !filepath.IsAbs(program) || c.Ledger == "" || c.path == "" {
		return nil, invalidConfig
	}
	current, err := OpenCommands(c.path)
	if err != nil || current.checksum != c.checksum || !reflect.DeepEqual(current.Config, c.Config) {
		return nil, invalidConfig
	}
	ref := filepath.Join("spark-attempts", attempt)
	job, err := metadata(ctx, c.Ledger, ref+".sha256", 128)
	if err != nil || len(job) != 64 || verifyFile(ctx, c.Config.Root, attempt, string(job), -1, -1) != nil {
		return nil, invalidEvidence
	}
	// 只在首次提交时固定配置。断线后按原尝试号查询或取消，不允许漂移到另一数据域。
	lock := ref + ".config"
	if startDigest != "" {
		if startDigest != string(job) || freeze(filepath.Join(c.Ledger, lock), []byte(c.checksum)) != nil {
			return nil, invalidEvidence
		}
	} else if saved, err := metadata(ctx, c.Ledger, lock, 128); err != nil || string(saved) != c.checksum {
		return nil, invalidEvidence
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	// 提交端继承站点的 Hadoop/JVM 环境。管理令牌、接收端凭据等只属于控制进程。
	env := slices.DeleteFunc(cmd.Environ(), func(v string) bool { return strings.HasPrefix(v, "RR_") && !strings.HasPrefix(v, "RR_FETCH_BYTES=") })
	cmd.Env = append(env, "RR_SPARK_CONFIG="+c.path, "RR_SPARK_CONFIG_SHA256="+c.checksum, "RR_SPARK_JOB_SHA256="+string(job))
	cmd.WaitDelay = 5 * time.Second
	var b bounded
	cmd.Stdout, cmd.Stderr = &b, &b
	if err := cmd.Run(); err != nil || b.buf.Len() >= 1<<20 {
		return nil, ErrReconcile
	}
	return b.buf.Bytes(), nil
}

var foundID = regexp.MustCompile(`\bapplication_[0-9]+_[0-9]+\b`)

// Start 传固定参数数组。仅解析应用编号，禁止把 stdout 或 stderr 带回控制端。
func (c Commands) Start(ctx context.Context, j Job) (string, error) {
	args, err := c.args(j)
	if err != nil {
		return "", err
	}
	output, err := c.run(ctx, 3*time.Minute, j.AttemptID, j.EnvelopeDigest, c.Config.Submit, args...)
	if err != nil {
		return "", err
	}
	ids := foundID.FindAllString(string(output), -1)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) != 1 {
		return "", ErrReconcile
	}
	return ids[0], nil
}

// Lookup 网关返回匹配标签的单一状态。找不到或有多个应用时须以失败退出。
func (c Commands) Lookup(ctx context.Context, attemptID, remoteID string) (Status, error) {
	if !validID.MatchString(attemptID) || remoteID != "" && !appID.MatchString(remoteID) {
		return Status{}, invalidConfig
	}
	raw, err := c.run(ctx, 30*time.Second, attemptID, "", c.Config.Gateway, "lookup", attemptID, remoteID)
	if err != nil {
		return Status{}, err
	}
	var response struct {
		Status
		Attempt string `json:"attempt_id"`
	}
	if doc, err := decode(raw); err != nil || !exactFields(doc, "attempt_id", "remote_id", "state") || json.Unmarshal(raw, &response) != nil || response.Attempt != attemptID {
		return Status{}, ErrReconcile
	}
	return response.Status, nil
}

// Kill 网关在停止前还须独立核实标签。程序退出只说明停止请求已送达。
func (c Commands) Kill(ctx context.Context, attemptID, remoteID string) error {
	if !validID.MatchString(attemptID) || !appID.MatchString(remoteID) {
		return errors.New("INVALID_HANDLE")
	}
	_, err := c.run(ctx, 30*time.Second, attemptID, "", c.Config.Gateway, "kill", attemptID, remoteID)
	return err
}

package sink

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

var directTarget = regexp.MustCompile(`^readyrec-[A-Za-z0-9][A-Za-z0-9_-]{0,95}/deliveries$`)

func directScope(t *target) (string, error) {
	c := t.credentials
	if t.Driver != "hdfs" || !directTarget.MatchString(c.HDFS) || os.Getenv("RR_HDFS_TARGET") != c.HDFS ||
		!filepath.IsAbs(c.Gateway) || filepath.Clean(c.Gateway) != c.Gateway || c.Mount != "" || c.Hive != nil ||
		c.DSN != "" || c.Bearer != "" || c.Origin != "" || c.CAFile != "" || t.Path != "" || t.Prefix != "" ||
		!slices.Equal(t.Modes, []string{"append"}) {
		return "", badConfig
	}
	st, err := os.Stat(c.Gateway)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		return "", badConfig
	}
	return "direct:" + c.HDFS, nil
}

// directHDFS 使用独占的本地临时目录。上传前 Go 校验规范摘要，发布后 JVM 从 HDFS 独立重读每个文件。
// 查回执时从 HDFS 重新下载该交付号，Go 再核对两张表、规范摘要和控制库冻结的交付范围。
func directHDFS(ctx context.Context, t *target, from string, b Batch) (string, error) {
	c := t.credentials
	action := "lookup"
	failure := errUnknown
	if from != "" {
		action = "commit"
		failure = ErrRejected
	}
	if t.hash != b.ConfigHash || os.Getenv("RR_HDFS_TARGET") != c.HDFS || b.Spec.Generation < 0 {
		return "", failure
	}
	root, err := os.MkdirTemp("", "rr-hdfs-")
	if err != nil {
		return "", failure
	}
	defer os.RemoveAll(root)
	local := *t
	local.credentials.Mount = root
	expected := ""
	if from != "" {
		expected, err = commitHDFS(ctx, &local, from, b)
		if err != nil {
			return "", ErrRejected
		}
	}
	cmd := exec.CommandContext(ctx, c.Gateway, action, c.HDFS, b.ID, root)
	for _, name := range []string{"RR_HDFS_TARGET", "JAVA_HOME", "PATH", "SPARK_HOME", "HADOOP_CONF_DIR", "RR_SPARK_CONFIG", "KRB5CCNAME", "HADOOP_USER_NAME", "HOME", "HADOOP_TOKEN_FILE_LOCATION", "LANG"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	cmd.WaitDelay = 2 * time.Second
	if ctx.Err() != nil {
		return "", failure
	}
	output, err := cmd.Output()
	if err != nil {
		return "", errUnknown
	}
	if from == "" {
		expected, err = lookupHDFS(ctx, &local, b)
		if err != nil {
			return "", errUnknown
		}
	} else if string(output) == "STALE\n" {
		return "", ErrRejected
	}
	if string(output) != expected+"\n" {
		return "", errUnknown
	}
	return expected, nil
}

// ReplayTarget 仅允许本次回放的直连 HDFS 目标和同根、同随机库的 Spark Hive 子目标。
func (r *Registry) ReplayTarget(sinkID, hdfsURI string) bool {
	if r == nil || !directTarget.MatchString(hdfsURI) || os.Getenv("RR_HDFS_TARGET") != hdfsURI {
		return false
	}
	t := r.targets[sinkID]
	if t == nil || t.credentials.HDFS != hdfsURI || t.credentials.Gateway == "" {
		return false
	}
	if h := t.credentials.SparkHive; h != nil {
		return replayHiveTable(hdfsURI, h.Table) && r.ReplayTarget(h.Parent, hdfsURI)
	}
	return t.Driver == "hdfs"
}

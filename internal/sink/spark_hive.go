package sink

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Spark Hive 子目标和 HDFS 归档由同一受信提交节点持有。每张表只能登记一次，
// 顺序固定为标准长表去掉分区后的七列，日期、场景和交付号独立映射。
type sparkHiveConfig struct {
	Parent      string   `json:"parent"`
	Table       string   `json:"table"`
	Columns     []string `json:"columns"`
	Partitions  []string `json:"partitions"`
	DateFormats []string `json:"date_formats"`
	Queue       string   `json:"queue"`
	Submit      string   `json:"submit"`
	Jar         string   `json:"jar"`
	binaries    string
}

var hiveField = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")
var hiveQueue = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$")
var replayHiveRoot = regexp.MustCompile("^readyrec-([0-9a-f]{24})/deliveries$")
var hiveMarker = regexp.MustCompile("^[a-f0-9]{64}$")

func replayHiveTable(root, table string) bool {
	m := replayHiveRoot.FindStringSubmatch(root)
	if m == nil {
		return false
	}
	db, prefix := os.Getenv("RR_HIVE_DATABASE"), os.Getenv("RR_HIVE_PREFIX")
	if db == "" && prefix == "" {
		return table == "rr_"+m[1]+".rec_detail" || table == "rr_"+m[1]+".rec_user"
	}
	// 共享测试库只允许本次账号前缀和随机运行号，两者由受信启动器提供。
	if !hiveField.MatchString(db) || !hiveField.MatchString(prefix) || len(prefix) > 26 {
		return false
	}
	return table == db+"."+prefix+"_detail_"+m[1] || table == db+"."+prefix+"_user_"+m[1]
}

// 同路径替换启动器或 JAR 不能接管旧交付意图。
func hiveBinaries(c credentials) string {
	var key strings.Builder
	for _, path := range []string{c.SparkHive.Submit, c.SparkHive.Jar, c.Gateway} {
		digest, err := checksum(path)
		if err != nil {
			return ""
		}
		key.WriteString(digest)
	}
	return key.String()
}

func sparkHiveScope(t *target) (string, error) {
	h := t.credentials.SparkHive
	base := *t
	base.Driver = "hdfs"
	base.credentials.SparkHive = nil
	if _, err := directScope(&base); err != nil || t.Driver != "hive" ||
		!safeName.MatchString(h.Parent) || !hiveTable.MatchString(h.Table) || !hiveQueue.MatchString(h.Queue) ||
		!slices.Equal(t.By, []string{"subject"}) || !slices.Equal(t.Scenes, []string{"home"}) ||
		len(h.Columns) != 7 || len(h.Partitions) != 3 || len(h.DateFormats) < 1 || len(h.DateFormats) > 2 {
		return "", badConfig
	}
	names := slices.Concat(h.Columns, h.Partitions)
	for i, name := range names {
		if !hiveField.MatchString(name) || slices.Contains(names[:i], name) {
			return "", badConfig
		}
	}
	for i, format := range h.DateFormats {
		if (format != "yyyyMMdd" && format != "yyyy-MM-dd") || slices.Contains(h.DateFormats[:i], format) {
			return "", badConfig
		}
	}
	for _, name := range []string{h.Submit, h.Jar} {
		fi, err := os.Stat(name)
		if err != nil || !fi.Mode().IsRegular() || !filepath.IsAbs(name) || filepath.Clean(name) != name ||
			name == h.Submit && fi.Mode().Perm()&0111 == 0 {
			return "", badConfig
		}
	}
	h.binaries = hiveBinaries(t.credentials)
	if h.binaries == "" {
		return "", badConfig
	}
	return "spark-hive:" + h.Table, nil
}

func validHiveParent(parent, child *target) bool {
	return parent != nil && parent.Driver == "hdfs" && parent.credentials.SparkHive == nil &&
		parent.credentials.HDFS == child.credentials.HDFS && parent.credentials.Gateway == child.credentials.Gateway &&
		parent.MaxK >= child.MaxK && slices.Contains(parent.By, "subject") && slices.Contains(parent.Scenes, "home") &&
		slices.Contains(parent.Modes, "append")
}

func (t *target) allowsDateFormat(format string) bool {
	if h := t.credentials.SparkHive; h != nil {
		return slices.Contains(h.DateFormats, format)
	}
	return format == ""
}

// HiveTargets 只列出部署者为本批队列和 HDFS 目标批准的表。公开回放的专用库名必须与作业根一致。
func (r *Registry) HiveTargets(parent, queue, replayRoot string) []map[string]any {
	result := []map[string]any{}
	if r == nil {
		return result
	}
	for _, id := range slices.Sorted(maps.Keys(r.targets)) {
		t := r.targets[id]
		h := t.credentials.SparkHive
		if h == nil || h.Parent != parent || h.Queue != queue || t.credentials.HDFS != os.Getenv("RR_HDFS_TARGET") ||
			replayRoot != "" && !r.ReplayTarget(id, replayRoot) {
			continue
		}
		db, table, _ := strings.Cut(h.Table, ".")
		result = append(result, map[string]any{"sink_id": id, "database": db, "table": table, "max_k": t.MaxK,
			"columns": slices.Clone(h.Columns), "partitions": slices.Clone(h.Partitions), "date_formats": slices.Clone(h.DateFormats)})
	}
	return result
}

type sparkHiveResult struct {
	Status string     `json:"status"`
	Marker string     `json:"marker"`
	Count  int        `json:"row_count"`
	SQL    string     `json:"sql"`
	Rows   [][]string `json:"rows"`
}

// 先封存标准明细与空键。HDFS 完成标记不代表 Hive 已登记，只有查表复核通过才会生成 Hive 回执。
func sparkHiveDelivery(ctx context.Context, t *target, from string, b Batch) (string, error) {
	if h := t.credentials.SparkHive; h.binaries == "" || h.binaries != hiveBinaries(t.credentials) {
		if from != "" {
			return "", ErrRejected
		}
		return "", errUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	receipt, err := directHDFS(ctx, t, from, b)
	if err != nil {
		return "", err
	}
	action := "lookup"
	if from != "" {
		action = "commit"
	}
	result, err := runSparkHive(ctx, t, b, action, strings.TrimPrefix(receipt, "hdfs-"))
	if err != nil {
		return "", err
	}
	return "hive-" + result.Marker, nil
}

// 只传有界的私有配置文件。用户提交的请求不能指定命令、标识符、物理位置或 SQL。
func runSparkHive(ctx context.Context, t *target, b Batch, action, marker string) (sparkHiveResult, error) {
	// 仅当确定未启动 Spark 登记进程时，允许当前交付明确失败并按原号重试。
	preflight := errUnknown
	if action == "commit" {
		preflight = ErrRejected
	}
	var result sparkHiveResult
	h := t.credentials.SparkHive
	if !hiveMarker.MatchString(marker) || h == nil || h.binaries == "" || h.binaries != hiveBinaries(t.credentials) || b.ConfigHash != t.hash || t.credentials.HDFS != os.Getenv("RR_HDFS_TARGET") {
		return result, preflight
	}
	work, err := os.MkdirTemp("", "rr-hive-")
	if err != nil {
		return result, preflight
	}
	defer os.RemoveAll(work)
	request, response := filepath.Join(work, "request.json"), filepath.Join(work, "response.json")
	data, err := json.Marshal(map[string]any{"action": action, "hdfs_uri": t.credentials.HDFS, "marker": marker,
		"table": h.Table, "columns": h.Columns, "partitions": h.Partitions, "date_format": b.Spec.HiveDateFormat, "batch": b})
	if err != nil || write(request, data) != nil {
		return result, preflight
	}
	args := []string{
		"--master", "yarn", "--deploy-mode", "client", "--queue", h.Queue, "--name", "readyrec-hive-" + action,
		"--num-executors", "1", "--executor-cores", "1", "--executor-memory", "1g", "--driver-memory", "1g",
		"--conf", "spark.dynamicAllocation.enabled=false", "--conf", "spark.yarn.maxAppAttempts=1",
		"--conf", "spark.sql.session.timeZone=UTC", "--conf", "spark.sql.shuffle.partitions=4",
		"--conf", "spark.ui.enabled=false", "--conf", "spark.default.parallelism=2",
	}
	if host := os.Getenv("RR_DRIVER_HOST"); host != "" {
		if !hiveQueue.MatchString(host) {
			return result, preflight
		}
		args = append(args, "--conf", "spark.driver.host="+host)
	}
	args = append(args, "--class", "org.readyrec.batch.SparkHive", h.Jar, request, response)
	cmd := exec.CommandContext(ctx, h.Submit, args...)
	cmd.Dir = work
	cmd.Env = []string{"LANG=en_US.UTF-8"}
	for _, name := range []string{"JAVA_HOME", "PATH", "SPARK_HOME", "SPARK_CONF_DIR", "HADOOP_HOME", "HADOOP_CONF_DIR", "YARN_CONF_DIR", "HIVE_CONF_DIR", "KRB5CCNAME", "HADOOP_USER_NAME", "HOME", "HADOOP_TOKEN_FILE_LOCATION", "USER"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	// 仅在部署方启用的私有诊断目录写入 JVM 日志，不把站点配置或 SQL 错误传回浏览器。
	if dir := os.Getenv("RR_HIVE_LOG_DIR"); dir != "" {
		if st, e := os.Lstat(dir); e == nil && filepath.IsAbs(dir) && st.IsDir() && st.Mode().Perm()&0077 == 0 {
			if f, e := os.CreateTemp(dir, "hive-"+action+"-*.log"); e == nil {
				defer f.Close()
				cmd.Stdout, cmd.Stderr = f, f
			}
		}
	}
	cmd.WaitDelay = 3 * time.Second
	if err = cmd.Start(); err != nil {
		return result, preflight
	}
	err = cmd.Wait()
	raw, readErr := mountedRead(work, "response.json", 128<<10)
	if readErr != nil || json.Unmarshal(raw, &result) != nil {
		return sparkHiveResult{}, errUnknown
	}
	if action == "commit" && result.Status == "rejected" {
		return sparkHiveResult{}, ErrRejected
	}
	if err != nil || result.Status != "verified" || result.Marker != marker || result.Count != b.Rows {
		return sparkHiveResult{}, errUnknown
	}
	return result, nil
}

// PreviewHive 从签收分区重新查询，复用原始封存清单，绝不根据目录顺序选择版本。
func (r *Registry) PreviewHive(ctx context.Context, b Batch, receipt string) (map[string]any, error) {
	if !r.Allowed(b.Spec) || b.Spec.HiveDateFormat == "" || !strings.HasPrefix(receipt, "hive-") ||
		!b.Until.After(time.Now()) || b.Rows < 1 {
		return nil, ErrRejected
	}
	t := r.targets[b.Spec.Sink]
	res, err := runSparkHive(ctx, t, b, "preview", strings.TrimPrefix(receipt, "hive-"))
	if err != nil || len(res.Rows) != min(10, b.Rows) || len(res.SQL) > 4096 || !strings.Contains(res.SQL, b.ID) {
		return nil, errUnknown
	}
	for _, row := range res.Rows {
		if len(row) != 7 || row[0] == "" || row[1] == "" || row[4] != b.Spec.Build || row[5] != strconv.FormatInt(b.Spec.Generation, 10) ||
			row[6] != b.Until.UTC().Format(time.RFC3339Nano) {
			return nil, errUnknown
		}
		n, err := strconv.Atoi(row[2])
		if err != nil || n < 1 || n > b.Spec.K {
			return nil, errUnknown
		}
		for _, v := range row {
			if !utf8.ValidString(v) || len(v) > 1024 {
				return nil, errUnknown
			}
		}
	}
	return map[string]any{"delivery_id": b.ID, "row_count": b.Rows, "sql": res.SQL, "rows": res.Rows}, nil
}

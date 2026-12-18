package httpapi

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"readyrec/internal/sink"
)

// 本地 HTTP 测试使用本测试进程代替 spark-submit，独立的真实引擎测试见 check_spark_hive.sh。
func TestSparkHiveClientProcess(t *testing.T) {
	index := slices.Index(os.Args, "--")
	if index < 0 || len(os.Args) <= index+1 || os.Args[index+1] != "hive-client" {
		return
	}
	args := os.Args[index+2:]
	if os.Getenv("RR_ADMIN_TOKEN") != "" || os.Getenv("RR_SINK_DETAIL_FILE") != "" || !slices.Contains(args, "org.readyrec.batch.SparkHive") || !slices.Contains(args, "trial") {
		t.Fatal("子进程参数或环境越界")
	}
	var job struct {
		Action, Marker, Table string
		Batch                 sink.Batch
		DateFormat            string `json:"date_format"`
	}
	data, err := os.ReadFile(args[len(args)-2])
	if err != nil || json.Unmarshal(data, &job) != nil || job.Table != "demo.rec_detail" || job.DateFormat != "yyyy-MM-dd" {
		t.Fatal("请求未绑定映射")
	}
	b := job.Batch
	out := object{"status": "verified", "marker": job.Marker, "row_count": b.Rows}
	if job.Action == "preview" {
		out["sql"] = "SELECT * FROM demo.rec_detail WHERE delivery_id='" + b.ID + "' LIMIT 10"
		out["rows"] = [][]string{{"u1", "c1", "1", "POPULAR", b.Spec.Build, strconv.FormatInt(b.Spec.Generation, 10), b.Until.UTC().Format(time.RFC3339Nano)}}
	} else if job.Action != "commit" {
		t.Fatal(job.Action)
	}
	raw, err := json.Marshal(out)
	if err != nil || os.WriteFile(args[len(args)-1], raw, 0600) != nil {
		t.Fatal("模拟写出失败")
	}
}

func hiveSite(t *testing.T) *sink.Registry {
	t.Helper()
	dir := t.TempDir()
	root := "readyrec-01234567890123456789abcd/deliveries"
	gateway, submit := filepath.Join(dir, "gateway"), filepath.Join(dir, "spark-submit")
	test, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sparkWrite(t, dir, "spark-submit", []byte(fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestSparkHiveClientProcess$' -- hive-client \"$@\"\n", test)))
	sparkWrite(t, dir, "gateway", []byte(`#!/bin/sh
set -eu
test "$1" = commit
test "$2" = "$RR_HDFS_TARGET"
test -z "${RR_ADMIN_TOKEN:-}"
printf 'hdfs-%s\n' "$(cat "$4/versions/$3/_SUCCESS")"
`))
	for _, path := range []string{gateway, submit} {
		if err = os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("RR_HDFS_TARGET", root)
	t.Setenv("RR_ADMIN_TOKEN", "never-forward")
	t.Setenv("RR_SINK_ARCHIVE_FILE", filepath.Join(dir, "archive.json"))
	t.Setenv("RR_SINK_DETAIL_FILE", filepath.Join(dir, "detail.json"))
	sparkWrite(t, dir, "archive.json", object{"hdfs_uri": root, "gateway": gateway})
	sparkWrite(t, dir, "detail.json", object{"hdfs_uri": root, "gateway": gateway, "spark_hive": object{
		"parent": "archive", "table": "demo.rec_detail", "columns": []string{"uid", "cid", "pos", "reason", "build_id", "generation", "valid_until"},
		"partitions": []string{"dt", "scene", "delivery_id"}, "date_formats": []string{"yyyy-MM-dd"}, "queue": "trial", "submit": submit, "jar": filepath.Join(dir, "worker.jar"),
	}})
	sparkWrite(t, dir, "worker.jar", []byte("fixture"))
	sparkWrite(t, dir, "sinks.yaml", []byte(`sinks:
  detail:
    driver: hive
    connection_ref: detail
    modes: [append]
    by: [subject]
    scenes: [home]
    max_k: 10
  archive:
    driver: hdfs
    connection_ref: archive
    modes: [append]
    by: [subject]
    scenes: [home]
    max_k: 20
`))
	reg, err := sink.OpenRegistry(t.Context(), filepath.Join(dir, "sinks.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.List()) != 1 || len(reg.HiveTargets("archive", "trial", root)) != 0 || len(reg.HiveTargets("archive", "other", "")) != 0 ||
		len(reg.HiveTargets("other", "trial", "")) != 0 || reg.ReplayTarget("detail", root) {
		t.Fatal("配置超出授权范围")
	}
	return reg
}

func TestHiveDashboardFlow(t *testing.T) { sparkPublication(t, "hive") }

func hiveFlow(t *testing.T, api *sparkEndpoint, cfgView, spec object) {
	t.Helper()
	call := func(method, path, key string, body any, want int) object {
		t.Helper()
		return api.request(method, "/v2/"+path, "admin", key, body, want)
	}
	targets := cfgView["hive_targets"].([]any)
	raw, _ := json.Marshal(targets)
	if len(targets) != 1 || strings.Contains(string(raw), "gateway") || strings.Contains(string(raw), "jar") || child(targets[0])["table"] != "rec_detail" {
		t.Fatal("Hive 发现接口投影错误")
	}
	spec["hive_date_format"] = "yyyy-MM-dd"
	call("POST", "deliveries", "bad-parent", spec, 403)
	spec["sink_id"] = "detail"
	call("POST", "deliveries", "bad-limit", spec, 403)
	spec["top_k"] = 10
	spec["table"] = "not.accepted"
	call("POST", "deliveries", "bad-table", spec, 422)
	delete(spec, "table")
	spec["hive_date_format"] = "yyyyMMdd"
	call("POST", "deliveries", "bad-format", spec, 403)
	spec["hive_date_format"] = "yyyy-MM-dd"
	id := call("POST", "deliveries", "submit", spec, 202)["delivery_id"].(string)
	path := "deliveries/" + id
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(60 * time.Millisecond) {
		d := call("GET", path, "", nil, 200)
		if d["status"] == "committed" && strings.HasPrefix(fmt.Sprint(d["receipt"]), "hive-") {
			break
		}
		if time.Now().After(deadline) || d["status"] == "failed" || d["status"] == "unknown" {
			t.Fatal(d)
		}
	}
	api.stop()
	api.start()
	if got := call("POST", "deliveries", "retry", spec, 202); got["delivery_id"] != id || got["status"] != "committed" {
		t.Fatal("未返回原交付号")
	}
	path += "/preview"
	api.request("GET", "/v2/"+path, "service", "", nil, 403)
	call("GET", path+"?sql=select", "", nil, 422)
	got := call("GET", path, "", nil, 200)
	if got["delivery_id"] != id || got["row_count"] != float64(1) || len(got["rows"].([]any)) != 1 {
		t.Fatal("Hive 查询结果不匹配")
	}
	// 同一路径的 JAR 被更换后，即使表名没有变化也不能执行新代码读取旧名单。
	worker := filepath.Join(filepath.Dir(os.Getenv("RR_SINK_DETAIL_FILE")), "worker.jar")
	if err := os.WriteFile(worker, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	call("GET", path, "", nil, 503)
	if err := os.WriteFile(worker, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	call("PUT", "live", "", object{"action": "disable", "expected_generation": 2}, 200)
	call("GET", path, "", nil, 403)
}

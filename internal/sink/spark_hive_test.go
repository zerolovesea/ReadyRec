package sink

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplayHiveScope(t *testing.T) {
	const run = "01234567890123456789abcd"
	const root = "readyrec-" + run + "/deliveries"
	t.Setenv("RR_HIVE_DATABASE", "")
	t.Setenv("RR_HIVE_PREFIX", "")
	if !replayHiveTable(root, "rr_"+run+".rec_detail") || replayHiveTable(root, "rr_"+run+".customer") ||
		replayHiveTable(root, "tmp.rec_detail") || replayHiveTable(root, "tmp.test_user_"+run) {
		t.Fatal("未将公开回放限制在独立库")
	}
	t.Setenv("RR_HIVE_DATABASE", "tmp")
	t.Setenv("RR_HIVE_PREFIX", "test")
	if !replayHiveTable(root, "tmp.test_user_"+run) || !replayHiveTable(root, "tmp.test_detail_"+run) {
		t.Fatal("本次临时表不可见")
	}
	for _, table := range []string{"tmp.test_user", "tmp.other_user_" + run, "tmp.test_user_" + run + "1", "prod.test_user_" + run, "rr_" + run + ".rec_detail"} {
		if replayHiveTable(root, table) {
			t.Fatal("越权目标", table)
		}
	}
}

func TestSparkHiveMapping(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "gateway")
	if err := os.WriteFile(program, []byte("test"), 0700); err != nil {
		t.Fatal(err)
	}
	const root = "readyrec-demo/deliveries"
	t.Setenv("RR_HDFS_TARGET", root)
	cfg := sparkHiveConfig{Parent: "archive", Table: "demo.rec_user", Queue: "trial", Submit: program, Jar: program,
		Columns:    []string{"uid", "cid", "pos", "why", "build_id", "generation", "valid_until"},
		Partitions: []string{"dt", "scene", "delivery_id"}, DateFormats: []string{"yyyyMMdd"}}
	dest := target{Driver: "hive", By: []string{"subject"}, Scenes: []string{"home"}, Modes: []string{"append"}, MaxK: 20,
		credentials: credentials{HDFS: root, Gateway: program, SparkHive: &cfg}}
	if _, err := sparkHiveScope(&dest); err != nil {
		t.Fatal(err)
	}
	if dest.allowsDateFormat("") || dest.allowsDateFormat("yyyy-MM-dd") || !dest.allowsDateFormat("yyyyMMdd") {
		t.Fatal("目标未限制分区格式")
	}
	for _, change := range []func(*sparkHiveConfig){
		func(h *sparkHiveConfig) { h.Table = "demo.rec_user;DROP" },
		func(h *sparkHiveConfig) { h.Partitions = []string{"dt", "scene", "uid"} },
		func(h *sparkHiveConfig) { h.Columns = h.Columns[:6] },
		func(h *sparkHiveConfig) { h.DateFormats = []string{"YYYYmmdd"} },
		func(h *sparkHiveConfig) { h.Queue = "--master yarn" },
		func(h *sparkHiveConfig) { h.Submit = "spark-submit" },
	} {
		h := cfg
		change(&h)
		dest.credentials.SparkHive = &h
		if _, err := sparkHiveScope(&dest); err == nil {
			t.Fatal("错误表名、映射、日期或命令未拒绝")
		}
	}
}

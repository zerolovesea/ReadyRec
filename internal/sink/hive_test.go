package sink

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHiveDelivery(t *testing.T) {
	url := os.Getenv("RR_TEST_HIVE")
	if !strings.HasPrefix(url, "jdbc:hive2://127.0.0.1:") {
		t.Skip("请使用 scripts/check_hive.sh")
	}
	_, remote, config := mounted(t)
	remote, err := filepath.EvalSymlinks(remote)
	if err != nil {
		t.Fatal(err)
	}
	h := hiveConfig{URL: url, User: "probe", Java: os.Getenv("RR_TEST_JAVA"), Classpath: os.Getenv("RR_TEST_CLASSPATH"), Table: "demo.rec_detail", Location: "file:" + remote}
	data, _ := json.Marshal(credentials{Mount: remote, Hive: &h})
	if err = os.WriteFile(os.Getenv("RR_SINK_ARCHIVE_FILE"), data, 0600); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(config)
	if err = os.WriteFile(config, []byte(strings.Replace(string(raw), "driver: hdfs", "driver: hive", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	r, err := OpenRegistry(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	b := stageHDFS(t, r, local, "hive_delivery", 7)
	ack, err := r.Commit(ctx, local, b)
	if err != nil || !strings.HasPrefix(ack, "hive-") {
		t.Fatal("commit", err)
	}
	checkFrozenCoverage(t, r, b)
	partial := Batch{Spec: b.Spec, ID: b.ID, Digest: b.Digest, Rows: b.Rows, ConfigHash: b.ConfigHash}
	if got, err := r.Lookup(ctx, partial); err != nil || got != ack {
		t.Fatal("lookup", got, err)
	}
	if got, err := r.Commit(ctx, local, b); err != nil || got != ack {
		t.Fatal("replay", got, err)
	}
	for _, other := range []Batch{stageHDFS(t, r, local, "old_id", 6), stageHDFS(t, r, local, "wrong_id", 7)} {
		if _, err = r.Commit(ctx, local, other); !errors.Is(err, ErrRejected) {
			t.Fatal("accepted", other.ID, err)
		}
	}
	if err = os.WriteFile(filepath.Join(remote, "versions", b.ID, "data", "foreign"), []byte("untracked"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Lookup(ctx, partial); !errors.Is(err, errUnknown) {
		t.Fatal("untracked file", err)
	}
}

func TestHiveScope(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	good := hiveConfig{Java: "/opt/jdk/bin/java", Classpath: "/opt/jdbc/*", URL: "jdbc:hive2://localhost:10000/default", Table: "demo.rec_detail", Location: "file:" + root}
	target := target{By: []string{"item"}, Modes: []string{"append"}, credentials: credentials{Mount: root, Hive: &good}}
	if _, err := hiveScope(&target); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []func(*hiveConfig){
		func(h *hiveConfig) { h.Location += "/other" },
		func(h *hiveConfig) { h.Location = "hdfs://data/../outside" },
		func(h *hiveConfig) { h.Table = "demo.rec_detail; DROP TABLE demo.other" },
		func(h *hiveConfig) { h.Java = "java" },
		func(h *hiveConfig) { h.URL = "jdbc:other://host/" },
	} {
		changed := good
		bad(&changed)
		target.credentials.Hive = &changed
		if _, err := hiveScope(&target); err == nil {
			t.Fatal("不安全的 Hive 目标通过校验")
		}
	}
	target.credentials.Hive = &good
	target.By = append(target.By, "subject")
	if _, err := hiveScope(&target); err == nil {
		t.Fatal("不同入口共用同一张表")
	}
	target.By = []string{"item"}
	target.Modes = []string{"replace_partition"}
	if _, err := hiveScope(&target); err == nil {
		t.Fatal("不可变分区允许覆盖")
	}
}

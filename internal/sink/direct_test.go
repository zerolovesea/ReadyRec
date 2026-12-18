package sink

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirectHDFSScope(t *testing.T) {
	mountedRegistry, _, config := mounted(t)
	const root = "readyrec-01234567890123456789abcd/deliveries"
	t.Setenv("RR_HDFS_TARGET", root)
	if mountedRegistry.ReplayTarget("archive", root) {
		t.Fatal("挂载目标不可接收公开样本回放")
	}
	gateway := filepath.Join(t.TempDir(), "gateway")
	// 仅模拟私有子进程协议，验证 Go 端用原交付号恢复和拒绝篡改。
	const program = `#!/bin/sh
set -eu
test "$RR_HDFS_TARGET" = "$2"
test -z "${RR_ADMIN_TOKEN:-}"
remote=$(dirname "$0")/store
if [ "$1" = "commit" ]; then
    test ! -d "$remote"
    cp -R "$4/versions" "$remote"
    exit 72
else
    test "$1" = "lookup"
    cp -R "$remote" "$4/versions"
    printf 'hdfs-%s\n' "$(cat "$remote/$3/_SUCCESS")"
fi
`
	if err := os.WriteFile(gateway, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RR_ADMIN_TOKEN", "do-not-forward")
	file := os.Getenv("RR_SINK_ARCHIVE_FILE")
	for _, name := range []string{"../deliveries", "file:///tmp", "readyrec-../deliveries", "readyrec-a/folder/deliveries", "readyrec-other/deliveries", root} {
		data, err := json.Marshal(map[string]string{"hdfs_uri": name, "gateway": gateway})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		_, err = OpenRegistry(t.Context(), config)
		if (err == nil) != (name == root) {
			t.Fatal("错误目标范围", name, err)
		}
	}
	r, err := OpenRegistry(t.Context(), config)
	if err != nil || !r.ReplayTarget("archive", root) || r.ReplayTarget("other", root) || r.ReplayTarget("archive", root+"/other") {
		t.Fatal("限定回放目标失败", err)
	}
	local := t.TempDir()
	b := stageHDFS(t, r, local, "direct_1", 3)
	if _, err = r.Commit(t.Context(), local, b); !errors.Is(err, errUnknown) {
		t.Fatal("丢应答应标记未核实", err)
	}
	checkFrozenCoverage(t, r, b)
	minimal := Batch{ID: b.ID, Spec: b.Spec, Digest: b.Digest, Rows: b.Rows, ConfigHash: b.ConfigHash}
	receipt, err := r.Lookup(t.Context(), minimal)
	if err != nil || !strings.HasPrefix(receipt, "hdfs-") {
		t.Fatal(receipt, err)
	}
	if err = os.WriteFile(filepath.Join(filepath.Dir(gateway), "store", b.ID, "coverage", "part-00000.parquet"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Lookup(t.Context(), minimal); !errors.Is(err, errUnknown) {
		t.Fatal("篡改回执被接受", err)
	}
	t.Setenv("RR_HDFS_TARGET", "readyrec-replaced/deliveries")
	if r.ReplayTarget("archive", root) {
		t.Fatal("目标变更后仍可投递")
	}
	if _, err = r.Commit(t.Context(), local, b); !errors.Is(err, ErrRejected) {
		t.Fatal("配置变更应拒绝", err)
	}
}

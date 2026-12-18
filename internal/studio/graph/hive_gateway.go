package graph

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

//go:embed catalog.py
var catalogProgram []byte

// One short-lived, serialized catalog session per Studio. Input is JSON on a
// pipe. The command, queue, driver and code cannot be specified by the caller.
type hiveGateway struct {
	ctx   context.Context
	site  site
	mu    sync.Mutex
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines *bufio.Scanner
	last  time.Time
}

func (h *hiveGateway) start() error {
	cmd := fmt.Sprintf(`set -eo pipefail
umask 077
export JAVA_HOME=%s
source %s >/dev/null
export PATH="$JAVA_HOME/bin:$PATH" LC_ALL=en_US.utf8 PYTHONIOENCODING=utf-8
export SPARK_LOCAL_IP=${RR_DRIVER_HOST:-$(awk '{print $3}' <<<"$SSH_CONNECTION")}
export PYTHONPATH="$SPARK_HOME/python:$(echo "$SPARK_HOME"/python/lib/py4j-*.zip)"
export PYSPARK_SUBMIT_ARGS="--master yarn --deploy-mode client --queue default --name readyrec-studio-catalog --driver-memory 1g --executor-memory 1g --num-executors 1 --executor-cores 1 --conf spark.driver.host=$SPARK_LOCAL_IP --conf spark.dynamicAllocation.enabled=false --conf spark.yarn.maxAppAttempts=1 --conf spark.ui.enabled=false --conf spark.sql.session.timeZone=UTC --conf spark.sql.shuffle.partitions=4 --conf spark.driver.maxResultSize=96m --conf spark.hadoop.fs.permissions.umask-mode=077 pyspark-shell"
work=$(mktemp -d)
cd "$work"
trap 'rmdir "$work" 2>/dev/null || true' EXIT
python3 -u -c "$(echo %s | base64 -d)"
`, h.site.Java, h.site.Env, base64.StdEncoding.EncodeToString(catalogProgram))
	c := exec.CommandContext(h.ctx, "ssh", "-T", "-C", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=20", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", h.site.Alias, cmd)
	in, err := c.StdinPipe()
	if err != nil {
		return err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err = c.Start(); err != nil {
		in.Close()
		return err
	}
	h.cmd, h.in, h.lines = c, in, bufio.NewScanner(out)
	h.lines.Buffer(make([]byte, 65536), 80<<20)
	return nil
}
func (h *hiveGateway) stop() {
	if h.cmd == nil {
		return
	}
	h.in.Close()
	c := h.cmd
	h.cmd = nil
	h.lines = nil
	go func() { _ = c.Wait() }()
}
func (h *hiveGateway) close() { h.mu.Lock(); defer h.mu.Unlock(); h.stop() }

var hiveMessages = map[string]string{
	"NAME":      "库表名称无效",
	"TYPE":      "仅支持已登记的 Hive 实体表，请检查存储格式",
	"PARTITION": "请指定全部分区键的有效值，并检查字段授权",
	"SCHEMA":    "字段不存在、过长或类型不支持，请刷新后重新选择",
	"STORAGE":   "请确认源位于当前 HDFS，且可在个人目录封存快照",
	"PHYSICAL":  "所选表或分区超过 64 MiB 或 2048 个文件，请先缩小来源范围",
	"BUDGET":    "超过行列或大小上限，请精简字段或分区，每格最多 4096 字节",
	"EMPTY":     "所选表或分区没有数据",
	"QUERY":     "Hive 读取失败，请检查库表、分区和站点权限",
}

type hiveReply struct {
	Data  json.RawMessage `json:"data"`
	Error string          `json:"error"`
	App   string          `json:"app"`
}

func (h *hiveGateway) call(ctx context.Context, q any, dst any, end bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if time.Since(h.last) > 75*time.Second {
		h.stop()
	}
	offline := errors.New("Hive 会话不可用，请检查集群连接或稍后重试")
	if h.cmd == nil && h.start() != nil {
		return offline
	}
	c := h.cmd
	task, cancel := context.WithTimeout(ctx, 240*time.Second)
	defer cancel()
	abort := context.AfterFunc(task, func() { _ = c.Process.Kill() })
	defer abort()
	if json.NewEncoder(h.in).Encode(q) == nil {
		for h.lines.Scan() {
			raw, ok := bytes.CutPrefix(h.lines.Bytes(), []byte("RRHIVE "))
			if !ok {
				continue
			}
			var r hiveReply
			if json.Unmarshal(raw, &r) != nil || !appRE.MatchString(r.App) {
				break
			}
			h.last = time.Now()
			if end {
				h.stop()
			}
			if msg, found := hiveMessages[r.Error]; found {
				return fmt.Errorf("%s · %s", msg, r.App)
			}
			if r.Error != "" || json.Unmarshal(r.Data, dst) != nil {
				break
			}
			return nil
		}
	}
	h.stop()
	return offline
}

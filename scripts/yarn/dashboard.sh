#!/usr/bin/env bash
# 仅供 check_spark_cluster.sh 在提交节点的私有目录 source。
set -euo pipefail
umask 077
[[ $RUN =~ ^[a-f0-9]{24}$ && $(cat OWNER) == "$RUN" && $RR_SPARK_CONFIG == "$PWD/site.json" ]]
[[ $port =~ ^[1-9][0-9]{3,4}$ && $token =~ ^[a-f0-9]{64}$ ]]
printf '%s' "$RR_SPARK_VARIANT" > measure
python3 -B scripts/yarn/dashboard.py
source scripts/yarn/receiver.sh
if [[ ${RR_SPARK_HIVE:-0} == 1 ]]; then
    # YARN 容器未必能解析提交端短主机名，使用同一 SSH 连接在提交端的可达地址。
    RR_DRIVER_HOST=${RR_DRIVER_HOST:-$(awk '{print $3}' <<<"$SSH_CONNECTION")}
    export RR_DRIVER_HOST RR_HIVE_LOG_DIR="$PWD"
    export RR_SINK_HIVE_DETAIL_FILE="$PWD/hive_detail.json" RR_SINK_HIVE_USER_FILE="$PWD/hive_user.json"
    bash scripts/yarn/hive_replay.sh create
fi
address="127.0.0.1:$port"
server_pid=
observer=
start_dashboard() {
    RR_ADMIN_TOKEN="$token" ./readyrec serve -protocol 2 -addr "$address" -data "$PWD/ledger" \
        -spark-config "$RR_SPARK_CONFIG" -spark-profile "$PWD/profile.json" </dev/null 2>server.log &
    server_pid=$!
    printf '%s' "$server_pid" > control.pid.new
    mv control.pid.new control.pid
    for ((i=0; i<120; i++)); do
        if grep -Fq "\"address\":\"$address\"" server.log; then return; fi
        if ! kill -0 "$server_pid" 2>/dev/null; then break; fi
        sleep 0.25
    done
    echo "控制台启动失败，请在提交节点核查 server.log" >&2
    return 1
}
stop_dashboard() {
    if [[ -n $server_pid ]]; then
        kill -TERM "$server_pid" 2>/dev/null || true
        wait "$server_pid" || true
        server_pid=
    fi
}
trap 'if [[ -n $observer ]]; then kill -TERM "$observer" 2>/dev/null || true; fi; stop_dashboard; cleanup' EXIT
start_dashboard
touch in_flight
echo DASHBOARD_LISTEN
if [[ $RR_SPARK_VARIANT == capacity ]]; then
    python3 -B scripts/yarn/observe.py observe </dev/null &
    observer=$!
    python3 -B scripts/yarn/observe.py checkpoint
    if [[ -e restart.json ]]; then
        # 只中断本脚本的子进程。远端应用仍执行，恢复时按原账本接管。
        [[ $(readlink "/proc/$server_pid/exe") == "$PWD/readyrec" ]]
        kill -KILL "$server_pid"
        wait "$server_pid" 2>/dev/null || true
        server_pid=
        start_dashboard
        echo CONTROL_RESTARTED
    fi
fi
unset token
# 测试驱动通过 SSH 标准输入确认。失败或断开时只停控制进程，保留原账本用于对账。
read -rt 3600 confirmation
if [[ $confirmation == "close-$RUN" || ( ${RR_SPARK_HIVE:-0} == 1 && $confirmation == "verify-$RUN" ) ]]; then
    stop_dashboard
    python3 - <<'PY'
import json
import sqlite3

db = sqlite3.connect("file:ledger/control.db?mode=ro", uri=True)
control = json.loads(db.execute("SELECT doc FROM spark_api_control WHERE id=1").fetchone()[0])
if control.get("Pending") or db.execute("""SELECT EXISTS(SELECT 1 FROM attempts WHERE state NOT IN ('succeeded','failed','cancelled'))
 OR EXISTS(SELECT 1 FROM spark_api_jobs WHERE status IN ('running','pending','staging','committing','unknown'))""").fetchone()[0]:
    raise RuntimeError("请先对账，保留本次现场")
db.close()
PY
    if [[ $confirmation == "verify-$RUN" ]]; then
        bash scripts/yarn/hive_replay.sh verify
    fi
    rm in_flight
    return
fi
[[ $confirmation == "verify-$RUN" ]]
if [[ -n $observer ]]; then
    touch stop.measure
    wait "$observer"
    observer=
fi
stop_dashboard
export RR_MOVIELENS_WORK="$PWD/root" RR_MOVIELENS_DASHBOARD=1
mkdir -p internal/warehouse
(
    cd internal/warehouse
    if [[ $RR_SPARK_VARIANT == capacity ]]; then
        ../../oracle -test.v -test.run '^TestMovieLensCapacity$' | tee ../../verified-counts
        grep -q '^--- PASS: TestMovieLensCapacity' ../../verified-counts
    else
        ../../oracle -test.v -test.run '^TestMovieLens(Replay|Baseline|Quality)$'
    fi
)
# 服务已释放独占锁。交付 CLI 只查 HDFS，不发起任何写入。
receipts=(ledger/spark-deliveries/*.receipt)
[[ ${#receipts[@]} == 1 && -f ${receipts[0]} ]]
delivery=$(basename "${receipts[0]}" .receipt)
./readyrec handoff -config "$RR_SPARK_CONFIG" -data ledger -lookup "$delivery" > verified.json
python3 - "${receipts[0]}" <<'PY'
import json
import os
import sys
from pathlib import Path

actual = json.loads(Path("verified.json").read_bytes())
expected = json.loads(Path(sys.argv[1]).read_bytes())
if not actual.pop("reconciliation_only") or actual != expected:
    raise ValueError("receipt drift")
variant = os.environ["RR_SPARK_VARIANT"]
if variant == "capacity":
    coverage, = Path("root").glob("out_rr_*_predict/result.json")
    counts = json.loads(coverage.read_bytes())["counts"]
    expected_counts = (50000, counts["empty"], counts["results"])
else:
    expected_counts = (943, 0, 9430 if variant == "custom" else 18828)
if (actual["keys"], actual["empty"], actual["row_count"]) != expected_counts or not actual["receipt"].startswith("hdfs-"):
    raise ValueError("unexpected receipt")
print("HDFS_RECEIPT_OK", actual["generation"], actual["keys"], actual["row_count"], actual["receipt"])
PY
for phase in prepare fit predict; do
    files=(root/rr_*_"$phase")
    [[ ${#files[@]} == 1 && -f ${files[0]} ]]
    attempt=$(basename "${files[0]}")
    [[ $attempt =~ ^rr_[0-9a-f]{32}_$phase$ ]]
    "$hdfs" dfs -cat "$root/measure_$attempt.json" | python3 -c 'import json,sys
v=json.load(sys.stdin)
assert v["phase"] in ("prepare","fit","predict") and v["tasks"] > 0
assert all(type(n)==int and n>=0 for k,n in v.items() if k!="phase")
print("SPARK_MEASURE",json.dumps(v,sort_keys=True))'
done
rm in_flight

#!/bin/bash
# Resume only an already-bound MovieLens workspace. No provisioning or DDL.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
source .rr-private/cluster.env
source .rr-private/hive.env
dir=.rr-private/studio-sessions
[[ ! -e .rr-private/studio-gateway.json ]] || { echo '已有集群通道，请在原项目点击重新连接。'; exit 1; }
[[ -f $dir/latest || $# == 1 ]] || { echo '没有已保存的回放，请核对工作区。'; exit 1; }
run=${1:-$(cat "$dir/latest")}
[[ $run =~ ^[a-f0-9]{24}$ && -f $dir/$run.binding && -f $dir/$run.remote ]]
remote=$(cat "$dir/$run.remote")
binding=$(cat "$dir/$run.binding")
[[ $remote =~ ^/tmp/tmp\.[[:alnum:]]{6,32}$ && $binding =~ ^[a-f0-9]{64}$ ]]
[[ $RR_QUEUE == default && $RR_HIVE_DATABASE =~ ^[a-z][a-z0-9_]{0,63}$ && $RR_HIVE_PREFIX =~ ^[a-z][a-z0-9_]{0,25}$ ]]
[[ $RR_SSH =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ && $RR_ENV =~ ^/[a-zA-Z0-9._/-]+$ && $RR_JAVA_HOME =~ ^/[a-zA-Z0-9._/-]+$ ]]
port=$(python3 -c 'import socket
with socket.socket() as s:
    s.bind(("127.0.0.1", 0))
    print(s.getsockname()[1])')
token=$(openssl rand -hex 32)
work=$(mktemp -d .rr-private/studio-sessions/reopen.XXXXXXXX)
finish() {
    if [[ "$work/bridge" -ef .rr-private/studio-gateway.json ]]; then rm .rr-private/studio-gateway.json; fi
    rm -f -- "$work/bridge"
    rmdir "$work"
}
trap finish EXIT
printf '{"port":%s,"token":"%s","binding":"%s"}' "$port" "$token" "$binding" > "$work/bridge"
# Send secrets only over SSH stdin, never on the command line or in diagnostics.
{
    printf 'export RR_ENV=%q JAVA_HOME=%q\n' "$RR_ENV" "$RR_JAVA_HOME"
    printf 'readonly workspace=%q batch=%q db=%q stem=%q port=%q token=%q\n' "$remote" "$run" "$RR_HIVE_DATABASE" "$RR_HIVE_PREFIX" "$port" "$token"
    cat <<'REMOTE'
set -eo pipefail
umask 077
source "$RR_ENV"
set -u
export PATH="$JAVA_HOME/bin:$PATH" LC_ALL=en_US.utf8
[[ ! -L $workspace && -O $workspace && $(stat -c '%a' "$workspace") == 700 ]]
cd "$workspace"
[[ $PWD == "$workspace" && $(cat OWNER) == "$batch" && -f hive.pending && -f in_flight ]]
[[ -s ledger/control.db && -x readyrec && -O readyrec && ! -L readyrec ]]
if ! remote_version=$(./readyrec --version 2>/dev/null) || [[ $remote_version != readyrec\ * ]]; then
    echo '远端工作区缺少 readyrec serve，请先升级该工作区的可执行文件。' >&2
    exit 1
fi
[[ $("$HADOOP_HOME/bin/hdfs" dfs -cat "readyrec-$batch/OWNER") == "$batch" ]]
export RUN="$batch" RR_QUEUE=default RR_SPARK_VARIANT=default RR_SPARK_HIVE=1
export RR_HIVE_DATABASE="$db" RR_HIVE_PREFIX="$stem"
export RR_SUBJECT_EXPORT=true RR_SINKS="$PWD/sinks.yaml" RR_SPARK_CONFIG="$PWD/site.json"
export RR_SINK_REPLAY_FILE="$PWD/receiver.json" RR_HDFS_TARGET="readyrec-$RUN/deliveries"
export RR_DRIVER_HOST=${RR_DRIVER_HOST:-$(awk '{print $3}' <<<"$SSH_CONNECTION")}
export RR_HIVE_LOG_DIR="$PWD"
export RR_SINK_HIVE_DETAIL_FILE="$PWD/hive_detail.json" RR_SINK_HIVE_USER_FILE="$PWD/hive_user.json"
python3 -B - <<'PY'
import json, os, time, calendar
from pathlib import Path

env = os.environ
def read(name):
    return json.loads(Path(name).read_bytes())
scope = dict(run=env['RUN'], database=env['RR_HIVE_DATABASE'], prefix=env['RR_HIVE_PREFIX'])
cfg = read("site.json")
grant = read("root/grant.json")
if (read("hive-scope.json") != scope or cfg["worker_root"] != "readyrec-"+env["RUN"]
        or read("receiver.json")["hdfs_uri"] != env["RR_HDFS_TARGET"]
        or grant["purpose"] != "public_replay" or cfg["valid_until"] != grant["valid_until"]):
    raise SystemExit('回放范围不匹配')
if calendar.timegm(time.strptime(cfg["valid_until"], "%Y-%m-%dT%H:%M:%SZ")) <= time.time():
    raise SystemExit('授权已过期，仅可查看既有核验证据')
for kind in ("user", "detail"):
    target = read("hive_" + kind + ".json")
    if (target["spark_hive"]["table"] != f"{scope['database']}.{scope['prefix']}_{kind}_{scope['run']}"
            or target["hdfs_uri"] != env["RR_HDFS_TARGET"]):
        raise SystemExit('目标表不匹配')
PY
address="127.0.0.1:$port"
log=$(mktemp "$PWD/reopen.XXXXXXXX")
RR_ADMIN_TOKEN="$token" ./readyrec serve -protocol 2 -addr "$address" -data "$PWD/ledger" \
    -spark-config "$RR_SPARK_CONFIG" -spark-profile "$PWD/profile.json" </dev/null >"$log" 2>&1 &
pid=$!
trap 'kill -TERM "$pid" 2>/dev/null || true; wait "$pid" || true' EXIT
for ((j=0; j<120; j++)); do
    kill -0 "$pid"
    if grep -Fq "\"address\":\"$address\"" "$log"; then break; fi
    sleep 0.25
done
grep -Fq "\"address\":\"$address\"" "$log"
echo STUDIO_RESUMED
for ((j=0; j<330; j++)); do
    kill -0 "$pid"
    sleep 10
    echo ACTIVE
done
REMOTE
} | ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 -o ExitOnForwardFailure=yes \
    -o ServerAliveInterval=20 -o ServerAliveCountMax=5 -L "127.0.0.1:$port:127.0.0.1:$port" "$RR_SSH" 'bash -s' | {
    while IFS= read -r line; do
        if [[ $line == STUDIO_RESUMED ]]; then
            ln "$work/bridge" .rr-private/studio-gateway.json
            echo '原回放已连接。请打开原项目的「Spark 集群」。关闭此终端不会删除交付结果。'
        fi
    done
}

#!/usr/bin/env bash
# 运维入口只传本次公开回放的五份投影、程序与模板。原始压缩包、站点配置和私钥不打包。
set -euo pipefail
cd "$(dirname "$0")/.."
: "${RR_SSH:?SSH alias}" "${RR_QUEUE:?YARN queue}" "${RR_ENV:?gateway environment file}" "${RR_JAVA_HOME:?gateway Java home}"
[[ $RR_SSH =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ && $RR_QUEUE =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]]
[[ $RR_ENV =~ ^/[a-zA-Z0-9._/-]+$ && $RR_JAVA_HOME =~ ^/[a-zA-Z0-9._/-]+$ ]]
umask 077
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir -p "$work/root"
export RR_SPARK_VARIANT=${RR_SPARK_VARIANT:-default}
export RR_SPARK_HIVE=${RR_SPARK_HIVE:-0}
export RR_HIVE_DATABASE=${RR_HIVE_DATABASE:-}
export RR_HIVE_PREFIX=${RR_HIVE_PREFIX:-}
[[ $RR_SPARK_HIVE == 0 || $RR_SPARK_HIVE == 1 ]]
if [[ -n $RR_HIVE_DATABASE || -n $RR_HIVE_PREFIX ]]; then
    [[ $RR_SPARK_HIVE == 1 && $RR_HIVE_DATABASE =~ ^[a-z][a-z0-9_]{0,63}$ && $RR_HIVE_PREFIX =~ ^[a-z][a-z0-9_]{0,25}$ ]] ||
        { echo "请同时指定已授权的精确测试库名 RR_HIVE_DATABASE 和表前缀 RR_HIVE_PREFIX。" >&2; exit 1; }
fi
if [[ $RR_SPARK_HIVE == 1 ]]; then
    [[ $RR_QUEUE == default && $RR_SPARK_VARIANT == default && ( ${2:-} == --dashboard || ${2:-} == --interactive ) ]] ||
        { echo "Hive 公开回放仅用于 default 队列的 MovieLens 页面验收。" >&2; exit 1; }
fi
case $RR_SPARK_VARIANT in
    default|custom) python3 scripts/prepare_movielens.py "${1:?MovieLens 100K zip}" "$work/root" ;;
    capacity)
        [[ ${RR_CAPACITY_ROWS:-} =~ ^(100000|1000000|1800000)$ ]]
        python3 scripts/prepare_capacity.py "${1:?MovieLens 100K zip}" "$work/root" "$RR_CAPACITY_ROWS" ;;
    *) exit 1 ;;
esac
[[ $RR_SPARK_VARIANT == default || ${2:-} == --dashboard ]]
export GOOS=linux GOARCH=amd64 CGO_ENABLED=0
mode=${2:-cli}
[[ $mode == cli || $mode == --dashboard || $mode == --interactive ]]
programs=(readyrec-spark readyrec-handoff)
ssh_args=(-T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 -o ServerAliveInterval=20 -o ServerAliveCountMax=5)
if [[ $mode != cli ]]; then
    programs=(readyrec)
    if [[ $mode == --interactive ]]; then
        [[ -t 0 ]] || { echo "请在交互终端启动" >&2; exit 1; }
    elif [[ $RR_SPARK_HIVE != 1 ]]; then
        programs+=(readyrec-handoff)
    fi
    if [[ ${RR_STUDIO:-0} != 1 ]]; then
        (cd web && npm run build)
    else
        [[ $mode == --interactive && $RR_SPARK_HIVE == 1 ]]
    fi
    port=$(python3 -c 'import socket
with socket.socket() as s:
    s.bind(("127.0.0.1", 0))
    print(s.getsockname()[1])')
    token=$(openssl rand -hex 32)
    ssh_args+=(-o ExitOnForwardFailure=yes -L "127.0.0.1:$port:127.0.0.1:$port")
fi
for name in "${programs[@]}"; do
    go build -trimpath -ldflags="-s -w" -o "$work/$name" "./cmd/$name"
done
if [[ $mode != --interactive && $RR_SPARK_HIVE != 1 ]]; then
    go test -c -trimpath -ldflags="-s -w" -o "$work/oracle" ./internal/warehouse
    programs+=(oracle)
fi
run=$(openssl rand -hex 12)
[[ $run =~ ^[a-f0-9]{24}$ ]]
{
    printf 'export RR_ENV=%q JAVA_HOME=%q RR_QUEUE=%q RUN=%q\n' "$RR_ENV" "$RR_JAVA_HOME" "$RR_QUEUE" "$run"
    printf 'export RR_SPARK_VARIANT=%q RR_SPARK_HIVE=%q\n' "$RR_SPARK_VARIANT" "$RR_SPARK_HIVE"
    printf 'readonly replay_database=%q replay_prefix=%q\n' "$RR_HIVE_DATABASE" "$RR_HIVE_PREFIX"
    cat <<'REMOTE'
set -eo pipefail
umask 077
source "$RR_ENV"
set -u
export RR_HIVE_DATABASE="$replay_database" RR_HIVE_PREFIX="$replay_prefix"
export PATH="$JAVA_HOME/bin:$PATH" LC_ALL=en_US.utf8
test "$(uname -ms)" = "Linux x86_64"
"$SPARK_HOME/bin/spark-submit" --version 2>&1 | grep 'version 3.3.0' >/dev/null
hdfs="$HADOOP_HOME/bin/hdfs"
timeout 15 "$hdfs" dfs -test -d .
temp=$(mktemp -d)
cd "$temp"
export RR_SPARK_CONFIG="$PWD/site.json"
root="readyrec-$RUN"
printf '%s' "$RUN" > OWNER
owned=0
cleanup() {
    if [[ -e in_flight ]]; then
        echo "远端作业待核实。请在提交节点按原尝试号对账，保留本次工作区 $temp" >&2
        return 1
    fi
    if [[ $owned == 1 ]]; then
        [[ $("$hdfs" dfs -cat "$root/OWNER") == "$RUN" ]] || return 1
        if [[ -e hive.pending ]]; then
            bash scripts/yarn/hive_replay.sh clean || {
                echo "Hive 元数据未清理，请保留本次工作区 $temp 与 HDFS 目录。" >&2
                return 1
            }
        fi
        "$hdfs" dfs -rm -r -skipTrash "$root" >/dev/null
        "$hdfs" dfs -test -d .
        if "$hdfs" dfs -test -e "$root"; then return 1; fi
    fi
    [[ $(cat "$temp/OWNER") == "$RUN" ]] || return 1
    cd /
    rm -rf -- "$temp"
    test ! -e "$temp"
    echo READYREC_CLEAN
}
trap cleanup EXIT
base64 -d <<'ARCHIVE' | tar -xzf -
REMOTE
    COPYFILE_DISABLE=1 tar --format=ustar -czf - scripts/build_spark.sh scripts/yarn/*.sh scripts/yarn/*.py \
        warehouse/spark/src/main/scala/org/readyrec/batch/*.scala warehouse/yarn/*.java \
        docs/reference/examples/course_home/{warehouse-task.json,batch.sql,recall.sql} \
        -C "$work" root "${programs[@]}" | base64 | LC_ALL=C fold -w 76
    printf '\nARCHIVE\n'
    cat <<'REMOTE'
bash scripts/yarn/build.sh
bash scripts/build_spark.sh "$PWD/worker.jar"
"$hdfs" dfs -mkdir "$root"
"$hdfs" dfs -chmod 700 "$root"
"$hdfs" dfs -put OWNER "$root/OWNER"
owned=1
REMOTE
    if [[ $mode != cli ]]; then
        if [[ ${RR_STUDIO:-0} == 1 ]]; then
            printf '%s\n' 'echo "STUDIO_WORKSPACE $PWD"'
        fi
        printf 'port=%q token=%q\nsource scripts/yarn/dashboard.sh\n' "$port" "$token"
        for ((i=0; i<600; i++)); do
            if [[ -f $work/stopped ]]; then exit 1; fi
            if grep -qx DASHBOARD_LISTEN "$work/status" 2>/dev/null; then break; fi
            sleep 1
        done
        grep -qx DASHBOARD_LISTEN "$work/status"
        preview=$(awk -F, 'NR==2 {print $1; exit}' "$work/root/subjects.csv")
        if [[ $mode == --interactive ]]; then
            printf '%s' "$token" > "$work/access"
            printf '%s' "$preview" > "$work/preview"
            if [[ ${RR_STUDIO:-0} == 1 ]]; then
                # Retain only a non-authorizing binding and location for reconnect.
                dir=.rr-private/studio-sessions
                mkdir -p "$dir"
                remote=$(awk '$1=="STUDIO_WORKSPACE" { print $2; exit }' "$work/status")
                [[ $remote =~ ^/tmp/tmp\.[[:alnum:]]{6,32}$ ]]
                printf '%s' "$token" | python3 -c 'import sys, hashlib; print(hashlib.sha256(sys.stdin.buffer.read()).hexdigest())' >"$dir/$run.binding"
                printf '%s\n' "$remote" >"$dir/$run.remote"
                printf '%s\n' "$run" >"$dir/next-$run"
                mv "$dir/next-$run" "$dir/latest"
                printf '{"port":%s,"token":"%s"}' "$port" "$token" > "$work/bridge"
                ln "$work/bridge" .rr-private/studio-gateway.json
                printf 'Studio 集群通道已就绪。请在项目内选择 Spark 集群。关闭前请先核对交付。\n' >&2
                printf '仅在需要清理本次演练时，输入 clean-%s 并按回车。\n' "$run" >&2
                while read -rt 3300 choice; do
                    if [[ $choice == "clean-$run" ]]; then
                        printf 'close-%s\n' "$run"
                        break
                    fi
                done
                if [[ "$work/bridge" -ef .rr-private/studio-gateway.json ]]; then rm .rr-private/studio-gateway.json; fi
            else
            printf '请打开 http://127.0.0.1:%s/?protocol=v2\n' "$port" >&2
            printf '本次管理令牌文件 %s/access\n公开样本的预览键文件 %s/preview\n' "$work" "$work" >&2
            printf '输入 c 复制令牌，输入 p 复制预览键。确认任务结束后输入 q，停止服务并清理本次临时数据。\n' >&2
            if [[ ${RR_OPEN_BROWSER:-} == 1 ]] && command -v open >/dev/null; then
                open "http://127.0.0.1:$port/?protocol=v2" >&2 || true
            fi
            while read -rt 3300 choice; do
                case "$choice" in
                    c) pbcopy < "$work/access" && echo "已复制本次管理令牌" >&2 ;;
                    p) pbcopy < "$work/preview" && echo "已复制预览键" >&2 ;;
                    q) printf 'close-%s\n' "$run"; break ;;
                esac
            done
            fi
        else
            RR_BROWSER_TOKEN="$token" RR_PREVIEW_KEY="$preview" \
                node web/spark-browser.mjs "http://127.0.0.1:$port" | tee "$work/browser" >&2
            printf 'verify-%s\n' "$run"
        fi
    else
        cat <<'REMOTE'
touch in_flight
python3 scripts/yarn/replay.py prepare fit predict
bash scripts/yarn/verify.sh
python3 -B scripts/yarn/cancel.py
rm in_flight
REMOTE
    fi
} | ssh "${ssh_args[@]}" "$RR_SSH" 'bash -s' | {
    tee "$work/status"
    touch "$work/stopped"
}
grep -qx READYREC_CLEAN "$work/status"
if [[ $RR_SPARK_HIVE == 1 ]]; then
    grep -qx HIVE_CLEAN "$work/status"
fi
if [[ $mode == --dashboard && $RR_SPARK_HIVE == 1 ]]; then
    receipt=$(awk '$1=="HIVE_RECEIPT_OK" {print $2}' "$work/browser")
    delivery=$(awk '$1=="HIVE_DELIVERY_ID" {print $2}' "$work/browser")
    [[ $receipt =~ ^hive-[a-f0-9]{64}$ && $delivery =~ ^delivery_[a-f0-9]{64}$ ]]
    grep -Fqx "HIVE_READBACK_OK $receipt $delivery 943 17526" "$work/status"
    echo DASHBOARD_CONFIRMED
elif [[ $mode == --dashboard ]]; then
    receipt=$(awk '$1=="BROWSER_RECEIPT_OK" {print $2}' "$work/browser")
    [[ $receipt =~ ^hdfs-[a-f0-9]{64}$ ]]
    [[ $receipt == "$(awk '$1=="HDFS_RECEIPT_OK" {print $5}' "$work/status")" ]]
    echo DASHBOARD_CONFIRMED
fi

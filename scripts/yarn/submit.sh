#!/usr/bin/env bash
# 只由受信节点的 readyrec spark 调用。固定资源上限，避免站点默认动态扩容。
set -euo pipefail
umask 077
here=$(cd "$(dirname "$0")" && pwd)
(( $# >= 5 ))
params=("$@")
[[ ${params[$#-4]} == --job-ref && ${params[$#-2]} == --job-digest ]]
attempt=${params[$#-3]}
[[ $attempt =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,91}$ ]]
"$here/gateway.sh" stage "$attempt" "${params[$#-1]}"
log="$(dirname "$RR_SPARK_CONFIG")/$attempt.log"
# 仅在受信回放脚本生成的独占目录启用容量采样。
cores=1
heap=1g
measure=false
partitions=4
if [[ -f $(dirname "$RR_SPARK_CONFIG")/measure ]]; then
    measure=true
    if [[ $(cat "$(dirname "$RR_SPARK_CONFIG")/measure") == capacity ]]; then
        partitions=12
        cores=2
        heap=2g
    fi
fi
"$SPARK_HOME/bin/spark-submit" --name "readyrec-$attempt" --driver-memory 1g \
    --num-executors 1 --executor-cores "$cores" --executor-memory "$heap" \
    --conf spark.readyrec.measure="$measure" --conf spark.executor.metrics.pollingInterval=1000 \
    --conf spark.dynamicAllocation.enabled=false --conf spark.yarn.maxAppAttempts=1 \
    --conf spark.default.parallelism=2 --conf spark.sql.shuffle.partitions="$partitions" \
    --conf spark.sql.adaptive.enabled=false --conf spark.ui.enabled=false \
    --conf spark.sql.session.timeZone=UTC "$@" >"$log" 2>&1
grep -Eo 'application_[0-9]+_[0-9]+' "$log" | sort -u

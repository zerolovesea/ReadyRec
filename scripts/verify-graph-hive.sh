#!/usr/bin/env bash
# Verify exactly one acknowledged Studio graph. No table, path or query overrides.
set -euo pipefail
umask 077
if [[ $# != 3 ]]; then
    echo '用法：scripts/verify-graph-hive.sh <Studio 根目录或 studio.db> <p_项目标识> <g_作业标识>' >&2
    exit 2
fi
here=$(cd "$(dirname "$0")" && pwd -P)
binding=$(python3 -I -B "$here/graph_hive_receipt.py" "$@")
read -r alias env java encoded <<<"$binding"
[[ -n $encoded && $encoded =~ ^[A-Za-z0-9+/=]+$ ]] || exit 1
{
    printf 'export RR_ENV=%q JAVA_HOME=%q\nreadonly payload=%q\n' "$env" "$java" "$encoded"
    cat <<'REMOTE'
set -eo pipefail
umask 077
source "$RR_ENV" >/dev/null
set -u
export PATH="$JAVA_HOME/bin:$PATH" LC_ALL=en_US.utf8
export PYSPARK_DRIVER_PYTHON
PYSPARK_DRIVER_PYTHON=$(command -v python3)
driver=${RR_DRIVER_HOST:-$(awk '{print $3}' <<<"$SSH_CONNECTION")}
export SPARK_LOCAL_IP="$driver"
work=$(mktemp -d)
cd "$work"
trap 'rm -f -- "$work/readback.py" "$work/readback.log"; rmdir "$work" 2>/dev/null || true' EXIT
cat >readback.py <<'PYSPARK'
REMOTE
    cat "$here/graph_hive_readback.py"
    cat <<'REMOTE'
PYSPARK
if ! "$SPARK_HOME/bin/spark-submit" --master yarn --deploy-mode client --queue default \
    --conf "spark.driver.host=$driver" --name "readyrec-studio-graph-check" --driver-memory 1g \
    --num-executors 1 --executor-cores 1 --executor-memory 1g \
    --conf spark.dynamicAllocation.enabled=false --conf spark.yarn.maxAppAttempts=1 \
    --conf spark.default.parallelism=4 --conf spark.sql.shuffle.partitions=8 \
    --conf spark.ui.enabled=false --conf spark.sql.session.timeZone=UTC \
    "$work/readback.py" "$payload" </dev/null >readback.log 2>&1; then
    grep -E '^RuntimeError: GRAPH_MISMATCH [A-Z_]+$' readback.log || true
    # Report exception classes and the verifier line numbers without emitting
    # site paths, row data, SQL, cluster addresses or stack trace arguments.
    sed -En 's/.*readback.py", line ([0-9]+), in ([A-Za-z0-9_<>]+).*/readback \1 \2/p; s/^([a-zA-Z0-9_.]+(Exception|Error)):.*$/\1/p; s/^Caused by: ([a-zA-Z0-9_.$]+).*/\1/p; s/^py4j.protocol.Py4JError: .*Method ([a-zA-Z0-9_]+).*/py4j method \1/p' readback.log | tail -14 >&2
    echo '只读复核未通过，请核实作业凭证、集群状态与授权。' >&2
    exit 1
fi
grep -E '^GRAPH_HIVE_VERIFIED application_[0-9]+_[0-9]+ \{[a-z0-9_":,]+\}$' readback.log
REMOTE
} | ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=20 \
    -o ServerAliveInterval=15 -o ServerAliveCountMax=3 "$alias" 'bash -s'

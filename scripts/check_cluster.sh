#!/usr/bin/env bash
# 仅接受获准的 SSH 别名、队列和网关环境文件。每次尝试只删除本次创建且标记匹配的目录。
set -euo pipefail
cd "$(dirname "$0")/.."
: "${RR_SSH:?SSH alias}" "${RR_QUEUE:?YARN queue}" "${RR_ENV:?gateway environment file}" "${RR_JAVA_HOME:?gateway Java home}"
[[ $RR_SSH =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ && $RR_QUEUE =~ ^[a-zA-Z0-9._-]+$ ]]
[[ $RR_ENV =~ ^/[a-zA-Z0-9._/-]+$ && $RR_JAVA_HOME =~ ^/[a-zA-Z0-9._/-]+$ ]]
[[ ${RR_DRIVER_HOST:-} =~ ^[a-zA-Z0-9.-]*$ ]]
umask 077
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
python3 scripts/movielens.py "$1" "$work/catalog.csv"
{
  printf 'export JAVA_HOME=%q RR_QUEUE=%q RR_ENV=%q RR_DRIVER_HOST=%q\n' "$RR_JAVA_HOME" "$RR_QUEUE" "$RR_ENV" "${RR_DRIVER_HOST:-}"
  cat <<'REMOTE'
set -eo pipefail
umask 077
source "$RR_ENV"
set -u
export PATH="$JAVA_HOME/bin:$PATH"
export LC_ALL=en_US.utf8
driver=${RR_DRIVER_HOST:-$(awk '{print $3}' <<<"$SSH_CONNECTION")}
[[ $driver =~ ^[a-zA-Z0-9.-]+$ ]]
hdfs="$HADOOP_HOME/bin/hdfs"
hadoop="$HADOOP_HOME/bin/hadoop"
"$SPARK_HOME/bin/spark-submit" --version 2>&1 | grep 'version 3.3.0' >/dev/null
timeout 15 "$hdfs" dfs -test -d /
temp=$(mktemp -d)
cd "$temp"
attempt=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
[[ $attempt =~ ^[a-f0-9]{32}$ ]]
root="readyrec-$attempt"
owned=0
cleanup() {
  cd /
  rm -rf -- "$temp"
  if [[ $owned == 1 ]]; then
    [[ $("$hdfs" dfs -cat "$root/OWNER") == "$attempt" ]] || return 1
    "$hdfs" dfs -rm -r -skipTrash "$root" >/dev/null
    "$hdfs" dfs -test -d .
    if "$hdfs" dfs -test -e "$root"; then return 1; fi
    echo READYREC_CLEAN
  fi
}
trap cleanup EXIT
REMOTE
  for file in "$work/catalog.csv" internal/warehouse/spark/Check.scala; do
    printf "base64 -d > %q <<'DATA'\n" "$(basename "$file")"
    base64 < "$file"
    printf '\nDATA\n'
  done
  cat <<'REMOTE'
mkdir classes
java -Xmx512m -cp "$SPARK_HOME/jars/*" scala.tools.nsc.Main -usejavacp -d classes Check.scala
jar cf check.jar -C classes .
"$hdfs" dfs -mkdir "$root"
"$hdfs" dfs -chmod 700 "$root"
printf '%s' "$attempt" | "$hdfs" dfs -put - "$root/OWNER"
owned=1
"$hdfs" dfs -put catalog.csv "$root/catalog.csv"
"$SPARK_HOME/bin/spark-submit" --master yarn --deploy-mode client --name readyrec-public-check \
  --queue "$RR_QUEUE" --driver-memory 1g --num-executors 1 --executor-cores 1 --executor-memory 1g \
  --conf "spark.driver.host=$driver" --conf spark.dynamicAllocation.enabled=false --conf spark.yarn.maxAppAttempts=1 \
  --conf spark.default.parallelism=2 --conf spark.sql.shuffle.partitions=2 --conf spark.sql.session.timeZone=UTC \
  --conf spark.sql.adaptive.enabled=false --conf spark.ui.enabled=false --class readyrec.Check check.jar "$root" >job.log 2>&1 || {
    grep -E 'Exception|Error|Caused by' job.log | head -5 | cut -c1-200 >&2 || true
    exit 1
  }
grep -E '^READYREC_OK application_[0-9]+_[0-9]+ 1682 8402 0 3d3bbf04bab3b422b841859c8d74aa61874f7a4e345c27c7ad6a71f815d8b263$' job.log
app=$(awk '/^READYREC_OK / {print $2}' job.log)
[[ $app =~ ^application_[0-9]+_[0-9]+$ ]]
"$HADOOP_HOME/bin/yarn" application -status "$app" 2>&1 | grep -E 'Final-State[[:space:]]*:[[:space:]]*SUCCEEDED'
REMOTE
} | ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 "$RR_SSH" 'bash -s'

#!/usr/bin/env bash
# Independent read-only check for one Studio MovieLens user-table receipt.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
source .rr-private/cluster.env
source .rr-private/hive.env
[[ $# == 3 && $1 =~ ^[a-f0-9]{24}$ && $2 =~ ^delivery_[a-f0-9]{64}$ && $3 =~ ^build_[a-f0-9]{32}$ ]]
[[ $RR_QUEUE == default && $RR_HIVE_DATABASE =~ ^[a-z][a-z0-9_]{0,63}$ && $RR_HIVE_PREFIX =~ ^[a-z][a-z0-9_]{0,25}$ ]]
[[ $RR_SSH =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ && $RR_ENV =~ ^/[a-zA-Z0-9._/-]+$ && $RR_JAVA_HOME =~ ^/[a-zA-Z0-9._/-]+$ ]]
{
    printf 'export RR_ENV=%q JAVA_HOME=%q\n' "$RR_ENV" "$RR_JAVA_HOME"
    printf 'readonly run=%q db=%q stem=%q delivery=%q build=%q\n' "$1" "$RR_HIVE_DATABASE" "$RR_HIVE_PREFIX" "$2" "$3"
    cat <<'REMOTE'
set -eo pipefail
umask 077
source "$RR_ENV"
set -u
export PATH="$JAVA_HOME/bin:$PATH" LC_ALL=en_US.utf8
[[ $("$HADOOP_HOME/bin/hdfs" dfs -cat "readyrec-$run/OWNER") == "$run" ]]
work=$(mktemp -d)
cd "$work"
trap 'rm -f -- "$work/readback.py" "$work/readback.log"; rmdir "$work" 2>/dev/null || true' EXIT
cat >readback.py <<'PY'
import sys
from pyspark.sql import SparkSession

run, db, stem, delivery, build = sys.argv[1:]
spark = SparkSession.builder.enableHiveSupport().getOrCreate()
try:
    sc = spark.sparkContext
    hive = sc._jvm.org.apache.hadoop.hive.conf.HiveConf()
    if sc.master != "yarn" or not hive.get("hive.metastore.uris", "").strip():
        raise RuntimeError("Missing managed catalog")
    name = f"{stem}_user_{run}"
    table = f"`{db}`.`{name}`"
    metadata = {r[0]: r[1] for r in spark.sql(f"DESCRIBE EXTENDED {table}").collect()}
    fs = sc._jvm.org.apache.hadoop.fs.FileSystem.get(sc._jsc.hadoopConfiguration())
    root = fs.getWorkingDirectory().toString().rstrip("/") + f"/readyrec-{run}/deliveries/hive"
    if (metadata.get("Type") != "EXTERNAL"
            or metadata.get("Location", "").rstrip("/") != f"{root}/{db}/{name}"
            or f"readyrec.run={run}" not in metadata.get("Table Properties", "")):
        raise RuntimeError("Unexpected table owner or location")
    where = f"biz_date='1998-04-23' AND scene='home' AND delivery_id='{delivery}'"
    partitions = spark.sql(f"SHOW PARTITIONS {table}").collect()
    if [p[0] for p in partitions] != [f"biz_date=1998-04-23/scene=home/delivery_id={delivery}"]:
        raise RuntimeError("Unexpected partitions")
    row = spark.sql(f"""
        WITH per_user AS (
          SELECT user_id, COUNT(*) AS n, COUNT(DISTINCT course_id) AS items,
                 COUNT(DISTINCT ranking) AS ranks, MIN(ranking) AS lo, MAX(ranking) AS hi,
                 SUM(CASE WHEN build_id='{build}' AND generation=2 THEN 0 ELSE 1 END) AS stale
          FROM {table} WHERE {where} GROUP BY user_id
        )
        SELECT COUNT(*), SUM(n), SUM(CASE WHEN n<20 THEN 1 ELSE 0 END), MAX(hi),
               SUM(CASE WHEN user_id IS NULL OR n!=items OR n!=ranks OR lo!=1
                             OR hi!=n OR hi>20 OR stale>0 THEN 1 ELSE 0 END)
        FROM per_user
    """).first()
    print("STUDIO_READBACK", sc.applicationId, *row, flush=True)
    if tuple(row) != (943, 17526, 723, 20, 0):
        raise RuntimeError("MovieLens baseline mismatch")
finally:
    spark.stop()
PY
export PYSPARK_DRIVER_PYTHON
PYSPARK_DRIVER_PYTHON=$(command -v python3)
driver=${RR_DRIVER_HOST:-$(awk '{print $3}' <<<"$SSH_CONNECTION")}
if ! "$SPARK_HOME/bin/spark-submit" --master yarn --deploy-mode client --queue default \
    --conf "spark.driver.host=$driver" --name "readyrec-readback-$run" --driver-memory 1g \
    --num-executors 1 --executor-cores 1 --executor-memory 1g \
    --conf spark.dynamicAllocation.enabled=false --conf spark.yarn.maxAppAttempts=1 \
    --conf spark.default.parallelism=2 --conf spark.sql.shuffle.partitions=2 \
    --conf spark.ui.enabled=false --conf spark.sql.session.timeZone=UTC \
    "$work/readback.py" "$run" "$db" "$stem" "$delivery" "$build" </dev/null >readback.log 2>&1; then
    grep -E '^(STUDIO_READBACK |RuntimeError: (Unexpected|Missing|MovieLens))' readback.log || true
    echo "只读复核未通过，请核对回放范围、交付凭证及集群状态。" >&2
    exit 1
fi
grep -E '^STUDIO_READBACK application_[0-9]+_[0-9]+ 943 17526 723 20 0$' readback.log
REMOTE
} | ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 "$RR_SSH" 'bash -s'

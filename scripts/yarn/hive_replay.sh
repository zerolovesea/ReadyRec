#!/usr/bin/env bash
# 只创建、验证和清理本次公开回放的外部表。独立进程通过 Hive catalog 重新执行聚合查询。
set -euo pipefail
umask 077
[[ $RUN =~ ^[a-f0-9]{24}$ && $(cat OWNER) == "$RUN" && $RR_SPARK_CONFIG == "$PWD/site.json" ]]
[[ $RR_SPARK_HIVE == 1 && $RR_QUEUE == default && $RR_HDFS_TARGET == "readyrec-$RUN/deliveries" ]]
if [[ -n ${RR_HIVE_DATABASE:-} || -n ${RR_HIVE_PREFIX:-} ]]; then
    [[ ${RR_HIVE_DATABASE:-} =~ ^[a-z][a-z0-9_]{0,63}$ && ${RR_HIVE_PREFIX:-} =~ ^[a-z][a-z0-9_]{0,25}$ ]]
fi
[[ $("$HADOOP_HOME/bin/hdfs" dfs -cat "readyrec-$RUN/OWNER") == "$RUN" ]]
case ${1:-} in
    create)
        [[ ! -e hive.pending && ! -e in_flight ]]
        python3 -B scripts/yarn/hive_replay.py configure
        if [[ -n ${RR_HIVE_DATABASE:-} ]]; then
            "$HADOOP_HOME/bin/hdfs" dfs -mkdir -p \
                "$RR_HDFS_TARGET/hive/$RR_HIVE_DATABASE/${RR_HIVE_PREFIX}_detail_$RUN" \
                "$RR_HDFS_TARGET/hive/$RR_HIVE_DATABASE/${RR_HIVE_PREFIX}_user_$RUN"
        else
            "$HADOOP_HOME/bin/hdfs" dfs -mkdir -p "readyrec-$RUN/hive-catalog/rr_$RUN" \
                "$RR_HDFS_TARGET/hive/rr_$RUN/rec_detail" "$RR_HDFS_TARGET/hive/rr_$RUN/rec_user"
        fi
        touch hive.pending
        ;;
    clean) [[ -e hive.pending && ! -e in_flight ]] ;;
    verify) [[ -e hive.pending && -e in_flight ]] ;;
    *) exit 1 ;;
esac
[[ ${RR_DRIVER_HOST:-} =~ ^[a-zA-Z0-9.-]+$ ]]
export PYSPARK_DRIVER_PYTHON
PYSPARK_DRIVER_PYTHON=$(command -v python3)
log="$PWD/hive-$1.log"
if ! "$SPARK_HOME/bin/spark-submit" --master yarn --deploy-mode client --queue "$RR_QUEUE" \
    --conf "spark.driver.host=$RR_DRIVER_HOST" --name "readyrec-hive-$1-$RUN" --driver-memory 1g \
    --num-executors 1 --executor-cores 1 --executor-memory 1g \
    --conf spark.dynamicAllocation.enabled=false --conf spark.yarn.maxAppAttempts=1 \
    --conf spark.default.parallelism=2 --conf spark.sql.shuffle.partitions=2 \
    --conf spark.sql.adaptive.enabled=false --conf spark.ui.enabled=false \
    --conf spark.sql.session.timeZone=UTC "$PWD/scripts/yarn/hive_replay.py" "$1" \
    </dev/null >"$log" 2>&1; then
    echo "Hive $1 未通过，请在本次私有工作区核对 $log" >&2
    exit 1
fi
grep -E "^HIVE_CATALOG_OK $1 application_[0-9]+_[0-9]+$" "$log"
if [[ $1 == verify ]]; then
    grep -E '^HIVE_READBACK_OK hive-[0-9a-f]{64} delivery_[0-9a-f]{64} 943 17526$' "$log"
fi
if [[ $1 != create ]]; then
    rm hive.pending
    echo HIVE_CLEAN
fi

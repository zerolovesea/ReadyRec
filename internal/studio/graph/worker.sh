#!/usr/bin/env bash
set -euo pipefail
umask 077
job=$1 attempt=$2 phase=$3 executors=$4 cores=$5 memory=$6 budget=$7 code=$8
export SPARK_LOCAL_IP="$RR_DRIVER_HOST"
stage=compile
fail() {
    rc=$?
    if [[ ! -f done ]]; then
        echo "$stage" >failed.new
        mv failed.new failed
    fi
    exit "$rc"
}
trap fail EXIT
cache="$PWD/../../workers"
mkdir -p "$cache"
[[ -O $cache && ! -L $cache && $code =~ ^[a-f0-9]{64}$ ]]
jarfile="$cache/$code.jar"
(
    flock -x 8
    if [[ ! -s $jarfile ]]; then
        mkdir classes
        java -Xmx1g -cp "$SPARK_HOME/jars/*" scala.tools.nsc.Main -usejavacp -target:jvm-1.8 -d classes Studio*.scala HiveFeature*.scala
        jar cf worker.jar -C classes .
        mv worker.jar "$jarfile"
    fi
) 8>"$cache/compile.lock"
if [[ -f cancel ]]; then stage=cancelled; exit 0; fi
stage=submit
"$SPARK_HOME/bin/spark-submit" --master yarn --deploy-mode client --queue default \
    --name "readyrec-$job-$attempt" --class org.readyrec.batch.StudioGraph \
    --driver-memory 1536m --num-executors "$executors" --executor-cores "$cores" --executor-memory "${memory}m" \
    --conf "spark.driver.host=$RR_DRIVER_HOST" --conf spark.driver.maxResultSize=128m \
    --conf spark.yarn.maxAppAttempts=1 --conf spark.dynamicAllocation.enabled=false --conf spark.ui.enabled=false \
    --conf spark.sql.adaptive.enabled=false --conf spark.sql.session.timeZone=UTC --conf spark.sql.shuffle.partitions=12 \
    --conf spark.default.parallelism=12 --conf spark.executor.metrics.pollingInterval=1000 \
    --conf spark.yarn.submit.waitAppCompletion=true "$jarfile" "$PWD" >spark.log 2>&1 &
driver=$!
begin=$SECONDS
while kill -0 "$driver" 2>/dev/null; do
    if [[ ! -f app ]]; then
        id=$(sed -nE 's/.*Submitted application (application_[0-9]+_[0-9]+).*/\1/p' spark.log | head -1 || true)
        if [[ $id =~ ^application_[0-9]+_[0-9]+$ ]]; then echo "$id" >app.tmp;mv app.tmp app;fi
    fi
    if [[ $phase != deliver && ( -f cancel || $((SECONDS-begin)) -gt $budget ) && $stage != cancelled && $stage != timeout ]]; then
        if [[ -f cancel ]]; then stage=cancelled; else stage=timeout; fi
        kill -TERM "$driver" 2>/dev/null || true
    fi
    sleep 2
done
if wait "$driver" && [[ -s result.json ]]; then
    touch done
elif [[ $stage == cancelled || $stage == timeout ]]; then
    if [[ -e app ]]; then
        id=$(cat app)
        [[ $id =~ ^application_[0-9]+_[0-9]+$ ]]
        # Never report a completed cancellation until YARN confirms a terminal state.
        if ! "$HADOOP_HOME/bin/yarn" application -status "$id" 2>&1 | grep -E 'State[[:space:]]*:[[:space:]]*(KILLED|FINISHED|FAILED)' >/dev/null; then stage=unknown;fi
    fi
    exit 1
else
    if [[ -s step ]]; then stage=$(cat step); fi
    exit 1
fi

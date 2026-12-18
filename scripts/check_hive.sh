#!/usr/bin/env bash
# 用临时本机 Spark Thrift Server 和同目录 Derby 元数据测试 Hive JDBC 分区交付。
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
spark=${SPARK_HOME:-/usr/local/spark}
work=$(mktemp -d)
server=""
cleanup() {
  if [[ -n $server ]]; then
    kill "$server" 2>/dev/null || true
    wait "$server" || true
  fi
  python3 -c 'import shutil, sys; shutil.rmtree(sys.argv[1])' "$work"
}
trap cleanup EXIT
cd "$work"
mkdir conf
bash "$root/scripts/build_spark.sh" "$work/worker.jar"
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
export JAVA_HOME="${JAVA_HOME:-$(/usr/libexec/java_home)}"
local_spark() {
  env -i PATH="$PATH" HOME="$work" JAVA_HOME="$JAVA_HOME" SPARK_HOME="$spark" SPARK_CONF_DIR="$work/conf" SPARK_LOCAL_IP=127.0.0.1 "$@"
}
env -i PATH="$PATH" HOME="$work" JAVA_HOME="$JAVA_HOME" SPARK_HOME="$spark" SPARK_CONF_DIR="$work/conf" SPARK_LOCAL_IP=127.0.0.1 \
  "$spark/bin/spark-submit" --master 'local[2]' --class org.apache.spark.sql.hive.thriftserver.HiveThriftServer2 \
  --conf spark.ui.enabled=false --conf spark.hadoop.fs.defaultFS=file:/// --conf spark.sql.warehouse.dir="$work/wh" \
  --conf spark.sql.shuffle.partitions=2 spark-internal --hiveconf hive.server2.thrift.bind.host=127.0.0.1 \
  --hiveconf "hive.server2.thrift.port=$port" >server.log 2>&1 &
server=$!
for ((i=0; i<60; i++)); do
  if grep -q 'HiveThriftServer2 started' server.log; then break; fi
  if ! kill -0 "$server" 2>/dev/null; then tail -20 server.log; exit 1; fi
  sleep 1
done
url="jdbc:hive2://127.0.0.1:$port/default"
work=$(pwd -P)
cat >create.sql <<SQL
CREATE DATABASE demo;
CREATE EXTERNAL TABLE demo.rec_detail (
  seed_id STRING, item_id STRING, pos INT, reason STRING,
  build_id STRING, generation BIGINT, valid_until STRING
) PARTITIONED BY (dt STRING, scene STRING, delivery_id STRING)
STORED AS PARQUET LOCATION 'file:$work/results';
ALTER TABLE demo.rec_detail ADD PARTITION (dt='20010101',scene='wrong',delivery_id='wrong_id') LOCATION 'file:$work/other';
DESCRIBE FORMATTED demo.rec_detail;
SQL
local_spark "$spark/bin/beeline" -u "$url" -n probe -f create.sql >beeline.log 2>&1 || { tail -12 beeline.log; exit 1; }
cd "$root"
RR_TEST_HIVE="$url" RR_TEST_JAVA="$JAVA_HOME/bin/java" RR_TEST_CLASSPATH="$work/worker.jar:$spark/jars/*" \
  go test -count=1 -v -run '^TestHiveDelivery$' ./internal/sink | tee "$work/result.log" || { tail -35 "$work/beeline.log"; tail -15 "$work/server.log"; exit 1; }
grep -q "^--- PASS: TestHiveDelivery" "$work/result.log"
echo READYREC_HIVE_OK

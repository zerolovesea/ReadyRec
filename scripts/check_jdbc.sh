#!/usr/bin/env bash
# 用临时本机 Spark Thrift Server 和同目录 Derby 元数据测试 Hive JDBC 投影。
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
  rm -rf -- "$work"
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
cp "$root/docs/reference/examples/next_item/events.csv" events.csv
cat > create.sql <<SQL
CREATE TABLE test_items USING parquet AS SELECT '001' AS item_id, 'Y' AS active, '20261214' AS dt;
CREATE DATABASE demo;
CREATE TABLE demo.play_snapshot USING parquet AS
 SELECT _c0 AS event_id, _c1 AS session_id, _c2 AS item_id, _c3 AS event_time, '20261214' AS dt
 FROM csv.\`$work/events.csv\` WHERE _c0 LIKE 'E%';
SQL
local_spark "$spark/bin/beeline" -u "$url" -n probe -f create.sql >beeline.log 2>&1 || { tail -12 beeline.log; exit 1; }
printf '{"url":"%s","user":"probe","password":"","columns":["item_id","active"],"view":"default.test_items","partition":"dt","dt":"20261214"}' "$url" |
  "$JAVA_HOME/bin/java" -cp "$work/worker.jar:$spark/jars/*" org.readyrec.batch.Projection >items.json
python3 -c 'import json; assert json.load(open("items.json")) == {"columns":["item_id","active"],"rows":[["001","Y"]]}'
cd "$root"
RR_TEST_JDBC="$url" RR_TEST_JAVA="$JAVA_HOME/bin/java" RR_TEST_CLASSPATH="$work/worker.jar:$spark/jars/*" \
  go test -count=1 -run '^TestWarehouse(Projection|Recipe)$' ./internal/source ./internal/httpapi
echo READYREC_JDBC_OK

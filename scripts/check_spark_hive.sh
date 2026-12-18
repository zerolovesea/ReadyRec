#!/usr/bin/env bash
# 在隔离的本地 Hive Metastore 验证真实 Go 封存、Spark SQL 分区登记和跨进程回查。
set -euo pipefail
umask 077
root="$(cd "$(dirname "$0")/.." && pwd)"
spark=${SPARK_HOME:-/usr/local/spark}
work=$(mktemp -d)
trap 'rm -r -- "$work"' EXIT
cd "$root"
go run ./scripts/check_spark_hive_fixture.go "$work" > "$work/request.json"
bash scripts/build_spark.sh "$work/worker.jar"
cd "$work"
work=$(pwd -P)
mkdir conf
export JAVA_HOME="${JAVA_HOME:-$(/usr/libexec/java_home)}"
local_spark() {
  local program=$1
  shift
  env -i PATH="$PATH" HOME="$work" JAVA_HOME="$JAVA_HOME" SPARK_HOME="$spark" SPARK_CONF_DIR="$work/conf" SPARK_LOCAL_IP=127.0.0.1 \
    "$spark/bin/$program" --master 'local[2]' --conf spark.ui.enabled=false --conf spark.hadoop.fs.defaultFS=file:/// \
    --conf spark.sql.warehouse.dir="$work/wh" --conf spark.sql.shuffle.partitions=2 "$@" > spark.log 2>&1 || {
    tail -65 spark.log
    return 1
  }
}
cat > create.sql <<SQL
CREATE DATABASE demo;
CREATE EXTERNAL TABLE demo.rec_detail (
  member_id STRING, film_id STRING, pos INT, why STRING,
  build_id STRING, generation BIGINT, valid_until STRING
) PARTITIONED BY (day_id STRING, scene STRING, delivery_id STRING)
STORED AS PARQUET LOCATION 'file:$work/deliveries/hive/demo/rec_detail';
SQL
local_spark spark-sql -f create.sql
for action in init mapping marker commit lookup preview duplicate; do
  python3 - "$action" <<'PY'
import json, sys
with open("request.json") as f:
    request = json.load(f)
action = sys.argv[1]
request["action"] = action if action in ("preview", "lookup") else "commit"
if action == "init":
    request["date_format"] = "unsupported"
if action == "mapping":
    request["columns"][0:2] = ["film_id", "member_id"]
if action == "marker":
    request["marker"] = "0" * 64
with open("input.json","w") as f:
    json.dump(request, f)
PY
  local_spark spark-submit --class org.readyrec.batch.SparkHive "$work/worker.jar" "$work/input.json" "$work/$action.json"
  python3 - "$action" <<'PY' || { tail -40 spark.log; exit 1; }
import json, sys
action = sys.argv[1]
with open(action + ".json") as f:
    out = json.load(f)
with open("request.json") as f:
    req = json.load(f)
if action in ("init", "mapping", "marker", "duplicate"):
    assert out == {"status":"rejected"}
else:
    assert out["status"] == "verified" and out["row_count"] == 12 and out["marker"] == req["marker"]
    if action == "preview":
        assert "19980423" in out["sql"] and req["batch"]["delivery_id"] in out["sql"]
        assert out["sql"].endswith("LIMIT 10") and len(out["rows"]) == 10
        assert out["rows"][0] == ["001","01","1","POPULAR","build_test","1",req["batch"]["valid_until"]]
        assert out["rows"][1][1:3] == ["1","2"]
print("Spark Hive", action, "OK")
PY
done
# 总行数相同的错值、额外物理列、重定向和混入分片均须拒绝，查询不允许伪造提交拒绝回执。
cat > drift.sql <<SQL
INSERT OVERWRITE DIRECTORY 'file:$work/extra' USING PARQUET
  SELECT member_id, film_id, pos, why, build_id, generation, valid_until, 1 AS unexpected FROM demo.rec_detail;
INSERT OVERWRITE DIRECTORY 'file:$work/changed' USING PARQUET
  SELECT member_id, film_id, pos, 'other' AS why, build_id, generation, valid_until FROM demo.rec_detail;
SQL
local_spark spark-sql -f drift.sql
folder=$(find deliveries/hive/demo/rec_detail -type d -name data -print -quit)
sed 's/"action":"commit"/"action":"preview"/' request.json > input.json
deny_preview() {
  if local_spark spark-submit --class org.readyrec.batch.SparkHive "$work/worker.jar" "$work/input.json" "$work/tampered.json" > /dev/null; then
    echo "篡改后仍可读取分区 $1" >&2
    exit 1
  fi
  grep -Fq "SparkHive.$2" spark.log || { tail -45 spark.log; exit 1; }
  test ! -e tampered.json
  echo "Spark Hive $1 rejected"
}
mv "$folder" original
mv extra "$folder"
deny_preview extra-column physical
mv "$folder" extra
mv changed "$folder"
deny_preview changed-value compare
mv "$folder" changed
ln -s "$work/original" "$folder"
deny_preview redirected directory
unlink "$folder"
mv original "$folder"
file=$(find "$folder" -name 'part-*.parquet' -print -quit)
cp "$file" "$folder/part-foreign.parquet"
deny_preview extra-part physical
echo READYREC_SPARK_HIVE_OK

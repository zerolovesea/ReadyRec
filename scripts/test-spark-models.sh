#!/usr/bin/env bash
# Exercise every Studio model with synthetic inputs, without a live cluster.
set -euo pipefail
cd "$(dirname "$0")/.."
spark=${SPARK_HOME:-/usr/local/spark}
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/classes" "$work/conf"
export SPARK_LOCAL_IP=127.0.0.1 SPARK_CONF_DIR="$work/conf"
unset HADOOP_CONF_DIR YARN_CONF_DIR SPARK_SUBMIT_OPTS
src=warehouse/spark/src/main/scala/org/readyrec/batch
spec=warehouse/spark/src/test/scala/org/readyrec/batch
java -Xmx1g -cp "$spark/jars/*" scala.tools.nsc.Main -usejavacp -target:jvm-1.8 -d "$work/classes" \
    "$src"/Studio*.scala "$src"/HiveFeature*.scala "$spec"/Studio*Spec.scala "$spec"/CascadeLocalSpec.scala
jar cf "$work/models.jar" -C "$work/classes" .
cd "$work"
for test in StudioRankSpec StudioTreesSpec StudioIsolationSpec StudioSelectionSpec CascadeLocalSpec; do
    mkdir "$test"
    "$spark/bin/spark-submit" --master 'local[2]' --driver-memory 1g --conf spark.ui.enabled=false \
        --conf spark.hadoop.fs.defaultFS=file:/// --conf spark.sql.shuffle.partitions=4 \
        --class "org.readyrec.batch.$test" "$work/models.jar" "$work/$test"
done

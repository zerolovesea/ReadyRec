#!/usr/bin/env bash
# Use the PySpark and Py4J libraries bundled with the installed Spark distribution.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
export SPARK_CONF_DIR="$work" SPARK_LOCAL_IP=127.0.0.1 RR_TEST_GRAPH_HIVE_LOCAL=1
unset HADOOP_CONF_DIR YARN_CONF_DIR SPARK_SUBMIT_OPTS
export PYTHONDONTWRITEBYTECODE=1
if [[ -z ${PYSPARK_DRIVER_PYTHON:-} ]] && command -v python3.12 >/dev/null; then
    export PYSPARK_DRIVER_PYTHON=python3.12
fi
"${SPARK_HOME:-/usr/local/spark}/bin/spark-submit" --master 'local[2]' \
    --conf spark.ui.enabled=false --conf "spark.local.dir=$work" scripts/test_verify_graph_hive.py

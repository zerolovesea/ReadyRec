#!/usr/bin/env bash
# 用部署环境提供的 Scala 编译器和 Spark 依赖构建同一个薄 JAR。
set -euo pipefail
cd "$(dirname "$0")/.."
spark="${SPARK_HOME:-/usr/local/spark}"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/classes"
java -Xmx1g -cp "$spark/jars/*" scala.tools.nsc.Main -usejavacp -target:jvm-1.8 -d "$work/classes" warehouse/spark/src/main/scala/org/readyrec/batch/*.scala
cp docs/reference/examples/course_home/{batch,recall}.sql "$work/classes/"
jar cf "${1:?output JAR required}" -C "$work/classes" .

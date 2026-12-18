#!/usr/bin/env bash
# 交付权限与提交权限独立配置。仅运行固定的版本化 HDFS 接收程序。
set -euo pipefail
umask 077
: "${RR_HDFS_TARGET:?}" "${SPARK_HOME:?}" "${HADOOP_CONF_DIR:?}"
here=$(cd "$(dirname "$0")" && pwd)
exec "$JAVA_HOME/bin/java" -Xmx384m -cp "$here/classes:$HADOOP_CONF_DIR:$SPARK_HOME/jars/*" \
    org.readyrec.gateway.Delivery "$@"

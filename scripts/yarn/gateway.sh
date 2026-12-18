#!/usr/bin/env bash
# 只有协议 JSON 可写到 stdout。私有诊断不会返回控制器。
set -euo pipefail
umask 077
: "${RR_SPARK_CONFIG:?}" "${SPARK_HOME:?}" "${HADOOP_CONF_DIR:?}"
here=$(cd "$(dirname "$0")" && pwd)
exec "$JAVA_HOME/bin/java" -Xmx384m -cp "$here/classes:$HADOOP_CONF_DIR:$SPARK_HOME/jars/*" \
    org.readyrec.gateway.Gateway "$@" 2>>"$(dirname "$RR_SPARK_CONFIG")/gateway.log"

#!/bin/bash
# Personal Studio. This connector is limited to the registered MovieLens replay profile.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
source .rr-private/cluster.env
source .rr-private/hive.env
[[ $RR_QUEUE == default && -n $RR_HIVE_DATABASE && -n $RR_HIVE_PREFIX && -s .rr-private/ml-100k.zip ]]
[[ ! -e .rr-private/studio-gateway.json ]] || { echo "已存在集群通道，请先核对原会话。"; exit 1; }
export RR_SSH RR_QUEUE RR_ENV RR_JAVA_HOME RR_HIVE_DATABASE RR_HIVE_PREFIX
export RR_SPARK_HIVE=1 RR_SPARK_VARIANT=default RR_STUDIO=1
echo "准备公开样本和独立 Hive 外部表，请保持终端打开。自动断开不会删除已启动工作区的结果。"
exec bash scripts/check_spark_cluster.sh .rr-private/ml-100k.zip --interactive

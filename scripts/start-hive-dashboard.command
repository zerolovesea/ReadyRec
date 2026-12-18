#!/bin/bash
# 复用本机私有连接配置，创建独立的公开样本工作区，不改动已运行的服务。
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
source .rr-private/cluster.env
source .rr-private/hive.env
: "${RR_HIVE_DATABASE:?请指定已授权的测试库}" "${RR_HIVE_PREFIX:?请指定已授权的表前缀}"
export RR_HIVE_DATABASE RR_HIVE_PREFIX
[[ $RR_QUEUE == default && -s .rr-private/ml-100k.zip ]]
printf '正在启动 MovieLens 工作区，使用授权测试库和两张临时外部表。\n'
printf '请保持终端打开。按 c 回车复制令牌，按 p 回车复制样本查询键。\n'
printf '请在 55 分钟内结束回放。任务结束并核对回执后按 q 回车，看到 HIVE_CLEAN 和 READYREC_CLEAN 后再关窗口。\n'
[[ -x web/node_modules/.bin/vite ]] || (cd web && npm ci --no-fund --no-audit)
export RR_SPARK_HIVE=1 RR_SPARK_VARIANT=default RR_OPEN_BROWSER=1
exec bash scripts/check_spark_cluster.sh .rr-private/ml-100k.zip --interactive

#!/usr/bin/env bash
# 仅供隔离回放脚本 source。签收目标与本次随机工作目录一一绑定。
set -euo pipefail
umask 077
[[ $RUN =~ ^[a-f0-9]{24}$ && $(cat OWNER) == "$RUN" && $RR_SPARK_CONFIG == "$PWD/site.json" ]]
export RR_SUBJECT_EXPORT=true RR_SINKS="$PWD/sinks.yaml"
export RR_SINK_REPLAY_FILE="$PWD/receiver.json" RR_HDFS_TARGET="readyrec-$RUN/deliveries"
python3 - <<'PY'
import json
import os
from pathlib import Path

root = Path.cwd()
grant = json.loads((root / "root/grant.json").read_bytes())
if grant["purpose"] != "public_replay" or json.loads((root/"site.json").read_bytes())["worker_root"] != "readyrec-" + os.environ["RUN"]:
    raise ValueError("expected isolated replay")
cfg = {"hdfs_uri": os.environ["RR_HDFS_TARGET"], "gateway": str(root / "scripts/yarn/deliver.sh")}
(root / "receiver.json").write_text(json.dumps(cfg))
PY
cat > "$RR_SINKS" <<'YAML'
sinks:
  replay:
    driver: hdfs
    connection_ref: replay
    modes: [append]
    by: [subject]
    scenes: [home]
    max_k: 20
YAML

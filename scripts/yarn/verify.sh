#!/usr/bin/env bash
# 仅对已通过独立 Go 逐元组校验的公开样本执行合成审核，不暴露真实接收端。
set -euo pipefail
umask 077
[[ $RUN =~ ^[a-f0-9]{24}$ && $(cat OWNER) == "$RUN" && $RR_SPARK_CONFIG == "$PWD/site.json" ]]
export RR_MOVIELENS_WORK="$PWD/root"
mkdir -p internal/warehouse
(
    cd internal/warehouse
    ../../oracle -test.v -test.run '^TestMovieLens(Replay|Baseline|Quality)$'
)
source scripts/yarn/receiver.sh
args=(-config "$RR_SPARK_CONFIG" -data ledger)
predict="rr_${RUN}_predict"
# 主体只经标准输入传递，预览明细不出受信工作目录。
awk -F, 'NR==2 {print $1; exit}' root/subjects.csv | \
    ./readyrec spark preview "${args[@]}" -attempt "$predict" -top-k 3 | \
    python3 -c 'import json, sys; rows = json.load(sys.stdin)["items"]; sys.exit([v["rank"] for v in rows] != [1, 2, 3])'
if printf '%s\n' unknown | ./readyrec spark preview "${args[@]}" -attempt "$predict" -top-k 3 >/dev/null 2>&1; then exit 1; fi
echo PREVIEW_OK
command=(./readyrec handoff "${args[@]}" -attempt "$predict" -generation 1 -sink replay -date 1998-04-23)
if [[ ! -f ledger/spark-live.json ]]; then
    if "${command[@]}" >/dev/null 2>&1; then exit 1; fi
    echo RELEASE_GATE_OK
fi
./readyrec spark publish "${args[@]}" -attempt "$predict" -reviewer replay_publisher > publication.json
echo PUBLISHED
"${command[@]}" > committed.json
"${command[@]}" > reconciled.json
cmp committed.json reconciled.json
python3 - <<'PY'
import json
from pathlib import Path

v = json.loads(Path("reconciled.json").read_bytes())
if (v["generation"], v["keys"], v["empty"], v["row_count"]) != (1, 943, 0, 18828) or not v["receipt"].startswith("hdfs-"):
    raise ValueError("unexpected receipt")
print("HDFS_RECEIPT_OK", v["keys"], v["row_count"], v["receipt"])
PY
./readyrec spark revoke "${args[@]}" -attempt "rr_${RUN}_fit" -reviewer replay_reviewer > revocation.json
if "${command[@]}" >/dev/null 2>&1; then exit 1; fi
echo REVOCATION_OK
delivery=$(python3 -c 'import json; print(json.load(open("committed.json"))["delivery_id"])')
./readyrec handoff "${args[@]}" -lookup "$delivery" > receipt-only.json
python3 - <<'PYTHON'
import json
from pathlib import Path
answer = json.loads(Path("receipt-only.json").read_bytes())
if not answer.pop("reconciliation_only") or answer != json.loads(Path("committed.json").read_bytes()):
    raise ValueError("receipt must be immutable after revocation")
print("RECEIPT_ONLY_OK")
PYTHON

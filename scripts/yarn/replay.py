"""专用回归工具。仅在独占的 MovieLens 测试目录内生成、执行和复核生产协议。"""

import hashlib
import json
import os
import re
import subprocess
import sys
import time
from datetime import datetime, timedelta, timezone
from pathlib import Path

HERE = Path.cwd()
ROOT = HERE / "root"
CONFIG = HERE / "site.json"
CUTOFF = "1998-04-23T00:00:00Z"
OWNERS = {"prepare": "dataset", "fit": "model", "predict": "build"}


def read(path):
    return json.loads(path.read_bytes())


def save(path, obj):
    data = json.dumps(obj, separators=(",", ":"), sort_keys=True).encode()
    if not path.exists():
        with path.open("xb") as dest:
            dest.write(data)
    if path.read_bytes() != data:
        raise ValueError("frozen content differs")


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def initialize(run):
    files = read(ROOT / "input.json")
    subjects = files["subjects"]["rows"]
    events = files["interactions"]["rows"]
    capacity = os.environ.get("RR_SPARK_VARIANT") == "capacity"
    if capacity:
        if (
            subjects != 50000
            or events not in (100000, 1000000, 1800000)
            or files["catalog"]["rows"] != 3000
        ):
            raise ValueError("unexpected capacity projection")
    elif subjects != 943 or events != 100000:
        raise ValueError("expected MovieLens sample")
    until = (datetime.now(timezone.utc) + timedelta(hours=3)).strftime(
        "%Y-%m-%dT%H:%M:%SZ"
    )
    if CONFIG.exists():
        until = read(CONFIG)["valid_until"]
    save(
        CONFIG,
        {
            "root": str(ROOT),
            "worker_root": "readyrec-" + run,
            "jar": str(HERE / "worker.jar"),
            "queue": os.environ["RR_QUEUE"],
            "spark_submit": str(HERE / "scripts/yarn/submit.sh"),
            "gateway": str(HERE / "scripts/yarn/gateway.sh"),
            "grant_ref": "grant.json",
            "feature_ref": "feature.json",
            "full_scope_ref": "scope.json",
            "valid_until": until,
        },
    )
    save(
        ROOT / "grant.json",
        {"domain": "course", "purpose": "public_replay", "valid_until": until},
    )
    save(
        ROOT / "scope.json",
        {"subjects_digest": digest(ROOT / "subjects.csv"), "rows": subjects},
    )
    task = read(HERE / "docs/reference/examples/course_home/warehouse-task.json")
    save(ROOT / "feature.json", task["features"])
    save(
        ROOT / "budget.json",
        {
            "max_rows": events,
            "max_buckets": 4,
            "max_popular_pairs": 4000000 if capacity else 2000000,
        },
    )
    save(
        ROOT / "plan.json",
        {
            "template": "course_home_v1",
            "training_cutoff": CUTOFF,
            "domain": "course",
            "as_of": CUTOFF,
            "feature_ref": "feature.json",
            "scope_ref": "scope.json",
            "grant_ref": "grant.json",
        },
    )


def recipe(stage, run):
    spec = {
        "phase": stage,
        "owner_id": OWNERS[stage] + "_" + run,
        "attempt_id": "rr_" + run + "_" + stage,
        "output_ref": "out_" + stage,
        "plan_ref": "plan.json",
        "budget_ref": "budget.json",
        "bucket_count": 4,
    }
    if stage == "prepare":
        spec["input_ref"] = "input.json"
    else:
        spec["dataset_attempt"] = "rr_" + run + "_prepare"
    if stage == "predict":
        spec["model_attempt"] = "rr_" + run + "_fit"
    return spec


def call(op, *args, allow_error=False):
    proc = subprocess.run(
        ["./readyrec", "spark", op, "-config", str(CONFIG), "-data", "ledger", *args],
        capture_output=True,
        timeout=240,
    )
    if proc.returncode and not allow_error:
        raise RuntimeError(f"{op} failed, reconcile the original attempt")
    return proc.returncode, json.loads(proc.stdout or b"{}")


def execute(stage, run):
    spec = recipe(stage, run)
    attempt = spec["attempt_id"]
    path = HERE / f"recipe_{stage}.json"
    save(path, spec)
    compile_args = ("plan", "-recipe", str(path))
    # 审核身份及测试授权只存在本次独立工作区，先证明缺少审批无法编译。
    if stage == "predict" and not (HERE / "reviewed").exists():
        code, state = call(*compile_args, allow_error=True)
        if not code or state or (ROOT / attempt).exists():
            raise RuntimeError("unapproved model accepted")
        print("APPROVAL_GATE_OK", flush=True)
        call(
            "approve", "-attempt", spec["model_attempt"], "-reviewer", "replay_reviewer"
        )
        (HERE / "reviewed").touch(exist_ok=False)
    _, job = call(*compile_args)
    envelope = ROOT / f"job_{stage}.json"
    save(envelope, job)
    args = ["-job", str(envelope)]
    code, state = call("submit", *args, allow_error=True)
    if not state.get("attempt_id") == attempt:
        raise RuntimeError(f"rejected before registration: {stage}")
    start = time.monotonic()
    previous = None
    while True:
        status = state.get("state")
        if previous != status:
            print(stage, state.get("remote_id"), status, flush=True)
            previous = status
        if status == "succeeded" and not code:
            break
        if status in ("failed", "cancelled") or time.monotonic() - start > 900:
            raise RuntimeError(f"check {stage} remote state")
        time.sleep(5)
        code, state = call("poll", "-attempt", attempt, allow_error=True)
    call("result", "-attempt", attempt)
    call("seal", "-attempts", attempt)
    print(
        "SEALED",
        stage,
        read(ROOT / job["output_ref"] / "result.json")["counts"],
        flush=True,
    )


if __name__ == "__main__":
    os.umask(0o077)
    run = (HERE / "OWNER").read_text()
    if not re.fullmatch("[a-f0-9]{24}", run) or os.environ["RR_SPARK_CONFIG"] != str(
        CONFIG
    ):
        raise ValueError("expected isolated replay root")
    initialize(run)
    for stage in sys.argv[1:]:
        execute(stage, run)

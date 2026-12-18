#!/usr/bin/env python3
"""本机复核两种非默认课程策略、策略封存及十三类 Parquet 明细。

python3 scripts/check_spark_strategies.py /path/to/ml-100k.zip
使用与 check_spark_http.py 相同的隔离环境。计算使用真实本地 JVM，模拟网关与交付目标。
"""

import argparse
import csv
import json
import os
import secrets
import subprocess
import sys
import tempfile
from pathlib import Path

from check_spark_http import Dashboard, register_sink
from check_spark_local import setup

CASES = {
    "item_cf": dict(
        algorithm="item_cf",
        top_k=7,
        max_sessions=2,
        max_items=6,
        max_per_group=2,
        pool_size=11,
        cf_limit=17,
        content_limit=0,
        fallback_limit=19,
    ),
    "hybrid": dict(
        algorithm="hybrid",
        top_k=9,
        max_sessions=3,
        max_items=8,
        max_per_group=3,
        pool_size=13,
        cf_limit=23,
        content_limit=16,
        fallback_limit=22,
    ),
}
REPO = Path(__file__).resolve().parents[1]


def reject(api: Dashboard, path: str, payload: dict) -> None:
    """不允许用不同 K 复用已审批的模型或指定其他交付范围。"""
    try:
        api.call(path, payload, key=None if path == "previews" else "mismatch")
    except RuntimeError as error:
        if error.args[1] == 422:
            return
        raise
    raise RuntimeError("inconsistent strategy accepted")


def check(api: Dashboard, strategy: dict) -> None:
    call = api.call
    selected = strategy["algorithm"]
    k = strategy["top_k"]
    profile = call("workspace")["spark"]
    prepare = profile["prepare"]
    cutoff = prepare["source"]["as_of"]
    data = api.wait("dataset", call("datasets", prepare, key="prepare"))
    plan = profile["plan"]
    plan["dataset_id"] = data["dataset_id"]
    for key in ("max_sessions", "max_items"):
        plan["history"][key] = strategy[key]
    home = plan["scenes"]["home"]
    for key in ("pool_size", "max_per_group", "fallback_limit"):
        home[key] = strategy[key]
    if selected == "item_cf":
        home["recall"] = home["recall"][:1]
    home["recall_limits"] = [strategy["cf_limit"]]
    if strategy["content_limit"]:
        home["recall_limits"].append(strategy["content_limit"])
    request = {
        "plan": plan,
        "kind": "production",
        "evaluation_k": k,
        "training_cutoff": cutoff,
    }
    model = api.wait("model", call("models", request, key="fit"))
    assert model["strategy"] == strategy
    api.stop()
    api.start()
    assert call("models", request, key="fit") == model
    approval = call(
        "models/" + model["model_id"] + "/approval",
        {"action": "approve", "expected_generation": 0, "digest": model["digest"]},
        "PUT",
    )
    assert approval["approval"] == "approved"
    request = {
        "dataset_id": data["dataset_id"],
        "model_id": model["model_id"],
        "scenes": ["home"],
        "top_k": k,
        "as_of": cutoff,
    }
    reject(api, "predictions", dict(request, top_k=k + 1))
    build = api.wait("build", call("predictions", request, key="predict"))
    assert build["strategy"] == strategy
    build_id = build["build_id"]
    with (api.work / "root" / "subjects.csv").open() as source:
        subject = next(csv.DictReader(source))["user_id"]
    request = {"subject_id": subject, "build_id": build_id, "scene": "home", "top_k": k}
    reject(api, "previews", dict(request, top_k=k + 1))
    assert 0 < len(call("previews", request)["items"]) <= k
    live = call(
        "live",
        {
            "action": "publish",
            "build_id": build_id,
            "confirmed_catalog_digest": build["catalog_digest"],
            "expected_generation": 1,
        },
        "PUT",
    )
    assert live["enabled"] and live["generation"] == 2
    request = {
        "mode": "append",
        "by": "subject",
        "build_id": build_id,
        "expected_generation": 2,
        "sink_id": profile["sink_id"],
        "scene": "home",
        "top_k": k,
        "business_date": profile["business_date"],
    }
    reject(api, "deliveries", dict(request, top_k=k + 1))
    intent = api.wait("delivery", call("deliveries", request, key="ship"), "unknown")
    api.stop(crash=True)
    api.start()
    out = api.wait("delivery", intent, "committed")
    assert (
        out["spec"]["top_k"] == k and out["row_count"] == build["coverage"][0]["rows"]
    )
    assert (api.work / "actions").read_text().splitlines().count("commit") == 1
    env = dict(
        os.environ,
        RR_MOVIELENS_WORK=str(api.work / "root"),
        RR_MOVIELENS_DASHBOARD="1",
        RR_SPARK_VARIANT="",
        RR_MOVIE_STRATEGY=json.dumps(strategy),
    )
    subprocess.run(
        [
            "go",
            "test",
            "-v",
            "-count=1",
            "./internal/warehouse",
            "-run",
            "^TestStrategyReplay$",
        ],
        env=env,
        cwd=REPO,
        check=True,
    )
    print("SPARK_STRATEGY_OK", selected, "K", k, "rows", out["row_count"], flush=True)


def run(work: Path, archive: Path, strategy: dict) -> None:
    env = setup(work, archive, "readyrec")
    register_sink(work, env)
    env["RR_ADMIN_TOKEN"] = secrets.token_hex(32)
    subprocess.run(
        [sys.executable, str(REPO / "scripts/yarn/dashboard.py")],
        cwd=work,
        env=env,
        check=True,
    )
    api = Dashboard(work, env)
    try:
        api.start()
        check(api, strategy)
    finally:
        api.stop()


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("assertions required")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=Path)
    parser.add_argument("--only", choices=CASES)
    args = parser.parse_args()
    os.umask(0o077)
    for name in CASES:
        if args.only and name != args.only:
            continue
        with tempfile.TemporaryDirectory() as directory:
            run(Path(directory).resolve(), args.archive.resolve(), CASES[name])

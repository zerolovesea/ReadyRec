#!/usr/bin/env python3
"""在一次性本机 Spark 环境核验定时刷新。需要已获准使用的 MovieLens 100K 压缩包。"""

import argparse
import json
import os
import secrets
import subprocess
import sys
import tempfile
from pathlib import Path

from check_spark_http import Dashboard, setup


def run(work: Path, archive: Path, custom: bool) -> None:
    repo = Path(__file__).resolve().parents[1]
    env = setup(work, archive, "readyrec")
    env["RR_ADMIN_TOKEN"] = secrets.token_hex(32)
    subprocess.run(
        ["go", "build", "-o", str(work / "refresh"), "./cmd/readyrec-spark-refresh"],
        cwd=repo,
        check=True,
    )
    subprocess.run(
        [sys.executable, str(repo / "scripts/yarn/dashboard.py")],
        cwd=work,
        env=env,
        check=True,
    )
    api = Dashboard(work, env)
    args = []
    if custom:
        template = work / "docs/reference/examples/course_home/warehouse-task.json"
        task = json.loads(template.read_bytes())
        profile = json.loads((work / "profile.json").read_bytes())
        task.update(profile["prepare"])
        task.update(name="course_home", top_k=3, model_plan=profile["plan"])
        task["output"].update(
            business_date="1998-04-23", sink_id="replay", mode="append"
        )
        task["model_plan"]["history"]["max_sessions"] = 2
        scene = task["model_plan"]["scenes"]["home"]
        scene.update(
            recall=scene["recall"][:1],
            recall_limits=[7],
            fallback_limit=7,
            max_per_group=3,
            pool_size=10,
        )
        (work / "task.json").write_text(json.dumps(task))
        args = ["-task", "task.json"]

    def refresh() -> dict:
        result = subprocess.run(
            [
                "./refresh",
                "-addr",
                api.address,
                "-spark-config",
                "site.json",
                "-spark-profile",
                "profile.json",
                "-day",
                "1998-04-23",
                "-timeout",
                "10m",
                *args,
            ],
            cwd=work,
            env=env,
            stdout=subprocess.PIPE,
            text=True,
            check=True,
            timeout=630,
        )
        return json.loads(result.stdout)

    try:
        api.start()
        pending = refresh()
        assert pending["status"] == "awaiting_approval" and "build_id" not in pending
        assert refresh() == pending
        state = api.call("workspace")
        assert len(state["recent_jobs"]) == 2 and state["live"]["generation"] == 0
        assert state["publishable_id"] is None and not state["recent_deliveries"]
        print("SPARK_REFRESH_WAITING_APPROVAL same dataset and model", flush=True)
        # 只有本测试对自己创建的临时控制库执行一次模拟人工审批。
        path = "models/" + pending["model_id"]
        model = api.call(path)
        assert (
            model["approval"] == "pending"
            and model["dataset_id"] == pending["dataset_id"]
        )
        if custom:
            assert model["strategy"] == {
                "algorithm": "item_cf",
                "top_k": 3,
                "cf_limit": 7,
                "content_limit": 0,
                "fallback_limit": 7,
                "pool_size": 10,
                "max_sessions": 2,
                "max_items": 20,
                "max_per_group": 3,
            }
        api.call(
            path + "/approval",
            {"action": "approve", "digest": model["digest"], "expected_generation": 0},
            "PUT",
        )
        api.stop()
        api.start()
        built = refresh()
        assert built["stage"] == "predict" and built["status"] == "ready"
        assert built["model_id"] == pending["model_id"]
        assert built["dataset_id"] == pending["dataset_id"]
        build = api.call("builds/" + built["build_id"])
        assert build["strategy"] == model["strategy"]
        assert (
            built["processed"] == 943 and built["rows"] == build["coverage"][0]["rows"]
        )
        if custom:
            assert 0 < built["rows"] <= 943 * 3
        else:
            assert built["rows"] == 18828
        assert refresh() == built
        state = api.call("workspace")
        assert state["publishable_id"] == built["build_id"]
        assert len(state["recent_jobs"]) == 3 and state["live"]["generation"] == 1
        assert state["live"]["active_id"] is None and not state["recent_deliveries"]
        print(
            f"SPARK_REFRESH_OK {model['strategy']['algorithm']}, 943 subjects, {built['rows']} rows, 3 jobs, no publication or delivery"
        )
    finally:
        api.stop()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=Path)
    parser.add_argument(
        "--task", action="store_true", help="验证非默认 ItemCF 课程配方和 K=3"
    )
    args = parser.parse_args()
    if not __debug__:
        parser.error("assertions required")
    os.umask(0o077)
    with tempfile.TemporaryDirectory() as directory:
        run(Path(directory).resolve(), args.archive.resolve(), args.task)

#!/usr/bin/env python3
"""用真实本机 Spark 演练 v2 HTTP 发布重启、回执丢失和撤销。

在接受 MovieLens 100K 研究条款的开发环境执行
python3 scripts/check_spark_http.py /path/to/ml-100k.zip

需要 Go、JDK 和 SPARK_HOME（默认 /usr/local/spark）。只监听回环地址。
YARN 按标签查找的接口由本机脚本模拟。HDFS 命令替身复制真实的 Parquet
版本后故意丢失回执。控制进程强制退出，重启只能 Lookup，不能再发第二次。
"""

import argparse
import csv
import http.client
import json
import os
import secrets
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from check_spark_local import setup


def register_sink(work: Path, env: dict) -> None:
    """只允许本次工作目录，记录实际提交次数。"""
    gateway = work / "local_sink.sh"
    gateway.write_text(r"""#!/bin/sh
set -eu
remote="$(dirname "$0")/store"
test "$2" = "$RR_HDFS_TARGET"
echo "$1" >> "$(dirname "$0")/actions"
case "$1" in
commit)
  test ! -d "$remote"
  cp -R "$4/versions" "$remote"
  exit 1
  ;;
lookup)
  cp -R "$remote" "$4/versions"
  printf 'hdfs-%s\n' "$(cat "$remote/$3/_SUCCESS")"
  ;;
*) exit 1 ;;
esac
""")
    gateway.chmod(0o700)
    sink = work / "sinks.yaml"
    sink.write_text("""sinks:
  replay:
    driver: hdfs
    connection_ref: localmock
    modes: [append]
    by: [subject]
    scenes: [home]
    max_k: 20
""")
    target = "readyrec-" + (work / "OWNER").read_text() + "/deliveries"
    credentials = work / "credentials.json"
    credentials.write_text(json.dumps({"hdfs_uri": target, "gateway": str(gateway)}))
    env.update(
        RR_HDFS_TARGET=target,
        RR_SINKS=str(sink),
        RR_SINK_LOCALMOCK_FILE=str(credentials),
        RR_SUBJECT_EXPORT="true",
    )


class Dashboard:
    """在同一控制库重启管理端。仅通过公开 HTTP 接口访问业务状态。"""

    def __init__(self, work: Path, env: dict) -> None:
        self.env, self.work = env, work
        self.proc = None

    def start(self) -> None:
        self.proc = subprocess.Popen(
            [
                "./readyrec",
                "serve",
                "-data",
                "ledger",
                "-protocol",
                "2",
                "-spark-config",
                "site.json",
                "-spark-profile",
                "profile.json",
                "-addr",
                "127.0.0.1:0",
            ],
            cwd=self.work,
            env=self.env,
            stderr=subprocess.PIPE,
            text=True,
        )
        message = json.loads(self.proc.stderr.readline())
        self.address = message["address"]

    def stop(self, crash: bool = False) -> None:
        if self.proc and self.proc.poll() is None:
            if crash:
                self.proc.kill()
            else:
                self.proc.terminate()
            try:
                self.proc.wait(timeout=25)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()
        if self.proc:
            self.proc.stderr.close()
            self.proc = None

    def call(
        self,
        path: str,
        body: dict | None = None,
        method: str | None = None,
        key: str | None = None,
    ) -> dict:
        headers = {"Authorization": "Bearer " + self.env["RR_ADMIN_TOKEN"]}
        if body is not None:
            headers["Content-Type"] = "application/json"
        if key:
            headers["Idempotency-Key"] = key
        client = http.client.HTTPConnection(self.address, timeout=60)
        try:
            client.request(
                method or ("GET" if body is None else "POST"),
                "/v2/" + path,
                None if body is None else json.dumps(body),
                headers,
            )
            response = client.getresponse()
            result = json.loads(response.read())
            if response.status >= 300:
                raise RuntimeError(
                    path.partition("/")[0], response.status, result.get("code")
                )
            return result
        finally:
            client.close()

    def wait(self, kind: str, state: dict, wanted: str = "ready") -> dict:
        path = (
            ("deliveries" if kind == "delivery" else kind + "s")
            + "/"
            + state[kind + "_id"]
        )
        timeout = time.monotonic() + 240
        while time.monotonic() < timeout:
            if state["status"] == wanted:
                print(kind, wanted, flush=True)
                return state
            if state["status"] in ("failed", "cancelled", "invalidated", "committed"):
                raise RuntimeError(kind, state["status"])
            time.sleep(0.4)
            state = self.call(path)
        raise TimeoutError(kind, wanted)


def replay(api: Dashboard) -> None:
    call = api.call
    spark = call("workspace")["spark"]
    prepare = spark["prepare"]
    dataset = call("datasets", prepare, key="dataset")
    assert (
        dataset["dataset_id"] == call("datasets", prepare, key="dataset")["dataset_id"]
    )
    dataset = api.wait("dataset", dataset)
    assert dataset["counts"]["targets"] == 943
    plan = spark["plan"]
    plan["dataset_id"] = dataset["dataset_id"]
    cutoff = prepare["source"]["as_of"]
    spec = {
        "plan": plan,
        "kind": "production",
        "evaluation_k": 20,
        "training_cutoff": cutoff,
    }
    model = api.wait("model", call("models", spec, key="model"))
    approval_path = "models/" + model["model_id"] + "/approval"
    digest = model["digest"]
    approval = call(
        approval_path,
        {"action": "approve", "expected_generation": 0, "digest": digest},
        "PUT",
    )
    assert approval["approval"] == "approved"
    spec = {
        "dataset_id": dataset["dataset_id"],
        "model_id": model["model_id"],
        "scenes": ["home"],
        "top_k": 20,
        "as_of": cutoff,
    }
    build = api.wait("build", call("predictions", spec, key="build"))
    build_id = build["build_id"]
    assert call("workspace")["publishable_id"] == build_id
    with (api.work / "root" / "subjects.csv").open() as source:
        subject = next(csv.DictReader(source))["user_id"]
    preview = call(
        "previews",
        {"subject_id": subject, "build_id": build_id, "scene": "home", "top_k": 3},
    )
    assert len(preview["items"]) == 3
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
    api.stop()
    api.start()
    assert call("workspace")["live"] == live

    spec = {
        "mode": "append",
        "by": "subject",
        "build_id": build_id,
        "expected_generation": 2,
        "sink_id": spark["sink_id"],
        "scene": "home",
        "top_k": 20,
        "business_date": spark["business_date"],
    }
    intent = api.wait("delivery", call("deliveries", spec, key="ship"), "unknown")
    api.stop(crash=True)
    api.start()
    out = api.wait("delivery", intent, "committed")
    assert out["digest"] == intent["digest"] and out["receipt"]
    assert (
        out["row_count"] == intent["row_count"] == build["coverage"][0]["rows"] == 18828
    )
    actions = (api.work / "actions").read_text().splitlines()
    assert actions.count("commit") == 1 and actions.count("lookup") >= 1
    for generation, action in enumerate(["disable", "resume"], start=2):
        live = call(
            "live", {"action": action, "expected_generation": generation}, "PUT"
        )
        assert live["enabled"] == (action == "resume")
    model = call(
        approval_path,
        {"action": "revoke", "expected_generation": 4, "digest": digest},
        "PUT",
    )
    assert model["approval"] == "revoked" and not call("workspace")["live"]["enabled"]
    invalidated = call("deliveries/" + out["delivery_id"])
    assert (
        invalidated["status"] == "invalidated"
        and invalidated["receipt"] == out["receipt"]
    )
    print(
        "SPARK_HTTP_FLOW_OK 943 subjects, 18828 rows, one commit, receipt recovered, model revoked"
    )


def browser_replay(api: Dashboard, repo: Path) -> None:
    """复用正式浏览器回放。接收方首次提交后丢失回执，页面须恢复为已签收。"""
    with (api.work / "root" / "subjects.csv").open() as source:
        subject = next(csv.DictReader(source))["user_id"]
    env = os.environ.copy()
    env.update(RR_BROWSER_TOKEN=api.env["RR_ADMIN_TOKEN"], RR_PREVIEW_KEY=subject)
    subprocess.run(
        ["node", "web/spark-browser.mjs", "http://" + api.address],
        cwd=repo,
        env=env,
        timeout=900,
        check=True,
    )
    actions = (api.work / "actions").read_text().splitlines()
    if actions.count("commit") != 1 or actions.count("lookup") < 1:
        raise RuntimeError("交付次数或回执查证次数异常")
    print("SPARK_BROWSER_RECOVERED")


def run(work: Path, archive: Path, browser: bool = False) -> None:
    repo = Path(__file__).resolve().parents[1]
    variant = os.getenv("RR_SPARK_VARIANT", "default") if browser else "default"
    events = int(os.environ["RR_CAPACITY_ROWS"]) if variant == "capacity" else 0
    env = setup(work, archive, events=events)
    env["RR_SPARK_VARIANT"] = variant
    register_sink(work, env)
    env["RR_ADMIN_TOKEN"] = secrets.token_hex(32)
    subprocess.run(
        [sys.executable, str(repo / "scripts/yarn/dashboard.py")],
        cwd=work,
        env=env,
        check=True,
    )
    api = Dashboard(work, env)
    try:
        api.start()
        if browser:
            browser_replay(api, repo)
        else:
            replay(api)
    finally:
        api.stop()
    if browser:
        tests = "Capacity" if events else "(Replay|Baseline|Quality)"
        subprocess.run(
            [
                "go",
                "test",
                "./internal/warehouse",
                "-count=1",
                "-v",
                "-run",
                "^TestMovieLens" + tests + "$",
            ],
            cwd=repo,
            env=dict(
                os.environ,
                RR_MOVIELENS_WORK=str(work / "root"),
                RR_MOVIELENS_DASHBOARD="1",
            ),
            check=True,
        )


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=Path)
    parser.add_argument(
        "--browser", action="store_true", help="使用已构建的工作台和 Chrome"
    )
    args = parser.parse_args()
    if not __debug__:
        parser.error("assertions required")
    os.umask(0o077)
    with tempfile.TemporaryDirectory() as directory:
        run(Path(directory).resolve(), args.archive.resolve(), args.browser)

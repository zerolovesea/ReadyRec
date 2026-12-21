"""对发行程序运行 HTTP 端到端验证。只读经校验的 MovieLens 本地投影。"""

import csv
import hashlib
import json
import secrets
import subprocess
import sys
import tempfile
import time
from datetime import datetime, timedelta, timezone
from http.client import HTTPConnection
from pathlib import Path


def verify(binary: Path, catalog: Path) -> None:
    """在独立私有工作区推表、物化、构建、发布，再核对全部有序结果。"""
    tokens = {role: secrets.token_hex(32) for role in ("ADMIN", "INGEST", "SERVICE")}
    with (
        tempfile.TemporaryDirectory() as work,
        subprocess.Popen(
            [str(binary.resolve()), "serve", "-data", work, "-addr", "127.0.0.1:0"],
            cwd=work,
            env={f"RR_{role}_TOKEN": token for role, token in tokens.items()},
            stderr=subprocess.PIPE,
            text=True,
        ) as process,
    ):
        try:
            address = json.loads(process.stderr.readline())["address"]
            client = HTTPConnection(address, timeout=10)
            try:
                client.request("GET", "/")
                index = client.getresponse()
                assert index.status == 200 and b"ReadyRec" in index.read()
                with catalog.open(encoding="utf-8", newline="") as f:
                    columns, *rows = csv.reader(f)
                run(client, tokens, columns, rows)
            finally:
                client.close()
        finally:
            process.terminate()
            try:
                process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                raise
        if process.returncode != 0:
            raise RuntimeError("release shutdown failed")


def run(
    client: HTTPConnection,
    tokens: dict[str, str],
    columns: list[str],
    rows: list[list[str]],
) -> None:
    """所有调用均通过公开契约，令牌按角色区分，不记录请求正文。"""

    def call(path: str, data: dict | None = None, role: str = "ADMIN") -> dict:
        method = "GET" if data is None else "PUT" if path == "live" else "POST"
        headers = {"Authorization": "Bearer " + tokens[role]}
        if path in {"tables", "datasets", "builds"}:
            headers["Idempotency-Key"] = "check-" + path
        body = None
        if data is not None:
            body = json.dumps(data)
            headers["Content-Type"] = "application/json"
        client.request(method, "/v1/" + path, body, headers)
        response = client.getresponse()
        result = json.loads(response.read())
        if response.status >= 300:
            raise RuntimeError(path, response.status, result.get("code"))
        return result

    def ready(kind: str, request: dict) -> dict:
        path = kind + "s"
        job = call(path, request)
        deadline = time.monotonic() + 120
        while job["status"] == "running" and time.monotonic() < deadline:
            time.sleep(0.1)
            job = call(path + "/" + job[kind + "_id"])
        if job["status"] != "ready":
            raise RuntimeError(kind, job["status"], job.get("error"))
        return job

    now = datetime.now(timezone.utc).replace(microsecond=0)
    table = call(
        "tables",
        {"columns": columns, "rows": rows, "observed_at": now.isoformat()},
        "INGEST",
    )
    mapping = {
        "item_id": "id",
        "availability": {"all_public": True},
        "features": [
            {"key": "tags", "column": "genres", "kind": "tags", "separator": "|"},
            {"key": "votes", "column": "votes", "kind": "number", "unit": "ratings"},
        ],
    }
    dataset = ready(
        "dataset",
        {
            "mode": "materialize",
            "inputs": [{"name": "movies", "import_id": table["import_id"]}],
            "outputs": {"catalog": {"from": "movies", "mapping": mapping}},
            "observed_at": now.isoformat(),
            "valid_until": (now + timedelta(hours=1)).isoformat(),
        },
    )
    strategy = {
        "recall": [{"feature": "tags"}],
        "rank": [
            {"feature": "votes", "mode": "higher", "min": 0, "max": 600, "weight": 1}
        ],
        "merge": "priority",
        "max_per_group": None,
    }
    b = ready("build", {"dataset_id": dataset["dataset_id"], "strategy": strategy})
    live = call(
        "live",
        {
            "action": "publish",
            "expected_generation": 0,
            "confirmed_catalog_digest": b["report"]["catalog_digest"],
            "build_id": b["build_id"],
        },
    )
    assert live["enabled"] and live["generation"] == 1
    lines = []
    for key, _, _ in rows:
        r = call("recommendations", {"seed_item_id": key, "top_k": 5}, "SERVICE")
        assert r["build_id"] == b["build_id"] and r["generation"] == 1 and r["items"]
        for rank, item in enumerate(r["items"], 1):
            assert item["rank"] == rank and item["reason"] == "SHARED_TAGS"
            lines.append(f"{key}:{rank}:{item['item_id']}")
    digest = hashlib.sha256(",".join(sorted(lines)).encode()).hexdigest()
    assert len(rows) == 1682 and len(lines) == 8402
    assert digest == "3d3bbf04bab3b422b841859c8d74aa61874f7a4e345c27c7ad6a71f815d8b263"
    print("READYREC_HTTP_OK", len(rows), len(lines), digest)


if __name__ == "__main__":
    verify(Path(sys.argv[1]), Path(sys.argv[2]))

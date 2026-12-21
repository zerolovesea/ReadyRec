"""Export a private evidence pack from a signed-off Studio job and its capacity run."""

import argparse
import contextlib
import csv
import datetime
import hashlib
import json
import math
import os
from pathlib import Path
import re
import sqlite3
import statistics
import subprocess

from graph_hive_receipt import bind, exact, require, resource, site_config

ROOT = Path(__file__).resolve().parent.parent
ALGORITHMS = ("popular", "content", "rank_lr")
MEASUREMENTS = (
    "rows",
    "algorithm",
    "round",
    "subjects",
    "empty",
    "short",
    "result_rows",
    "features_ms",
    "fit_ms",
    "predict_ms",
    "total_ms",
    "peak_heap_bytes",
    "peak_execution_memory_bytes",
    "spill_bytes",
    "tasks",
    "retries",
    "mean_task_ms",
    "max_task_ms",
    "shuffle_read_bytes",
    "shuffle_write_bytes",
    "executor_cpu_ms",
)


def summarize(records):
    require(len(records) == 27, "容量未完成")
    groups = {}
    for sample in records:
        for key in MEASUREMENTS:
            x = sample[key]
            require(
                type(x) in (int, float)
                and math.isfinite(x)
                and x >= 0
                and (key == "mean_task_ms" or type(x) is int),
                "缺少有效采样值",
            )
        key = (sample["rows"], sample["algorithm"])
        group = groups.setdefault(key, {})
        require(
            key[0] in (100000, 1000000, 1800000)
            and key[1] in range(3)
            and sample["round"] in (1, 2, 3)
            and sample["round"] not in group
            and sample["result_rows"] >= sample["subjects"] - sample["empty"] > 0
            and sample["empty"] <= sample["short"] <= sample["subjects"]
            and min(sample["total_ms"], sample["tasks"], sample["mean_task_ms"]) > 0,
            "重复、越界或覆盖不完整的容量样本",
        )
        group[sample["round"]] = sample
    result = []
    for (rows, a), group in sorted(groups.items()):
        items = list(group.values())
        require(len(items) == 3, "容量样本不全")
        item = dict(rows=rows, algorithm=ALGORITHMS[a])
        for name in (
            "subjects",
            "empty",
            "short",
            "result_rows",
            "features_ms",
            "fit_ms",
            "predict_ms",
            "total_ms",
        ):
            values = [r[name] for r in items]
            item[name + "_median"] = statistics.median(values)
            item[name + "_min"] = min(values)
            item[name + "_max"] = max(values)
        for name in ("peak_heap_bytes", "peak_execution_memory_bytes", "max_task_ms"):
            item[name] = max(r[name] for r in items)
        for name in ("retries", "spill_bytes", "tasks"):
            item[name] = sum(r[name] for r in items)
        item["max_task_to_mean"] = round(
            max(r["max_task_ms"] / r["mean_task_ms"] for r in items), 2
        )
        result.append(item)
    return result


def observed_attempts(job):
    result = []
    # Only pass identifiers parsed in full, never a free-text log line.
    for line in job["logs"]:
        match = re.fullmatch(
            r"([0-9TZ:-]+) · 已登记 (train|predict|deliver|check|benchmark) · (a_[a-f0-9]{32}) · YARN default",
            line,
        )
        if match:
            result.append(
                dict(job=job["id"], phase=match[2], attempt=match[3], started=match[1])
            )
        match = re.fullmatch(
            r"([0-9TZ:-]+) · 已核实 (train|predict|deliver|check|benchmark) · (application_[0-9]+_[0-9]+)",
            line,
        )
        if match:
            require(
                result
                and result[-1]["phase"] == match[2]
                and match[3] in job["applications"],
                "应用号与运行记录不一致",
            )
            result[-1].update(app=match[3], finished=match[1])
    require(result and all("app" in r for r in result), "存在未经核实的尝试")
    return result


def read_queue(alias, attempts):
    # Report the observed submit -> RUNNING interval, including AM startup.
    # Do not send the rest of the site's driver logs to the client.
    command = ["set -eu", 'cd "$HOME/.readyrec-studio-graphs"']
    for i, run in enumerate(attempts):
        graph = exact(run["job"], r"g_[0-9a-f]{32}")
        path = graph + "/" + run["attempt"] + "/spark.log"
        app = run["app"]
        command.append(
            "awk '/Submitted application " + app + '$/ && !start {start=$1 " " $2} '
            "/Application report for " + app + " .*state: RUNNING/ && start "
            "{print " + str(i) + ", start, $1, $2; exit}' " + path
        )
    data = subprocess.check_output(
        [
            "ssh",
            "-T",
            "-o",
            "BatchMode=yes",
            "-o",
            "StrictHostKeyChecking=yes",
            "-o",
            "ConnectTimeout=20",
            alias,
            "bash -s",
        ],
        text=True,
        input="\n".join(command) + "\n",
        timeout=90,
    )
    for line in data.splitlines():
        if not re.fullmatch(r"\d+(?: \d\d/\d\d/\d\d \d\d:\d\d:\d\d){2}", line):
            continue
        i, a, b, c, d = line.split()
        stamps = [
            datetime.datetime.strptime(v, "%y/%m/%d %H:%M:%S")
            for v in (a + " " + b, c + " " + d)
        ]
        attempts[int(i)]["submit_to_running_seconds"] = int(
            (stamps[1] - stamps[0]).total_seconds()
        )
    require(
        all(r.get("submit_to_running_seconds", -1) >= 0 for r in attempts),
        "缺少站点启动时间",
    )


def statements(job):
    preview = job["receipt"]["sql"]
    source = preview[preview.index(" FROM ") : preview.index(" ORDER BY ")]
    user, item, rank = ["`" + v + "`" for v in job["target"]["columns"][:3]]
    return (
        "-- 仅查询已签收分区。首条为页面返回的原始预览。\n" + preview + ";\n\n"
        "-- 签收总量、主体和发布版本。\n"
        "SELECT COUNT(*) AS result_rows, COUNT(DISTINCT " + user + ") AS subjects,\n"
        "       COUNT(DISTINCT model_id) AS models, COUNT(DISTINCT build_id) AS batches,\n"
        "       MIN(generation) AS first_generation, MAX(generation) AS last_generation\n"
        + source.strip()
        + ";\n\n-- 名次断档或物品重复，预期返回 0。\n"
        "SELECT COUNT(*) AS invalid_subjects FROM (\n  SELECT "
        + user
        + "\n  "
        + source.strip()
        + "\n  GROUP BY "
        + user
        + "\n  HAVING MIN("
        + rank
        + ") <> 1"
        " OR MAX("
        + rank
        + ") <> COUNT(*)\n     OR COUNT(DISTINCT "
        + rank
        + ") <> COUNT(*)"
        " OR COUNT(DISTINCT " + item + ") <> COUNT(*)\n) checked;\n"
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("workspace", "project", "graph", "benchmark", "destination"):
        parser.add_argument(name)
    parser.add_argument(
        "--queue-times",
        action="store_true",
        help="read only application timing from the registered SSH site",
    )
    args = parser.parse_args()
    os.umask(0o077)
    site = site_config(ROOT)
    proof = bind(args.workspace, args.project, args.graph, site)
    db = Path(args.workspace).resolve() / "studio.db"
    with contextlib.closing(
        sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)
    ) as conn:
        conn.execute("PRAGMA trusted_schema=OFF")
        conn.execute("BEGIN")
        job, _ = resource(conn, args.project, "spark_graph", args.graph)
        bench, _ = resource(
            conn, args.project, "spark_graph", exact(args.benchmark, r"g_[a-f0-9]{32}")
        )
        require(
            job["state"] == "delivered"
            and job["phase"] == "check"
            and job["delivery_id"] == proof["values"][-1]
            and job["plan"] == bench["plan"]
            and bench["state"] == "benchmarked"
            and bench["phase"] == "benchmark",
            "交付回查和容量记录必须引用同一次预检",
        )
    rows = bench["benchmarks"]
    summary = summarize(rows)
    attempts = observed_attempts(job) + observed_attempts(bench)
    if args.queue_times:
        read_queue(site["Alias"], attempts)
    info = {
        k: job[k]
        for k in (
            "id",
            "model_digest",
            "output_digest",
            "approved_at",
            "generation",
            "metrics",
            "created_at",
            "updated_at",
        )
    }
    info["plan"] = {
        k: job["plan"][k]
        for k in (
            "digest",
            "signature",
            "input_digest",
            "worker_digest",
            "rows",
            "operators",
            "executors",
            "cores",
            "memory_mb",
        )
    }
    info["algorithm"] = job["plan"]["config"]["algorithm"]
    info["params"] = job["plan"]["config"]["params"]
    info.update(
        queue="default",
        benchmark=bench["id"],
        attempts=attempts,
        summary=summary,
        receipt={k: v for k, v in job["receipt"].items() if k != "rows"},
    )
    dst = Path(args.destination)
    dst.mkdir(exist_ok=False, mode=0o700)
    with (dst / "samples.csv").open("x", newline="", encoding="utf-8") as f:
        csvout = csv.DictWriter(f, fieldnames=MEASUREMENTS, extrasaction="ignore")
        csvout.writeheader()
        for row in rows:
            csvout.writerow(dict(row, algorithm=ALGORITHMS[row["algorithm"]]))
    (dst / "readback.sql").write_text(statements(job), encoding="utf-8")
    (dst / "verification.json").write_text(
        json.dumps(info, indent=2, ensure_ascii=False, allow_nan=False) + "\n",
        encoding="utf-8",
    )
    sums = [
        "%s  %s\n" % (hashlib.sha256(p.read_bytes()).hexdigest(), p.name)
        for p in sorted(dst.iterdir())
    ]
    (dst / "SHA256SUMS").write_text("".join(sums), encoding="ascii")


if __name__ == "__main__":
    main()

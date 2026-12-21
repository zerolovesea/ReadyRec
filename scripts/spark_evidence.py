"""提取验收白名单字段。日志可能含现场错误或临时路径，不原样放入报告。"""

import argparse
import json
import re
from pathlib import Path

SAMPLE = "50d2a982c66986937beb9ffb3aa76efe955bf3d5c6b761f4e3a7cd717c6a3229"
TIERS = {
    100000: (943, 490, 0, 9430, 75387),
    1000000: (50000, 666, 52, 999948, 1500000),
    1800000: (50000, 579, 154, 999845, 1500000),
}
MEASURES = {
    "elapsed_ms",
    "cpu_ms",
    "disk_spilled",
    "driver_end_heap",
    "executor_peak_heap",
    "gc_ms",
    "input_bytes",
    "lost",
    "output_bytes",
    "retries",
    "shuffle_read",
    "shuffle_write",
    "task_peak_execution",
    "tasks",
}


def read_run(path, events):
    """只有接收端回读、独立重算和所有权清理均成功才出具记录。"""
    log = path.read_text()
    small = events == 100000
    reconciled = "READ_ONLY_BROWSER_RECOVERY" in log.splitlines()
    people, cold, short, rows, candidates = TIERS[events]
    checks = ["DASHBOARD_LISTEN", "READYREC_CLEAN", "DASHBOARD_CONFIRMED", "PASS"]
    if small:
        checks.extend(["BROWSER_WITHDRAW_OK", "七次写操作顺序一致，无重复提交"])
    if events == 1800000:
        checks.extend(["CONTROL_RESTARTED", "ORIGINAL_APPLICATION_RECOVERED"])
    if any(log.splitlines().count(s) != 1 for s in checks):
        raise ValueError("missing completion evidence")
    required = ["Replay", "Baseline", "Quality"] if small else ["Capacity"]
    for name in required:
        if log.count("--- PASS: TestMovieLens" + name + " ") != 1:
            raise ValueError("oracle did not pass")
    (receipt,) = re.findall(r"^BROWSER_RECEIPT_OK (hdfs-[a-f0-9]{64})$", log, re.M)
    if f"HDFS_RECEIPT_OK 2 {people} {rows} {receipt}" not in log.splitlines():
        raise ValueError("receipt mismatch")
    (summary,) = re.findall(r" predict map\[([a-z0-9: ]+)\]", log)
    counts = {k: int(v) for k, v in (s.split(":") for s in summary.split())}
    if counts != dict(
        candidates=candidates,
        cold=cold,
        coverage=people,
        empty=0,
        nonempty=people,
        processed=people,
        results=rows,
        short=short,
    ):
        raise ValueError("counts mismatch")
    metrics = {}
    for text in re.findall(r"^SPARK_MEASURE (.+)$", log, re.M):
        entry = json.loads(text)
        name = entry.pop("phase")
        if (
            set(entry) != MEASURES
            or any(type(n) is not int or n < 0 for n in entry.values())
            or name in metrics
        ):
            raise ValueError("metrics mismatch")
        metrics[name] = entry
    if set(metrics) != {"prepare", "fit", "predict"}:
        raise ValueError("incomplete stages")
    result = dict(
        events=events,
        derived=not small,
        buckets=4,
        executor_count=1,
        executor_cores=1 if small else 2,
        executor_heap_mib=1024 if small else 2048,
        strategy="content" if small else "popular",
        top_k=10 if small else 20,
        max_per_group=4 if small else 5,
        counts=counts,
        metrics=metrics,
        hdfs_receipt=receipt,
        generation=2,
        browser_receipt_verified=True,
        independently_recomputed=True,
        subject_withdrawal_checked=small,
        control_restart_checked=events == 1800000,
        isolated_directories_removed=True,
    )
    if small:
        (digest,) = set(
            re.findall(r"targets=943 positive=20074 .*?sha256=([a-f0-9]{64})", log)
        )
        result.update(ordered_result_sha256=digest)
    else:
        (raw,) = re.findall(r"^CONTROL_MEASURE (.+)$", log, re.M)
        values = json.loads(raw)
        allowed = {"gateway_bytes", "elapsed_s", "process_rss"} | {
            f"{phase}_{event}"
            for phase in metrics
            for event in ("submitted", "running", "succeeded")
        }
        if not set(values) <= allowed or any(
            type(v) is not int or v < 0 for v in values.values()
        ):
            raise ValueError("invalid control-plane measurement")
        if reconciled:
            result.update(
                receipt_recovery="read_only",
                controller=None,
                reconciliation_controller=values,
            )
        else:
            result.update(controller=values)
    return result


def read_hive(path):
    """浏览器和独立 SQL 会话必须确认同一分区。报告中不写库名、人员或连接信息。"""
    log = path.read_text()
    rows = log.splitlines()
    for step in [
        "DASHBOARD_LISTEN",
        "准备核对通过 · 943 人",
        "覆盖核对通过 · 943 人 · 17526 行",
        "Hive 回读与 SQL 预览通过 · 17526 行 · 预览 10 行",
        "六次写操作顺序一致，无重复提交",
        "HIVE_CLEAN",
        "READYREC_CLEAN",
        "DASHBOARD_CONFIRMED",
    ]:
        if rows.count(step) != 1:
            raise ValueError("missing Hive completion evidence")
    (receipt,) = re.findall(r"^HIVE_RECEIPT_OK (hive-[a-f0-9]{64})$", log, re.M)
    (delivery,) = re.findall(r"^HIVE_DELIVERY_ID (delivery_[a-f0-9]{64})$", log, re.M)
    if rows.count(f"HIVE_READBACK_OK {receipt} {delivery} 943 17526") != 1:
        raise ValueError("Hive readback mismatch")
    (first,) = re.findall(
        r"^HIVE_CATALOG_OK create (application_[0-9]+_[0-9]+)$", log, re.M
    )
    (last,) = re.findall(
        r"^HIVE_CATALOG_OK verify (application_[0-9]+_[0-9]+)$", log, re.M
    )
    if first == last:
        raise ValueError("independent verification required")
    return dict(
        dataset="MovieLens 100K",
        archive_sha256=SAMPLE,
        runtime="Spark 3.3.0 / YARN / Hive catalog",
        queue="default",
        strategy="popular",
        top_k=20,
        sink_id="hive_user",
        partition=dict(biz_date="1998-04-23", scene="home", delivery_id=delivery),
        counts=dict(processed=943, empty=0, rows=17526, preview_rows=10),
        receipt=receipt,
        catalog_applications=dict(create=first, verify=last),
        independent_sql_readback=True,
        temporary_tables_removed=True,
        isolated_directories_removed=True,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "logs", nargs="*", type=Path, help="custom、100 万、180 万三个完整回放日志"
    )
    parser.add_argument("--hive", type=Path, help="单次 Spark SQL 与 Hive 现场验收日志")
    args = parser.parse_args()
    if args.hive and not args.logs:
        print(json.dumps(read_hive(args.hive), ensure_ascii=False, indent=2))
        return
    if args.hive or len(args.logs) != 3:
        parser.error("请提供一个 --hive 日志，或三份容量日志")
    report = dict(
        dataset="MovieLens 100K",
        archive_sha256=SAMPLE,
        runtime="Spark 3.3.0 / YARN cluster",
        queue="default",
        runs=[read_run(path, n) for path, n in zip(args.logs, TIERS)],
    )
    print(json.dumps(report, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()

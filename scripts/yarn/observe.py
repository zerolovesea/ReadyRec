"""仅观察一次性公开回放的进程和账本。日志不携带路径、作业号、主体或授权。"""

import json
import os
import re
import sqlite3
import sys
import time
from pathlib import Path


def database():
    return sqlite3.connect("file:ledger/control.db?mode=ro", uri=True, timeout=5)


def checkpoint():
    """只在最大档已登记远端运行号后允许重启自己的控制进程。"""
    if (
        json.loads(Path("root/input.json").read_bytes())["interactions"]["rows"]
        != 1800000
    ):
        return
    start = time.monotonic()
    with database() as db:
        while time.monotonic() - start < 600:
            data = db.execute(
                "SELECT attempt_id, remote_id, state FROM attempts WHERE phase='prepare'"
            ).fetchall()
            if data:
                ((attempt, app, state),) = data
                if state == "running" and re.fullmatch(
                    r"application_\d+_\d+", app or ""
                ):
                    with Path("restart.json").open("x") as f:
                        json.dump([attempt, app], f)
                    return
                if state in ("failed", "succeeded", "cancelled"):
                    break
            time.sleep(1)
    raise RuntimeError("missing in-flight checkpoint")


def observe():
    """独占目录块占用和进程峰值每两秒采样，计时从界面就绪到结束确认。"""
    start = time.monotonic()
    disk = rss = 0
    changes = {}
    with database() as db:
        while not Path("stop.measure").exists():
            pid = int(Path("control.pid").read_text())
            try:
                proc = Path("/proc") / str(pid)
                if proc.joinpath("exe").resolve() == Path("readyrec").resolve():
                    for line in proc.joinpath("status").read_text().splitlines():
                        if line.startswith("VmHWM:"):
                            rss = max(rss, int(line.split()[1]) * 1024)
            except (FileNotFoundError, ProcessLookupError):
                pass
            allocated = 0
            for base, _, files in os.walk("."):
                for name in files:
                    try:
                        allocated += (Path(base) / name).lstat().st_blocks * 512
                    except FileNotFoundError:
                        pass
            disk = max(disk, allocated)
            for phase, status in db.execute("SELECT phase,state FROM attempts"):
                if phase in ("prepare", "fit", "predict") and status in (
                    "submitted",
                    "running",
                    "succeeded",
                ):
                    changes.setdefault(
                        phase + "_" + status, int(time.monotonic() - start)
                    )
            # 连接中断时留下最近一次采样，避免将恢复进程的峰值当作原作业。
            sample = dict(
                changes,
                elapsed_s=int(time.monotonic() - start),
                gateway_bytes=disk,
                process_rss=rss,
            )
            progress = Path("control-sample-" + str(os.getpid()) + ".json")
            temp = progress.with_suffix(".tmp")
            temp.write_text(json.dumps(sample, sort_keys=True))
            temp.replace(progress)
            time.sleep(2)
        jobs = db.execute(
            "SELECT attempt_id, remote_id FROM attempts WHERE state='succeeded'"
        ).fetchall()
        if len(jobs) != 3 or len({app for _, app in jobs if app}) != 3:
            raise ValueError("unexpected attempt count")
        if Path("restart.json").exists():
            if tuple(json.loads(Path("restart.json").read_bytes())) not in jobs:
                raise ValueError("recovery mismatch")
            print("ORIGINAL_APPLICATION_RECOVERED")
    changes.update(
        elapsed_s=int(time.monotonic() - start), gateway_bytes=disk, process_rss=rss
    )
    print("CONTROL_MEASURE", json.dumps(changes, sort_keys=True))


if __name__ == "__main__":
    if (
        not re.fullmatch("[a-f0-9]{24}", os.environ["RUN"])
        or Path("OWNER").read_text() != os.environ["RUN"]
    ):
        raise ValueError("unexpected workspace")
    if os.environ["RR_SPARK_VARIANT"] != "capacity":
        raise ValueError("requires capacity mode")
    {"checkpoint": checkpoint, "observe": observe}[sys.argv[1]]()

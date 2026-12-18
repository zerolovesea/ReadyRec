"""从已核验的 MovieLens 投影派生分级负载。仅用于容量核验，不用于效果评估。"""

import csv
import hashlib
import json
import os
import sys
from collections import defaultdict
from datetime import datetime, timedelta
from pathlib import Path

from prepare_movielens import CUTOFF, HEADERS, START, read_archive


def expand(sample, total):
    """按公开样本主体循环，保留原序列的相对次序和正动作，轮换目录副本。"""
    if total not in (100000, 1000000, 1800000):
        raise ValueError("unsupported capacity tier")
    count = total // 50000
    history = defaultdict(list)
    for row in sample["interactions"]:
        history[row[1]].append((int(row[2][1:]) - 1, row[3]))
    origin = datetime.strptime(CUTOFF, "%Y-%m-%dT%H:%M:%SZ") - timedelta(days=90)
    days = [(origin + timedelta(days=d)).strftime("%Y-%m-%d") for d in range(90)]
    versions = [START, "", START, "1"]
    for i in range(3000):
        item = f"C{i:04d}"
        _, tags, group, _ = sample["catalog"][i % 1682]
        attrs = [tags, group, "0" if i % 50 == 0 else "1"]
        yield "catalog", [item, *attrs]
        yield "catalog_history", [item, *versions, *attrs]
    for i in range(50000):
        key = f"P{i:05d}"
        user, tags = sample["subjects"][i % 943]
        yield "subjects", [key, tags]
        yield "subject_history", [key, *versions, tags]
        seq = history[user]
        for j in range(count):
            movie, action = seq[(i // 943 + j) % len(seq)]
            # 让流行项保持偏斜，并覆盖 3000 门课程。每百人有一名仅点击的主体。
            item = f"C{(movie + (i // 943 % 2) * 1318) % 3000:04d}"
            day = (i * 17 + (j // 2) * 5) % 90
            at = f"{days[day]}T12:0{j % 2}:00Z"
            yield (
                "interactions",
                [
                    f"E{i:05d}{j:02d}",
                    key,
                    item,
                    action if i % 100 else "click",
                    at,
                    f"S{j // 2:02d}",
                    "home",
                    at,
                ],
            )


def prepare(archive: Path, root: Path, total: int) -> None:
    """流式生成五份文件。只有全部校验通过，才写最后的水位清单。"""
    from contextlib import ExitStack

    sample = read_archive(archive)
    with ExitStack() as stack:
        writers = {}
        counts = dict.fromkeys(HEADERS, 0)
        for role, header in HEADERS.items():
            f = stack.enter_context((root / f"{role}.csv").open("x", newline=""))
            writers[role] = csv.writer(f, lineterminator="\n")
            writers[role].writerow(header.split(","))
        for role, values in expand(sample, total):
            writers[role].writerow(values)
            counts[role] += 1
    if counts != dict(
        subjects=50000,
        subject_history=50000,
        catalog=3000,
        catalog_history=3000,
        interactions=total,
    ):
        raise ValueError("capacity projection count mismatch")
    manifest = {}
    for role, size in counts.items():
        file = root / f"{role}.csv"
        digest = hashlib.sha256()
        with file.open("rb") as stream:
            for block in iter(lambda: stream.read(1 << 20), b""):
                digest.update(block)
        manifest[role] = {
            "ref": file.name,
            "rows": size,
            "sha256": digest.hexdigest(),
            "from": START,
            "complete_through": CUTOFF,
            "received_at": CUTOFF,
        }
    with (root / "input.json").open("x") as dest:
        json.dump(manifest, dest, sort_keys=True, separators=(",", ":"))


if __name__ == "__main__":
    os.umask(0o077)
    prepare(Path(sys.argv[1]), Path(sys.argv[2]), int(sys.argv[3]))

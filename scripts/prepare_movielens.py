"""将已核验的 MovieLens 100K 本地归档投影为课程回放的五份输入。

研究样本使用可复现的测试假名。静态维表、兴趣、会话及即时到达均为模拟，
不构成实际的历史证据。输出仅包含正向与非正向动作，不包含原始用户号或星级。
"""

import csv
import hashlib
import hmac
import json
import os
import sys
import zipfile
from collections import defaultdict
from datetime import datetime, timezone
from pathlib import Path

from movielens import SHA256

START = "1997-01-01T00:00:00Z"
CUTOFF = "1998-04-23T00:00:00Z"
HEADERS = {
    "subjects": "user_id,interest_tags",
    "catalog": "course_id,tags,category,status",
    "interactions": "event_id,user_id,course_id,behavior,event_time,session_id,scene,arrived_at",
    "subject_history": "user_id,effective,until,published,revision,interest_tags",
    "catalog_history": "course_id,effective,until,published,revision,tags,category,status",
}


def pseudonym(user: int) -> str:
    """公开样本专用稳定假名，不可作为生产去标识方法。"""
    message = f"readyrec/MovieLens-100K/user/{user}".encode()
    return "U" + hmac.digest(bytes.fromhex(SHA256), message, "sha256").hex()[:24]


def read_archive(archive: Path) -> dict[str, list[list[str]]]:
    """只在本机解读评分。按假名重排，避免原始顺序泄露用户号。"""
    if hashlib.sha256(archive.read_bytes()).hexdigest() != SHA256:
        raise ValueError("MovieLens 100K archive checksum mismatch")
    rows: dict[str, list[list[str]]] = {name: [] for name in HEADERS}
    versions = [START, "", START, "1"]
    events: dict[str, list[tuple[int, int, str]]] = defaultdict(list)
    movies: set[int] = set()
    with zipfile.ZipFile(archive) as source:
        for line in source.read("ml-100k/u.item").splitlines():
            fields = line.split(b"|")
            movie = int(fields[0])
            tags = [f"G{i:02d}" for i, flag in enumerate(fields[5:]) if flag == b"1"]
            if movie in movies or not tags or len(fields) != 24:
                raise ValueError("invalid MovieLens catalog")
            movies.add(movie)
            item = f"M{movie:04d}"
            attrs = [",".join(tags), tags[0], "1"]
            rows["catalog"].append([item, *attrs])
            rows["catalog_history"].append([item, *versions, *attrs])
        aliases = {user: pseudonym(user) for user in range(1, 944)}
        for line in source.read("ml-100k/u.data").splitlines():
            user, movie, rating, seconds = map(int, line.split(b"\t"))
            if user not in aliases or movie not in movies or not 1 <= rating <= 5:
                raise ValueError("invalid MovieLens event")
            action = "study" if rating >= 4 else "click"
            events[aliases[user]].append((seconds, movie, action))

    if len(events) != 943 or len(movies) != 1682:
        raise ValueError("MovieLens dimension count mismatch")
    for user, actions in sorted(events.items()):
        # 静态兴趣为两个模拟类别，由假名确定，杜绝使用未来评分生成特征。
        first = int(user[1:9], 16) % 18
        second = (first + 1 + int(user[9:17], 16) % 17) % 18
        interests = f"G{first + 1:02d},G{second + 1:02d}"
        rows["subjects"].append([user, interests])
        rows["subject_history"].append([user, *versions, interests])
        previous, session = 0, 0
        for seconds, movie, action in sorted(actions):
            if seconds - previous >= 1800:
                session += 1
            previous = seconds
            stamp = datetime.fromtimestamp(seconds, timezone.utc).strftime(
                "%Y-%m-%dT%H:%M:%SZ"
            )
            # 同秒逆序读取事件时，课程号升序。该数据集每人每影片只有一次评分。
            event = f"E{9999 - movie:04d}_{user}"
            rows["interactions"].append(
                [
                    event,
                    user,
                    f"M{movie:04d}",
                    action,
                    stamp,
                    f"S{session:04d}",
                    "home",
                    stamp,
                ]
            )
    actions = rows["interactions"]
    if len(actions) != 100000 or len({a[0] for a in actions}) != len(actions):
        raise ValueError("MovieLens interactions count mismatch")
    return rows


def prepare(archive: Path, root: Path) -> None:
    """在调用方指定的独占工作目录创建五个 CSV，全部完成后生成输入清单。"""
    if not root.is_dir():
        raise ValueError("expected existing work directory")
    names = [f"{role}.csv" for role in HEADERS] + ["input.json"]
    if any((root / name).exists() for name in names):
        raise FileExistsError("work directory already contains inputs")
    manifest = {}
    for role, rows in read_archive(archive).items():
        path = root / f"{role}.csv"
        with path.open("x", encoding="utf-8", newline="") as target:
            writer = csv.writer(target, lineterminator="\n")
            writer.writerow(HEADERS[role].split(","))
            writer.writerows(rows)
        manifest[role] = {
            "ref": path.name,
            "sha256": hashlib.sha256(path.read_bytes()).hexdigest(),
            "rows": len(rows),
            "from": START,
            "complete_through": CUTOFF,
            "received_at": CUTOFF,
        }
    with (root / "input.json").open("x", encoding="utf-8") as output:
        json.dump(manifest, output, sort_keys=True, separators=(",", ":"))


if __name__ == "__main__":
    os.umask(0o077)
    if len(sys.argv) != 3:
        raise SystemExit("usage: prepare_movielens.py <ml-100k.zip> <work_root>")
    prepare(Path(sys.argv[1]), Path(sys.argv[2]))

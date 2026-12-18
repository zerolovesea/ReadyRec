"""从官方归档生成验证用的物品投影。绝不写出用户或逐条评分。"""

import csv
import hashlib
import sys
import zipfile
from collections import Counter
from pathlib import Path

SHA256 = "50d2a982c66986937beb9ffb3aa76efe955bf3d5c6b761f4e3a7cd717c6a3229"


def project(archive: Path, output: Path) -> None:
    """核对固定版本，输出按电影编号唯一的类别集合与评分人数。"""
    if hashlib.sha256(archive.read_bytes()).hexdigest() != SHA256:
        raise ValueError("MovieLens 100K archive checksum mismatch")
    with zipfile.ZipFile(archive) as source:
        events = source.read("ml-100k/u.data").splitlines()
        counts = Counter(int(line.split(b"\t")[1]) for line in events)
        catalog = source.read("ml-100k/u.item").splitlines()
    if len(events) != 100000 or len(catalog) != len(counts) or len(counts) != 1682:
        raise ValueError("MovieLens coverage mismatch")
    with output.open("x", newline="", encoding="utf-8") as target:
        writer = csv.writer(target, lineterminator="\n")
        writer.writerow(["id", "genres", "votes"])
        for row in catalog:
            fields = row.split(b"|")
            item = int(fields[0])
            tags = [str(i) for i, v in enumerate(fields[5:]) if v == b"1"]
            writer.writerow([str(item).zfill(4), "|".join(tags), counts.pop(item)])


if __name__ == "__main__":
    project(Path(sys.argv[1]), Path(sys.argv[2]))

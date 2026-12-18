"""在一次性目录用真实 JVM 验证三阶段输入、分桶清单与完整名次。"""

import csv
import hashlib
import json
import os
import shutil
import subprocess
import tempfile
from datetime import datetime
from pathlib import Path

import pyarrow.parquet as parquet

ROOT = Path(__file__).resolve().parents[1]
DATA = ROOT / "docs/reference/examples/course_home"
SPARK = Path(os.getenv("SPARK_HOME", "/usr/local/spark"))
STAGES = {"prepare": "dataset", "fit": "model", "predict": "build"}


def digest(path: Path) -> str:
    """计算小样文件的原字节摘要。"""
    return hashlib.sha256(path.read_bytes()).hexdigest()


def fingerprint(job: dict) -> str:
    """按与 Go、JVM 相同的字段选择规则独立复算指纹。"""
    keys = [
        "format",
        "owner",
        "owner_id",
        "phase",
        "goal",
        "mode",
        "scope",
        "bucket_count",
    ]
    values = {k: v for k, v in job.items() if k in keys or k.endswith("_digest")}
    values["as_of_us"] = int(datetime.fromisoformat(job["as_of"]).timestamp() * 1000000)
    return hashlib.sha256(
        json.dumps(values, separators=(",", ":"), sort_keys=True).encode()
    ).hexdigest()


def verify(dest: Path, job: dict) -> dict:
    """验证清单、所有实际文件和每一个名次，包括空桶。"""
    meta = json.loads((dest / "result.json").read_bytes())
    assert meta["fingerprint"] == fingerprint(job) and meta["phase"] == job["phase"]
    rows = []
    parts = set()
    for role in meta["roles"]:
        sub = dest / role["relative_path"]
        assert role["digest"] == digest(sub)
        key = role["role"], role["bucket"]
        assert key not in parts
        parts.add(key)
        n = size = 0
        for file in json.loads(sub.read_bytes()):
            path = sub.parent / file["name"]
            assert file["sha256"] == digest(path)
            assert path.stat().st_size == file["bytes"]
            table = parquet.ParquetFile(path)
            assert table.metadata.num_rows == file["rows"]
            n += file["rows"]
            size += file["bytes"]
            if role["role"] == "results":
                for record in table.read().to_pylist():
                    rows.append(
                        tuple(
                            str(record[k])
                            for k in ["sample_id", "rank_no", "item_id", "reason"]
                        )
                    )
        assert role["rows"] == n and role["bytes"] == size
    assert parts == {
        (role, b) for role in meta["counts"] for b in range(job["bucket_count"])
    }
    if job["phase"] == "predict":
        with (DATA / "expected.csv").open(encoding="utf-8") as f:
            expected = list(csv.reader(f))[1:]
        assert sorted(rows) == sorted(map(tuple, expected))
        assert meta["counts"]["coverage"] == 7
    print("verified", job["phase"], meta["counts"], flush=True)
    return {
        "output_ref": dest.name,
        "result_digest": digest(dest / "result.json"),
        "fingerprint": meta["fingerprint"],
    }


def check(work: Path, jar: Path) -> None:
    """执行器只使用回环地址、本机文件系统和合成输入。"""
    (work / "conf").mkdir()
    files = {}
    for role, name in [
        ("subjects", "dim_user"),
        ("catalog", "dim_course"),
        ("interactions", "dwd_user_behavior"),
    ]:
        path = work / (name + ".csv")
        shutil.copyfile(DATA / path.name, path)
        files[role] = {"ref": path.name, "sha256": digest(path)}
    job = {
        "format": 1,
        "scope": "full",
        "mode": "experiment",
        "as_of": "2026-12-01T00:00:00+08:00",
        "bucket_count": 4,
        "buckets": "all",
        "goal": "next_unseen_study",
        "code_digest": digest(jar),
    }
    plan = {
        "template": "course_home_v1",
        "training_cutoff": "2026-11-15T00:00:00+08:00",
        "domain": "course",
        "as_of": job["as_of"],
    }
    for k in ("feature", "grant", "scope"):
        p = work / (k + ".json")
        p.write_text(json.dumps({"purpose": "fixture", "key": k}))
        plan[k + "_ref"] = p.name
        job[k + "_digest"] = digest(p)
    refs = {
        "plan": plan,
        "budget": {"max_buckets": 16, "max_rows": 1000, "max_popular_pairs": 5000},
        "input": files,
    }
    env = {
        "PATH": os.environ["PATH"],
        "HOME": str(work),
        "SPARK_HOME": str(SPARK),
        "SPARK_CONF_DIR": str(work / "conf"),
        "SPARK_LOCAL_IP": "127.0.0.1",
    }
    if "JAVA_HOME" in os.environ:
        env["JAVA_HOME"] = os.environ["JAVA_HOME"]
    for stage, owner in STAGES.items():
        job.update(
            phase=stage,
            owner=owner,
            owner_id=owner + "_01",
            output_ref="out_" + stage,
            attempt_id="attempt_" + stage,
        )
        for k, v in refs.items():
            p = work / (k + "_" + stage + ".json")
            p.write_text(json.dumps(v))
            job[k + "_ref"] = p.name
            job[k + "_digest"] = digest(p)
        envelope = work / job["attempt_id"]
        envelope.write_text(json.dumps(job))
        subprocess.run(
            [
                str(SPARK / "bin/spark-submit"),
                "--master",
                "local[2]",
                "--conf",
                "spark.hadoop.fs.defaultFS=file:///",
                "--conf",
                "spark.ui.enabled=false",
                "--conf",
                "spark.sql.shuffle.partitions=2",
                "--conf",
                "spark.sql.adaptive.enabled=false",
                "--conf",
                "spark.readyrec.root=" + work.as_uri(),
                "--class",
                "org.readyrec.batch.Main",
                str(jar),
                "--job-ref",
                envelope.name,
                "--job-digest",
                digest(envelope),
            ],
            check=True,
            cwd=work,
            env=env,
            timeout=180,
        )
        result = verify(work / job["output_ref"], job)
        if stage == "prepare":
            refs["input"] = result
        if stage == "fit":
            refs["model"] = result


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as temporary:
        directory = Path(temporary).resolve()
        package = directory / "worker.jar"
        subprocess.run(
            ["bash", str(ROOT / "scripts/build_spark.sh"), str(package)], check=True
        )
        check(directory, package)
        subprocess.run(
            [
                "go",
                "test",
                "-count=1",
                "-run",
                "^TestWorkerEvidence$",
                "./internal/warehouse",
            ],
            cwd=ROOT,
            check=True,
            env={**os.environ, "RR_WORKER_FIXTURE": str(directory)},
        )

#!/usr/bin/env python3
"""用本机 Spark、临时控制库和模拟应用网关核验 MovieLens 五表生产协议。

在接受研究条款的开发环境执行
python3 scripts/check_spark_local.py /path/to/ml-100k.zip
需要 Go、JDK 和本机 Spark，默认从 /usr/local/spark 读取。不会调用 YARN 或 SSH。
"""

import hashlib
import json
import os
import re
import secrets
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

STAGES = ("prepare", "fit", "predict")
SPARK = Path(os.getenv("SPARK_HOME", "/usr/local/spark")).resolve()


def stub(stage: str, attempt: str) -> str:
    """模拟编号仅在本次临时回放目录内有效。"""
    if Path("profile.json").exists():
        if not re.fullmatch(r"rr_[a-f0-9]{32}_(prepare|fit|predict)", attempt):
            raise ValueError("unexpected HTTP attempt")
        job = json.loads((Path("root") / attempt).read_bytes())
        if job["attempt_id"] != attempt or job["phase"] != stage:
            raise ValueError("unexpected HTTP envelope")
    elif attempt != f"rr_{Path('OWNER').read_text()}_{stage}":
        raise ValueError("unexpected attempt")
    return f"application_0_{STAGES.index(stage) + 1}"


def submit() -> None:
    """接收 Go 的真实命令参数，只提取已绑定的封套，固定启动本机 JVM。"""
    flag, attempt, digest_flag, expected = sys.argv[-4:]
    stage = attempt.rsplit("_", 1)[-1]
    app = stub(stage, attempt)
    root = Path("root").resolve()
    if (
        flag != "--job-ref"
        or digest_flag != "--job-digest"
        or hashlib.sha256((root / attempt).read_bytes()).hexdigest() != expected
    ):
        raise ValueError("invalid envelope")
    try:
        with Path("spark.log").open("wb") as log:
            status = subprocess.run(
                [
                    str(SPARK / "bin/spark-submit"),
                    "--master",
                    "local[2]",
                    "--driver-memory",
                    "2g",
                    "--conf",
                    "spark.hadoop.fs.defaultFS=file:///",
                    "--conf",
                    "spark.driver.host=127.0.0.1",
                    "--conf",
                    "spark.driver.bindAddress=127.0.0.1",
                    "--conf",
                    "spark.ui.enabled=false",
                    "--conf",
                    "spark.sql.shuffle.partitions=4",
                    "--conf",
                    "spark.sql.adaptive.enabled=false",
                    "--conf",
                    f"spark.readyrec.root={root.as_uri()}",
                    "--class",
                    "org.readyrec.batch.Main",
                    str(Path("worker.jar").resolve()),
                    flag,
                    attempt,
                    digest_flag,
                    expected,
                ],
                stdout=log,
                stderr=subprocess.STDOUT,
                timeout=165,
            )
        result = "failed" if status.returncode else "succeeded"
    except (subprocess.TimeoutExpired, OSError):
        result = "failed"
    # 即使 JVM 返回失败，也给对账程序一个已知终态，避免误当作丢失的提交。
    Path(f"{stage}.status").write_text(result)
    print(app)


def lookup() -> None:
    """只返回匹配本次模拟编号和尝试号的终态，结果文件仍由 Go 逐一验证。"""
    operation, attempt, app = sys.argv[1:]
    stage = attempt.rsplit("_", 1)[-1]
    expected = stub(stage, attempt)
    if operation != "lookup" or app not in ("", expected):
        raise ValueError("unrecognized application")
    state = Path(f"{stage}.status").read_text()
    print(json.dumps({"attempt_id": attempt, "remote_id": expected, "state": state}))


def setup(work: Path, archive: Path, command: str, *, events: int = 0) -> dict:
    """在一次性目录创建程序副本、输入快照及私有部署配置。"""
    from prepare_movielens import prepare

    repo = Path(__file__).resolve().parents[1]
    root = work / "root"
    root.mkdir()
    if events:
        from prepare_capacity import prepare as capacity

        capacity(archive, root, events)
    else:
        prepare(archive, root)
    owner = secrets.token_hex(12)
    (work / "OWNER").write_text(owner)
    task = Path("docs/reference/examples/course_home/warehouse-task.json")
    (work / task).parent.mkdir(parents=True)
    shutil.copyfile(repo / task, work / task)
    gateway = work / "scripts/yarn"
    gateway.mkdir(parents=True)
    for name in ("submit.sh", "gateway.sh"):
        shutil.copyfile(__file__, gateway / name)
        (gateway / name).chmod(0o700)
    (work / "conf").mkdir()
    env = {
        "PATH": os.environ["PATH"],
        "HOME": str(work),
        "SPARK_HOME": str(SPARK),
        "SPARK_CONF_DIR": str(work / "conf"),
        "SPARK_LOCAL_IP": "127.0.0.1",
        "RR_QUEUE": "local",
        "RR_SPARK_CONFIG": str(work / "site.json"),
    }
    if "JAVA_HOME" in os.environ:
        env["JAVA_HOME"] = os.environ["JAVA_HOME"]
    subprocess.run(
        ["go", "build", "-o", str(work / command), "./cmd/" + command],
        cwd=repo,
        check=True,
    )
    subprocess.run(
        ["bash", "scripts/build_spark.sh", str(work / "worker.jar")],
        cwd=repo,
        env=env,
        check=True,
    )
    return env


def run(work: Path, archive: Path) -> None:
    repo = Path(__file__).resolve().parents[1]
    env = setup(work, archive, "readyrec-spark")
    root, owner = work / "root", (work / "OWNER").read_text()
    try:
        subprocess.run(
            [sys.executable, str(repo / "scripts/yarn/replay.py"), *STAGES],
            cwd=work,
            env=env,
            check=True,
        )
    except subprocess.CalledProcessError:
        if (work / "spark.log").exists():
            for line in (work / "spark.log").read_text(errors="replace").splitlines():
                if "Caused by:" in line or "Exception in thread" in line:
                    print(line[:300], file=sys.stderr)
        raise

    def review(action: str, phase: str, expected: bool = True) -> None:
        proc = subprocess.run(
            [
                "./readyrec-spark",
                action,
                "-data",
                "ledger",
                "-config",
                "site.json",
                "-attempt",
                f"rr_{owner}_{phase}",
                "-reviewer",
                "local_reviewer",
            ],
            cwd=work,
            env=env,
            capture_output=True,
        )
        if (proc.returncode == 0) != expected:
            raise RuntimeError(f"unexpected {action} status")

    subprocess.run(
        [
            "go",
            "test",
            "-count=1",
            "-v",
            "./internal/warehouse",
            "-run",
            "^TestMovieLens(Quality|Baseline|Replay)$",
        ],
        cwd=repo,
        env={**os.environ, "RR_MOVIELENS_WORK": str(root)},
        check=True,
    )
    review("publish", "predict")
    review("revoke", "fit")
    review("publish", "predict", expected=False)
    print("LOCAL_SPARK_OK publication verified, revoked model rejected")


if __name__ == "__main__":
    os.umask(0o077)
    if Path(__file__).name == "submit.sh":
        submit()
    elif Path(__file__).name == "gateway.sh":
        lookup()
    elif len(sys.argv) != 2:
        raise SystemExit("usage: python3 scripts/check_spark_local.py <ml-100k.zip>")
    else:
        with tempfile.TemporaryDirectory() as directory:
            run(Path(directory).resolve(), Path(sys.argv[1]).resolve())

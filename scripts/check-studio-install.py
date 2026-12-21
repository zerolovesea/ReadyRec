#!/usr/bin/env python3
"""验证已装好的本机工作台，或由 CI 启动的独立 Compose 副本。"""

import argparse
import http.client
import json
import os
import shutil
import subprocess
import tempfile
import time
from contextlib import closing
from pathlib import Path
from urllib.parse import parse_qs, urlsplit


def check_project(
    client: http.client.HTTPConnection, headers: dict[str, str], expected_id: str
) -> str:
    """只在隔离工作区创建测试项目，重建后按服务端分配的 ID 核对。"""
    path = "/v3/projects"
    name = "ReadyRec installation check"

    def projects() -> list[dict]:
        client.request("GET", path, headers=headers)
        response = client.getresponse()
        if response.status != 200:
            raise RuntimeError(f"读取项目列表失败，HTTP {response.status}")
        return json.load(response)["items"]

    if not expected_id:
        if projects():
            raise RuntimeError("测试工作区已有项目，拒绝写入")
        client.request(
            "POST",
            path,
            json.dumps({"name": name}),
            {**headers, "Idempotency-Key": "install-check"},
        )
        response = client.getresponse()
        if response.status != 201:
            raise RuntimeError(f"创建测试项目失败，HTTP {response.status}")
        expected_id = json.load(response)["id"]
    if not expected_id or not any(
        item["id"] == expected_id and item["name"] == name for item in projects()
    ):
        raise RuntimeError("未在工作区中读回原测试项目")
    return expected_id


def check_login(
    command: list[str], *, create_project: bool = False, expected_id: str = ""
) -> str:
    """从启动器申请一次性证明，验证页面与会话都能在宿主机访问。"""
    result = subprocess.check_output([*command, "-url"], text=True, timeout=20)
    url = urlsplit(result.strip())
    if url.scheme != "http" or url.hostname != "127.0.0.1" or not url.port:
        raise RuntimeError("启动链接必须指向本机回环地址")
    origin = f"http://{url.netloc}"
    proof = parse_qs(url.fragment)["launch"][0]
    with closing(
        http.client.HTTPConnection(url.hostname, url.port, timeout=10)
    ) as client:
        client.request("GET", "/")
        page = client.getresponse()
        if page.status != 200 or b'id="root"' not in page.read():
            raise RuntimeError(f"工作台首页验证失败，HTTP {page.status}")
        headers = {"Origin": origin, "Content-Type": "application/json"}
        session = {}
        # Using the container bind address or a different Origin must fail
        # before a valid proof can be redeemed from the actual loopback page.
        for extra_headers, status in (
            ({"Host": f"0.0.0.0:{url.port}"}, 403),
            ({"Origin": "https://example.invalid"}, 403),
            ({}, 200),
            ({}, 401),
        ):
            client.request(
                "POST",
                "/v3/session",
                json.dumps({"proof": proof}),
                {**headers, **extra_headers},
            )
            response = client.getresponse()
            if response.status != status:
                raise RuntimeError(
                    f"会话验证预期 HTTP {status}，实际 {response.status}"
                )
            body = json.load(response)
            if status == 200:
                if body["mode"] != "personal" or not body["csrf"]:
                    raise RuntimeError("工作台会话信息不完整")
                cookie = response.getheader("Set-Cookie", "")
                if "HttpOnly" not in cookie:
                    raise RuntimeError("工作台会话缺少 HttpOnly Cookie")
                session = {
                    "Cookie": cookie.split(";", 1)[0],
                    "X-Studio-CSRF": body["csrf"],
                }
        if create_project or expected_id:
            return check_project(client, {**headers, **session}, expected_id)
        return ""


def check_persistence(command: list[str]) -> None:
    """只对当前 CI 任务的独立 Compose 项目进行容器替换。"""
    run, attempt = os.getenv("GITHUB_RUN_ID", ""), os.getenv("GITHUB_RUN_ATTEMPT", "")
    if (
        not run.isdecimal()
        or not attempt.isdecimal()
        or os.getenv("COMPOSE_PROJECT_NAME") != f"readyrec-ci-{run}-{attempt}"
    ):
        raise RuntimeError("持久化验证需要当前 CI 任务的独立 Compose 项目")

    def container_id() -> str:
        result = subprocess.check_output(
            ["docker", "compose", "ps", "-q", "studio"], text=True, timeout=20
        ).split()
        if len(result) != 1:
            raise RuntimeError("预期恰好一个运行中的 Studio 容器")
        return result[0]

    previous = container_id()
    project_id = check_login(command, create_project=True)
    subprocess.run(
        ["docker", "compose", "up", "--force-recreate", "--detach", "--wait", "studio"],
        check=True,
        timeout=150,
    )
    if container_id() == previous:
        raise RuntimeError("Studio 容器未被替换")
    check_login(command, expected_id=project_id)
    print("容器替换后重新登录并读回原项目，持久化检查通过")


def check_commands(command: list[str]) -> None:
    """检查统一命令的版本、帮助和各个子命令的参数解析，不触发实际任务。"""
    version = subprocess.check_output(
        [*command, "version"], text=True, timeout=20
    ).strip()
    if not version.startswith("readyrec "):
        raise RuntimeError("安装的命令无法识别")
    print(version)
    for name in (
        "studio",
        "serve",
        "backup",
        "restore",
        "server-backup",
        "refresh",
        "spark",
        "spark-refresh",
        "handoff",
    ):
        subprocess.run(
            [*command, name, "--help"],
            check=True,
            stdout=subprocess.DEVNULL,
            timeout=20,
        )


def check_backup(binary: str, workspace: Path) -> None:
    """在服务停止后，备份刚创建的隔离项目并恢复为只读历史。"""
    backup, restored = workspace.parent / "backup", workspace.parent / "history"
    output = subprocess.check_output(
        [binary, "backup", "-from", workspace, "-to", backup], text=True, timeout=30
    )
    subprocess.run(
        [
            binary,
            "restore",
            "-from",
            backup,
            "-to",
            restored,
            "-sha256",
            output.strip().splitlines()[-1],
        ],
        timeout=30,
        check=True,
    )
    if not (restored / "studio.db").is_file():
        raise RuntimeError("恢复结果缺少数据库")


def main() -> None:
    """不访问本机已有项目，不输出或保存登录证明。"""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--compose", action="store_true", help="测试已启动的 CI 容器")
    parser.add_argument(
        "--check-persistence",
        action="store_true",
        help="在独立 CI 容器中创建项目并验证重建后数据",
    )
    parser.add_argument("binary", nargs="?", default="readyrec")
    args = parser.parse_args()
    if args.check_persistence and not args.compose:
        parser.error("--check-persistence 需要 --compose")
    if args.compose:
        command = ["docker", "compose", "exec", "-T", "studio", "readyrec"]
        check_commands(command)
        if args.check_persistence:
            check_persistence(command)
        else:
            check_login(command)
    else:
        binary = Path(args.binary)
        if not binary.exists():
            installed = shutil.which(args.binary)
            if not installed:
                parser.error(f"找不到可执行文件 {args.binary}")
            binary = Path(installed)
        command = [str(binary.resolve())]
        check_commands(command)
        with tempfile.TemporaryDirectory() as tmp:
            workspace = Path(tmp, ".readyrec-studio")
            # 用空目录启动无参数命令。屏蔽系统浏览器，验证无桌面时的启动链接。
            with subprocess.Popen(
                command,
                cwd=tmp,
                env={**os.environ, "PATH": tmp},
                stdout=subprocess.PIPE,
            ) as process:
                try:
                    for _ in range(200):
                        if (workspace / "artifacts" / "launch.url").is_file():
                            break
                        if process.poll() is not None:
                            raise RuntimeError("工作台启动失败")
                        time.sleep(0.1)
                    else:
                        raise TimeoutError("工作台启动超时")
                    check_login(
                        [*command, "-data", str(workspace)], create_project=True
                    )
                finally:
                    process.terminate()
                    logs, _ = process.communicate(timeout=25)
                    if b"#launch=" in logs:
                        raise RuntimeError("工作台日志中出现登录证明")
            check_backup(command[0], workspace)
    print("ReadyRec Studio 页面、一次性登录、重复使用拦截检查通过")


if __name__ == "__main__":
    main()

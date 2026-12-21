"""构建包含统一 ReadyRec 命令的本机 wheel。"""

import os
import platform
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

from hatchling.builders.hooks.plugin.interface import BuildHookInterface


class ReadyRecBuild(BuildHookInterface):
    """在临时副本生成控制台，避免改动当前开发环境和已有的工作区。"""

    def initialize(self, version, build_data):
        machine = platform.machine()
        goarch = {"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(machine)
        if sys.platform not in ("darwin", "linux") or not goarch:
            raise RuntimeError(
                "ReadyRec 支持 macOS 或 Linux 的 x86-64 和 ARM64，请使用 Docker 运行其他环境。"
            )
        if not shutil.which("npm") or not shutil.which("go"):
            raise RuntimeError(
                "从源码安装需要 Go、Node.js 和 npm。也可以用已构建的 wheel 或 Docker。"
            )

        self.stage = tempfile.TemporaryDirectory(prefix="readyrec-wheel-")
        root = Path(self.stage.name)
        sources = self.build_config.build_config["targets"]["sdist"]["only-include"]
        ignore = shutil.ignore_patterns(
            "__pycache__",
            ".DS_Store",
            ".env*",
            "*.key",
            "*.db*",
            ".rr-private",
            ".readyrec-*",
        )
        for name in sources:
            src, dst = Path(self.root, name), root / name
            if src.is_dir():
                shutil.copytree(src, dst, ignore=ignore)
            else:
                dst.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(src, dst)
        subprocess.run(
            ["npm", "ci", "--no-fund", "--no-audit"], cwd=root / "web", check=True
        )
        subprocess.run(["npm", "run", "build"], cwd=root / "web", check=True)
        binary = root / "readyrec"
        subprocess.run(
            [
                "go",
                "build",
                "-trimpath",
                f"-ldflags=-s -w -X main.version={self.metadata.version}",
                "-o",
                str(binary),
                "./cmd/readyrec",
            ],
            cwd=root,
            env=dict(os.environ, CGO_ENABLED="0", GOOS=sys.platform, GOARCH=goarch),
            check=True,
        )
        # The binary is built with CGO disabled and uses no Python ABI.
        if sys.platform == "darwin":
            target = f"macosx_12_0_{machine}"
        else:
            # CI checks the ELF file for a dynamic loader and dependencies.
            arch = "aarch64" if goarch == "arm64" else "x86_64"
            target = f"manylinux_2_17_{arch}"
        build_data["tag"] = f"py3-none-{target}"
        build_data["pure_python"] = False
        build_data["shared_scripts"] = {str(binary): "readyrec"}

    def finalize(self, version, build_data, artifact_path):
        self.stage.cleanup()

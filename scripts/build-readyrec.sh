#!/usr/bin/env bash
# 调用方按需准备 web/dist。本机与跨平台打包使用同一份版本号。
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(sed -n 's/^version = "\([^"]*\)"$/\1/p' pyproject.toml)
: "${version:?pyproject.toml 中缺少版本号}"
if [[ $1 == --version ]]; then
    printf 'readyrec %s\n' "$version"
    exit 0
fi
if [[ ! -s web/dist/index.html ]]; then
    # Spark checks can build without a console. Never reuse that binary as a release.
    version=dev
fi
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$1" ./cmd/readyrec

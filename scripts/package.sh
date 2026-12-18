#!/usr/bin/env bash
# 只打包本次构建的单机工具。集群作业、部署凭据和演示原件不进入 Lite 压缩包。
set -euo pipefail
cd "$(dirname "$0")/.."
export COPYFILE_DISABLE=1
release="readyrec-lite-$(go env GOOS)-$(go env GOARCH)"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/$release"
for name in readyrec readyrec-backup readyrec-refresh; do
  test -x "dist/$name"
  cp "dist/$name" "$work/$release/"
done
(
  cd "$work/$release"
  shasum -a 256 readyrec readyrec-backup readyrec-refresh > SHA256SUMS
  shasum -a 256 -c SHA256SUMS
)
tar -C "$work" -czf "$work/$release.tar.gz" "$release"
mv "$work/$release.tar.gz" dist/
cd dist
shasum -a 256 "$release.tar.gz" > "$release.tar.gz.sha256"
shasum -a 256 -c "$release.tar.gz.sha256"

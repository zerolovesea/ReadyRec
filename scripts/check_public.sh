#!/usr/bin/env bash
# 仅用于已同意 MovieLens 100K 研究条款的环境。原件和投影不进入发行包。
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
archive=${1:-"$work/ml-100k.zip"}
if [[ $# == 0 ]]; then
  curl -fsSL --retry 3 --max-time 120 https://files.grouplens.org/datasets/movielens/ml-100k.zip -o "$archive"
fi
python3 scripts/movielens.py "$archive" "$work/catalog.csv"
RR_TEST_CATALOG="$work/catalog.csv" go test -count=1 -v ./internal/warehouse -run '^TestMovieLens$'
if [[ -n ${RR_TEST_BINARY:-} ]]; then
  python3 scripts/check_release.py "$RR_TEST_BINARY" "$work/catalog.csv"
fi

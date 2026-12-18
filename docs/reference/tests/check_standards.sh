#!/usr/bin/env bash
# 只读检查现有设计资产。生成器在临时目录运行，避免覆盖尚未提交的契约变更。
set -euo pipefail
cd "$(dirname "$0")/.."
export PYTHONDONTWRITEBYTECODE=1
for module in examples/course_home examples/custom_go; do
  (
    cd "$module"
    unformatted="$(gofmt -l .)"
    if [[ -n "$unformatted" ]]; then
      printf '下列文件需要 gofmt 格式化\n%s\n' "$unformatted" >&2
      exit 1
    fi
    export CGO_ENABLED=0 GOPROXY=off
    go vet ./...
    go test -count=1 ./...
  )
done

ruff check --no-cache --select E4,E7,E9,F api models tests
bash -n tests/check_spark.sh
bash -n tests/check_standards.sh
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
mkdir "$scratch/api"
cp api/{generate_batch.py,readyrec.openapi.yaml,model-plan.schema.json} "$scratch/api/"
python3.12 "$scratch/api/generate_batch.py"
for asset in batch.openapi.yaml course-task.schema.json; do
  diff -u "api/$asset" "$scratch/api/$asset"
done
uv run tests/check_design.py
python3.12 -B -m unittest discover -s tests -p 'test_live.py' -v

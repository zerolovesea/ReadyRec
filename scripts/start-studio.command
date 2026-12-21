#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
expected=$(bash scripts/build-readyrec.sh --version)
if [[ ! -x dist/readyrec || ${RR_REBUILD:-0} == 1 ]] ||
    ! actual=$(dist/readyrec --version 2>/dev/null) || [[ $actual != "$expected" ]]; then
  mkdir -p dist
  (cd web && npm ci --no-audit --no-fund && npm run build)
  bash scripts/build-readyrec.sh dist/readyrec
fi
exec dist/readyrec "$@"

#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
if [[ ! -x dist/readyrec-studio || ${RR_REBUILD:-0} == 1 ]]; then
  mkdir -p dist
  (cd web && npm ci --no-audit --no-fund && npm run build)
  go build -trimpath -o dist/readyrec-studio ./cmd/readyrec-studio
fi
exec dist/readyrec-studio "$@"

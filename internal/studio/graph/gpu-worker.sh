#!/usr/bin/env bash
# Invoked only in an atomically staged, private attempt directory.
set -euo pipefail
umask 077
root="$HOME/.readyrec-studio-torch"
phase=$1 exchange=$2 weights=$3 train=$4 budget=$5
trap 'if [[ ! -f done ]]; then touch failed;fi' EXIT
exec 8>"$root/worker.lock"
flock -n 8
export OMP_NUM_THREADS=2 MKL_NUM_THREADS=2 CUDA_VISIBLE_DEVICES=0
if [[ $phase == predict ]]; then
    [[ $train =~ ^a_[a-f0-9]{32}$ && -f ../$train/done ]]
    ln "../$train/features.jsonl.gz" .
    ln "../$train/best.pt" .
    [[ $(sha256sum best.pt | cut -d' ' -f1) == "$weights" ]]
fi
[[ $(sha256sum features.jsonl.gz | cut -d' ' -f1) == "$exchange" && ! -f cancel ]]
timeout -k 15 "$budget" "$root/env/bin/python" -I -B runner.py "$phase" &
pid=$!
while kill -0 "$pid" 2>/dev/null; do
    if [[ -f cancel ]]; then
        kill -TERM "$pid" 2>/dev/null || true
        wait "$pid" || true
        exit 1
    fi
    sleep 1
done
wait "$pid"
[[ ! -f cancel && -s result.json && -s best.pt ]]
sha256sum best.pt | cut -d' ' -f1 > weights
if [[ $phase == predict ]]; then
    [[ "$(cat weights)" == "$weights" && -s predictions.jsonl.gz ]]
    sha256sum predictions.jsonl.gz | cut -d' ' -f1 > output
else
    [[ -s progress.json ]]
fi
touch done

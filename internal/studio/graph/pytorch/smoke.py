"""Exercise every registered architecture on a small, disjoint chronological fixture."""

from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))

import argparse
from collections import defaultdict
from contextlib import chdir, redirect_stdout
import gzip
import hashlib
import io
import json
import math
import tempfile

from models import _MODELS
from runner import encoded, run, save
from samples import MULTI, RETRIEVAL, ROW_TASKS, SCENE


def fixture(algorithm, *, epochs=1, ordinal=False):
    paired = algorithm in RETRIEVAL
    rec = algorithm not in ROW_TASKS
    regression = algorithm == "torch_regression"
    multi = algorithm in MULTI
    torch = dict(
        optimizer="adamw",
        scheduler="none",
        batch_size=64,
        embedding_dim=16,
        dropout=0.1,
        clip=1.0,
        patience=2,
        sequence_length=6,
        heads=2,
        layers=2,
        experts=2,
        temperature=0.1,
        amp=True,
        session_gap_minutes=30,
        secondary_version="secondary" if multi else "",
        secondary_weight=1.0,
        utility=0.5,
        scene_index=1 if algorithm in SCENE else -1,
        sampling="uniform" if paired else "observed",
    )
    params = dict(
        hidden=[16, 8],
        top_k=3 if rec else 0,
        pool=10 if rec else 0,
        group_limit=1 if rec else 0,
        timeout=900,
        epochs=epochs,
        learning_rate=0.001,
        l2=0.001,
        tolerance=0.0,
        threshold=0.0 if regression else 0.5,
        loss="mse" if regression else "bpr" if paired else "bce",
        positive_weight=0 if regression else 1,
        negative_ratio=2 if paired else 0,
        seed=42,
        intercept=True,
        routes=[],
        torch=torch,
    )
    rows = []
    for n in range(12):
        for user in range(24):
            split = "train" if n < 8 else "valid" if n < 10 else "test"
            item = (user + n * 5) % 17
            t = (n // 3 * 3600 + n * 120 + user) * 1_000_000
            label = float((n + user) % 3 > 0)
            row = dict(
                id=str(len(rows)),
                user=str(user + int(ordinal)),
                item=str(item + int(ordinal)),
                group=str(item % 5),
                time=t,
                known=t + 100,
                split=split,
                x=[n / 10, user % 2, item / 20],
                label=label if not regression else n / 5 + user % 2,
                weight=0.5 + user % 3,
            )
            if multi:
                row["secondary"] = label * float(item % 2)
            rows.append(row)
    payload = "".join(encoded(r) + "\n" for r in rows).encode()
    Path("features.jsonl.gz").write_bytes(gzip.compress(payload))
    request = dict(
        id="smoke",
        attempt=1,
        phase="train",
        config=dict(algorithm=algorithm, params=params),
        feature_digest=hashlib.sha256(payload).hexdigest(),
    )
    save("request.json", request)
    return request, rows


def exercise_cascade(request, rows, cpu_test):
    """Reuse the same checkpoint both as a recall route and as a downstream node."""
    algorithm = request["config"]["algorithm"]
    params = request["config"]["params"]
    seen = defaultdict(set)
    for row in rows:
        seen[row["user"]].add(row["item"])

    def score(stage):
        request["cascade"] = dict(stage=stage, external=stage != "recall")
        save("request.json", request)
        result = run("predict", cpu_test=cpu_test)
        if result.get("candidates") != request.get("candidate_digest"):
            raise ValueError("candidate digest missing or changed")
        by_subject = defaultdict(list)
        with gzip.open("predictions.jsonl.gz") as stream:
            for line in stream:
                item = json.loads(line)
                by_subject[item["subject"]].append(item)
        if (
            set(by_subject) != set(seen)
            or sum(map(len, by_subject.values())) != result["metrics"]["predictions"]
        ):
            raise ValueError("invalid cascade coverage")
        return by_subject

    recall = score("recall")
    if not any(len(batch) > params["top_k"] for batch in recall.values()):
        raise ValueError("recall truncated to standalone top K")
    catalogs = defaultdict(set)
    scenes = {}
    for r in rows:
        scene = r["x"][1] if algorithm in SCENE else 0
        scenes[r["user"]] = scene
        if r["split"] == "train":
            catalogs[scene].add(r["item"])

    # Reverse subject order, send empty, fully ineligible and mixed
    # shortlists. Include items outside this model's standalone output.
    catalog = {r["item"] for r in rows}
    pools = {}
    for n, (user, history) in enumerate(reversed(list(seen.items()))):
        unseen = sorted(catalog - history)
        pools[user] = [] if n == 0 else [min(history)] + ([] if n == 1 else unseen)
    path = Path("candidates.jsonl.gz")
    with gzip.open(path, "wt") as stream:
        for user, items in pools.items():
            stream.write(encoded(dict(subject=user, items=items)) + "\n")
    request["candidate_digest"] = hashlib.sha256(path.read_bytes()).hexdigest()
    ranked = score("rank")
    accepted = 0
    for user, batch in ranked.items():
        eligible = set(pools[user]) & catalogs[scenes[user]] - seen[user]
        live = [r for r in batch if r["rank"] > 0]
        declines = [r for r in batch if r["rank"] == -1]
        if (
            len(batch) != len(pools[user]) + int(not eligible)
            or [r["rank"] for r in live] != list(range(1, len(eligible) + 1))
            or {r["item"] for r in live} != eligible
            or any(
                r["reason"] != algorithm.upper() or not math.isfinite(r["score"])
                for r in live
            )
            or any(a["score"] < b["score"] for a, b in zip(live, live[1:]))
            or {r["item"] for r in declines} != set(pools[user]) - eligible
            or any(r["reason"] != "INELIGIBLE" or r["score"] != 0 for r in declines)
            or (
                not live
                and batch[0]
                != dict(subject=user, item="", rank=0, score=0, reason="NO_CANDIDATE")
            )
        ):
            raise ValueError("invalid shortlist scores or exclusions")
        accepted += len(live)
    return accepted


def exercise(algorithm, cpu_test):
    with tempfile.TemporaryDirectory(prefix="readyrec-smoke-") as tmp, chdir(tmp):
        request, rows = fixture(algorithm, ordinal=True)
        with redirect_stdout(io.StringIO()):
            result = run("train", cpu_test=cpu_test)
        if "test/loss" not in result["metrics"]:
            raise ValueError("test metric missing")
        if not cpu_test and result["metrics"]["gpu_memory_mb"] <= 0:
            raise ValueError("training did not allocate GPU memory")
        request["phase"] = "predict"
        save("request.json", request)
        inference = run("predict", cpu_test=cpu_test)
        if not cpu_test and inference["metrics"]["gpu_memory_mb"] <= 0:
            raise ValueError("inference did not allocate GPU memory")
        with gzip.open("predictions.jsonl.gz") as stream:
            outputs = [json.loads(line) for line in stream]
        if not all(math.isfinite(r["score"]) for r in outputs):
            raise ValueError("nonfinite prediction")
        extra = {}
        if algorithm in ROW_TASKS:
            if len(outputs) != len(rows) or {r["subject"] for r in outputs} != {
                r["id"] for r in rows
            }:
                raise ValueError("missing or duplicate row")
        else:
            if "test/ndcg@3" not in result["metrics"]:
                raise ValueError("missing ranking evaluation")
            for user in {r["user"] for r in rows}:
                history = {r["item"] for r in rows if r["user"] == user}
                predictions = [r for r in outputs if r["subject"] == user]
                groups = {int(r["item"]) % 5 for r in predictions if r["item"]}
                if not 0 < len(predictions) <= 3 or len(groups) != len(predictions):
                    raise ValueError("invalid group quotas")
                for rank, r in enumerate(predictions, start=1):
                    if r["rank"] != rank or r["item"] in history:
                        raise ValueError("invalid rank or seen item")
            extra["rescored"] = exercise_cascade(request, rows, cpu_test)
        print(
            encoded(
                dict(
                    algorithm=algorithm,
                    device=result["device"],
                    rows=len(outputs),
                    loss=result["metrics"]["test/loss"],
                    gpu_memory_mb=result["metrics"]["gpu_memory_mb"],
                    **extra,
                )
            ),
            flush=True,
        )


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("models", nargs="*")
    parser.add_argument("--cpu-test", action="store_true")
    args = parser.parse_args()
    for name in args.models or _MODELS:
        exercise(name, args.cpu_test)

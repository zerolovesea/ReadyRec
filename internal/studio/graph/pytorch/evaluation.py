"""Observed-distribution metrics and shared offline evaluation / batch scoring."""

from collections import Counter, defaultdict
import math

import numpy as np
import torch

from samples import FOLDS, SCENE, Profile, supervised


def weighted_auc(y, score, weight):
    """Mann–Whitney statistic, assigning half credit to tied scores."""
    _, bins = np.unique(score, return_inverse=True)
    pos = np.bincount(bins, weight * y)
    neg = np.bincount(bins, weight * (1 - y))
    total = pos.sum() * neg.sum()
    if not total:
        return None
    return np.dot(pos, neg.cumsum() - neg / 2) / total


def binary(y, logits, w, threshold):
    probability = torch.from_numpy(logits).sigmoid().numpy()
    decision = probability >= threshold
    tp, fp = w[decision & (y == 1)].sum(), w[decision & (y == 0)].sum()
    fn, tn = w[~decision & (y == 1)].sum(), w[~decision & (y == 0)].sum()
    total = w.sum()
    error = probability - y
    ece = (
        abs(np.bincount(np.minimum((probability * 10).astype(int), 9), error * w)).sum()
        / total
    )
    loss = np.average(np.logaddexp(0, (1 - 2 * y) * logits), weights=w)
    metrics = dict(
        loss=loss,
        logloss=loss,
        tp=tp,
        fp=fp,
        fn=fn,
        tn=tn,
        accuracy=(tp + tn) / total,
        precision=tp / (tp + fp) if tp + fp else 0,
        recall=tp / (tp + fn) if tp + fn else 0,
        f1=2 * tp / (2 * tp + fp + fn) if 2 * tp + fp + fn else 0,
        brier=np.average(error**2, weights=w),
        ece=ece,
    )
    auc = weighted_auc(y, logits, w)
    if auc is not None:
        metrics["auc"] = auc
    return metrics


def regression(y, prediction, weight, params):
    error = np.abs(y - prediction)
    mse = np.average(error**2, weights=weight)
    mae = np.average(error, weights=weight)
    objective = params["loss"]
    loss = mse if objective == "mse" else mae
    if objective == "huber":
        delta = params["huber"]
        loss = np.average(
            np.where(error <= delta, error**2 / 2, delta * (error - delta / 2)),
            weights=weight,
        )
    metrics = dict(loss=loss, mae=mae, mse=mse, rmse=math.sqrt(mse))
    variance = np.average((y - np.average(y, weights=weight)) ** 2, weights=weight)
    if variance > 0:
        metrics["r2"] = 1 - mse / variance
    return metrics


def group_auc(y, score, w, users):
    indices = defaultdict(list)
    for i, user in enumerate(users):
        indices[user].append(i)
    invalid = count = value = 0
    for ix in indices.values():
        metric = weighted_auc(y[ix], score[ix], w[ix])
        if metric is None:
            invalid += 1
        else:
            value += metric * len(ix)
            count += len(ix)
    out = {"gauc_excluded": invalid}
    if count:
        out["gauc"] = value / count
    return out


def prefixed(prefix, metrics):
    return {f"{prefix}/{key}": float(value) for key, value in metrics.items()}


def observed(features, batch, logits, prefix, *, details=False):
    """Unsampled, non-class-reweighted validation and test metrics."""
    y = batch["y"].double().numpy()
    w = batch["weight"].double().numpy()
    scores = logits.double().numpy()
    if not np.isfinite(scores).all() or y.shape != scores.shape:
        raise ValueError("invalid observed scores")
    if features.algorithm == "torch_regression":
        return prefixed(prefix, regression(y[:, 0], scores[:, 0], w, features.params))
    result, losses, coefficients = {}, [], []
    threshold = features.params["threshold"]
    for j in range(y.shape[1]):
        mask = batch["mask"][:, j].bool().numpy()
        metrics = dict(labeled=mask.sum(), maturity=mask.mean())
        if mask.any():
            metrics.update(binary(y[mask, j], scores[mask, j], w[mask], threshold))
            losses.append(metrics["loss"])
            coefficients.append(1 if j == 0 else features.opts["secondary_weight"])
            if features.rec and details:
                metrics.update(
                    group_auc(
                        y[mask, j],
                        scores[mask, j],
                        w[mask],
                        batch["metric_group"].numpy()[mask],
                    )
                )
        result.update(prefixed(prefix if j == 0 else prefix + "/secondary", metrics))
    if features.algorithm in SCENE and details:
        scene = batch["scene"].numpy()
        for s in np.unique(scene):
            mask = scene == s
            values = binary(y[mask, 0], scores[mask, 0], w[mask], threshold)
            values.update(rows=mask.sum())
            result.update(prefixed(f"{prefix}/scene_{s}", values))
    result[prefix + "/primary_loss"] = result[prefix + "/loss"]
    result[prefix + "/loss"] = float(np.average(losses, weights=coefficients))
    return result


@torch.inference_mode()
def score(model, batch, device, size):
    model.eval()
    values = []
    for i in range(0, len(batch["x"]), size):
        part = {
            k: t[i : i + size].to(device)
            for k, t in batch.items()
            if k not in {"weight", "y", "mask", "metric_group"}
        }
        values.append(model(part)["logits"].float().cpu())
    result = torch.cat(values)
    if not torch.isfinite(result).all():
        raise ValueError("nonfinite prediction")
    return result


def queries(features, prior, targets):
    history = defaultdict(lambda: Profile(features.width))
    by_key = {}
    # One decision per subject × scene at the fold boundary. No held-out
    # label or held-out feature value enters a query or candidate vector.
    if targets is not None:
        now = targets[0].time
        for r in targets:
            by_key[r.user, r.scene] = now
    else:
        now = max(r.known for r in prior) + 1
        latest = {r.user: r.scene for r in prior}
        by_key = {(u, s): now for u, s in latest.items()}
    for r in prior:
        key = r.user, r.scene
        if r.weight > 0 and r.known < now and key in by_key:
            history[key].add(r)
    return [(u, s, history[u, s], t) for (u, s), t in by_key.items()]


@torch.inference_mode()
def retrieve(model, features, requests, device, pools=None):
    """Exact, bounded-block retrieval. Only joint training reranks the pool."""
    model.eval()
    articles = sorted(features.catalog[0])
    idx = {i: j for j, i in enumerate(articles)}
    keys = {
        "item": torch.tensor([features.items[i] for i in articles], device=device),
        "group": torch.tensor(
            [features.groups[features.group_for[0, i]] for i in articles], device=device
        ),
    }
    generative = features.algorithm == "torch_generative"
    catalog = None if generative else model.catalog(keys).float()
    pool = min(features.params["pool"], len(articles))
    size = min(256, features.opts["batch_size"])
    for offset in range(0, len(requests), size):
        chunk = requests[offset : offset + size]
        samples = [features.example(u, s, p, "", "", None, t) for u, s, p, t in chunk]
        batch = {k: v.to(device) for k, v in features.tensors(samples).items()}
        q = model.query(batch).float()
        if pools is not None:
            # Keep one query encoding per subject (not per pair). The
            # supplied shortlist may contain items outside our own top K.
            choices = [pools[u] for u, _, _, _ in chunk]
            rows = [n for n, items in enumerate(choices) for _ in items]
            cols = [idx[item] for items in choices for item in items]
            raw = iter(())
            if cols:
                if generative:
                    values = q[rows, keys["item"][cols]]
                elif features.algorithm == "torch_joint":
                    values = model.rank(q[rows], catalog[cols])[:, 0]
                else:
                    values = (q[rows] * catalog[cols]).sum(-1)
                if not torch.isfinite(values).all():
                    raise ValueError("nonfinite shortlist score")
                raw = iter(values.tolist())
            for request, items in zip(chunk, choices):
                yield request, [(i, next(raw)) for i in items]
            continue
        scores = q[:, keys["item"]] if generative else q @ catalog.T
        if not torch.isfinite(scores).all():
            raise ValueError("nonfinite retrieval score")
        mask = [
            (n, idx[i])
            for n, (_, _, p, _) in enumerate(chunk)
            for i in p.seen
            if i in idx
        ]
        if mask:
            row, col = zip(*mask)
            scores[list(row), list(col)] = -torch.inf
        # Stable sort uses ascending item key when logits tie.
        take = torch.argsort(scores, descending=True, stable=True)[:, :pool]
        raw = scores.gather(1, take)
        if features.algorithm == "torch_joint":
            paired = q[:, None, :].expand(-1, pool, -1).reshape(-1, q.size(-1))
            refined = model.rank(paired, catalog[take.flatten()]).reshape_as(raw)
            if not torch.isfinite(refined).all():
                raise ValueError("invalid joint rank score")
            raw = refined.masked_fill(raw.isneginf(), -torch.inf)
        for request, indexes, values in zip(chunk, take.tolist(), raw.tolist()):
            yield (
                request,
                [(articles[i], v) for i, v in zip(indexes, values) if math.isfinite(v)],
            )


def rerank(model, features, requests, device, pools=None):
    size = features.opts["batch_size"]
    for offset in range(0, len(requests), 64):
        chunk = requests[offset : offset + 64]
        choices, examples = [], []
        for u, s, p, t in chunk:
            items = features.candidates(p, s) if pools is None else pools[u]
            choices.append(items)
            for i in items:
                g = features.group_for[s, i]
                examples.append(
                    features.example(u, s, p, i, g, features.catalog[s][i], t)
                )
        if examples:
            probabilities = score(
                model, features.tensors(examples), device, size
            ).sigmoid()
            result = probabilities[:, 0]
            if probabilities.size(1) == 2:
                weight = features.opts["utility"]
                result = (1 - weight) * result + weight * probabilities[:, 1]
            values = iter(result.tolist())
        for request, items in zip(chunk, choices):
            yield request, [(i, next(values)) for i in items]


def rankings(model, features, prior, targets, device):
    requests = queries(features, prior, targets)
    method = retrieve if features.paired else rerank
    for (user, scene, profile, _), candidates in method(
        model, features, requests, device
    ):
        groups = Counter()
        result = []
        for item, value in sorted(candidates, key=lambda v: -v[1]):
            group = features.group_for[scene, item]
            if group and groups[group] >= features.params["group_limit"]:
                continue
            groups[group] += 1
            result.append((item, value))
            if len(result) == features.params["top_k"]:
                break
        yield (user, scene), profile, result


def ranking_metrics(model, features, prior, targets, device):
    positives = defaultdict(set)
    for r in targets:
        if r.weight > 0 and r.y[0] == 1:
            positives[r.user, r.scene].add(r.item)
    k = features.params["top_k"]
    values = Counter()
    covered = set()
    counts = Counter(subjects=0, excluded=0, cold=0, no_positives=0, empty=0)
    for key, profile, result in rankings(model, features, prior, targets, device):
        items = positives[key]
        if not items:
            counts["no_positives"] += 1
            continue
        catalog = features.catalog.get(key[1], {})
        eligible = {i for i in items if i in catalog and i not in profile.seen}
        counts["excluded"] += len(items) - len(eligible)
        if not eligible:
            continue
        counts["subjects"] += 1
        counts["cold"] += not profile.count
        counts["empty"] += not result
        covered.update(i for i, _ in result)
        hits = [rank for rank, (i, _) in enumerate(result, 1) if i in eligible]
        best = min(k, len(eligible))
        dcg = sum(1 / math.log2(rank + 1) for rank in hits)
        ideal = sum(1 / math.log2(rank + 1) for rank in range(1, best + 1))
        values["recall"] += len(hits) / len(eligible)
        values["hr"] += bool(hits)
        values["mrr"] += 1 / hits[0] if hits else 0
        values["ndcg"] += dcg / ideal
        values["map"] += sum(i / rank for i, rank in enumerate(hits, 1)) / best
    result = dict(counts)
    if counts["subjects"]:
        result.update(
            {
                f"{name}@{k}": value / counts["subjects"]
                for name, value in values.items()
            }
        )
        result["coverage"] = len(covered) / len(features.items)
    return result


def evaluate(model, features, folds, device):
    """The test fold is first handed to a scorer after the best model reloads."""
    result = {}
    prior = folds["train"]
    for split in ("valid", "test"):
        rows = folds[split]
        batch, _ = supervised(features, rows, prior)
        logits = score(model, batch, device, features.opts["batch_size"])
        result.update(observed(features, batch, logits, split, details=True))
        if features.rec:
            result.update(
                prefixed(split, ranking_metrics(model, features, prior, rows, device))
            )
        prior = prior + rows
    return result


def cascade_rankings(model, features, rows, device, pools):
    """Return the full node pool. Spark owns final list length and group limits."""
    requests = queries(features, rows, None)
    eligible, declined = None, {}
    if pools is not None:
        eligible = {}
        for user, scene, profile, _ in requests:
            catalog = features.catalog.get(scene, {})
            eligible[user], declined[user] = [], []
            for i in pools[user]:
                target = (
                    eligible if i in catalog and i not in profile.seen else declined
                )
                target[user].append(i)
    method = retrieve if features.paired else rerank
    for (user, _, _, _), scores in method(model, features, requests, device, eligible):
        if eligible is not None and [i for i, _ in scores] != eligible[user]:
            raise ValueError("shortlist scores do not match the eligible candidates")
        # Stable ties retain the upstream order. Each excluded input is
        # accounted for separately so Spark can detect a missing score.
        result = sorted(scores, key=lambda pair: -pair[1])
        yield user, result, declined.get(user, ())


def predict(model, features, folds, device, *, cascade=False, pools=None):
    rows = [r for fold in FOLDS for r in folds[fold]]
    if features.rec:
        if cascade:
            results = cascade_rankings(model, features, rows, device, pools)
        else:
            results = (
                (u, items, ())
                for (u, _), _, items in rankings(model, features, rows, None, device)
            )
        for user, result, rejected in results:
            if not result:
                yield dict(
                    subject=user, item="", rank=0, score=0.0, reason="NO_CANDIDATE"
                )
            for i, (item, value) in enumerate(result, 1):
                yield dict(
                    subject=user,
                    item=item,
                    rank=i,
                    score=value,
                    reason=features.algorithm.upper(),
                )
            for item in rejected:
                yield dict(
                    subject=user, item=item, rank=-1, score=0.0, reason="INELIGIBLE"
                )
        return
    batch = features.tensors([{"x": r.x} for r in rows])
    logits = score(model, batch, device, features.opts["batch_size"])
    if features.algorithm != "torch_regression":
        logits = logits.sigmoid()
    for row, value in zip(rows, logits[:, 0].tolist()):
        yield dict(subject=row.id, item="", rank=1, score=value, reason="PREDICTION")

"""Frozen Spark exchanges, as-of profiles, and deterministic training examples."""

from bisect import insort
from collections import Counter, defaultdict
from dataclasses import dataclass
import gzip
import hashlib
import json
import math
from pathlib import Path
import random
import re

import numpy as np
import torch


ROW_TASKS = {"torch_mlp", "torch_regression"}
MULTI = {
    "torch_shared_bottom",
    "torch_mmoe",
    "torch_ple",
    "torch_esmm",
    "torch_stem",
    "torch_hinet",
}
SCENE = {"torch_multiscene", "torch_hinet"}
RETRIEVAL = {
    "torch_dot",
    "torch_two_tower",
    "torch_youtube_dnn",
    "torch_gru4rec",
    "torch_sasrec",
    "torch_bert4rec",
    "torch_hgru",
    "torch_hstu",
    "torch_generative",
    "torch_llm4rec",
    "torch_joint",
}
SEQUENTIAL = RETRIEVAL | {"torch_din", "torch_dien", "torch_dnn"}
FOLDS = ("train", "valid", "test")
HOUR = 3_600_000_000


@dataclass(slots=True)
class Event:
    id: str
    user: str
    item: str
    group: str
    time: int
    known: int
    x: np.ndarray
    y: tuple
    weight: float
    scene: float = 0


def read_features(config):
    """Validate chronological folds or an explicit subject-disjoint snapshot."""
    algorithm = config["algorithm"]
    opts = config["params"]["torch"]
    snapshot = config.get("split_mode") == "snapshot"
    if snapshot and algorithm not in ROW_TASKS:
        raise ValueError("snapshot split requires a single-target row model")
    snapshot_times = None
    subjects = set()
    folds = {name: [] for name in FOLDS}
    ids = set()
    width = None
    with gzip.open("features.jsonl.gz", "rb") as source:
        for line in source:
            record = json.loads(line)
            if record["id"] in ids:
                raise ValueError("duplicate sample ID")
            ids.add(record["id"])
            if not all(
                isinstance(record[k], str) for k in ("id", "user", "item", "group")
            ):
                raise ValueError("invalid identity encoding")
            if not record["id"] or (
                algorithm not in ROW_TASKS and not (record["user"] and record["item"])
            ):
                raise ValueError("missing sample, subject or item key")
            t, known = record["time"], record["known"]
            if type(t) is not int or type(known) is not int or known < t:
                raise ValueError("invalid event or maturity time")
            if snapshot:
                # Spark assigns folds before transfer. Do not invent an ordering
                # between subjects observed at the same feature and label dates.
                if record["item"] or record["group"]:
                    raise ValueError("snapshot requires empty item and group")
                if snapshot_times is None:
                    snapshot_times = (t, known)
                elif snapshot_times != (t, known):
                    raise ValueError(
                        "snapshot requires common event and maturity times"
                    )
                subject = record["user"] or record["id"]
                if subject in subjects:
                    raise ValueError("duplicate snapshot subject")
                subjects.add(subject)
                record["user"] = subject
            x = np.asarray(record["x"], dtype=np.float64)
            if width is None:
                width = x.size
            if not 1 <= width <= 32 or x.shape != (width,) or not np.isfinite(x).all():
                raise ValueError("invalid feature vector")
            weight = float(record["weight"])
            if not math.isfinite(weight) or weight < 0:
                raise ValueError("invalid sample weight")
            y = (float(record["label"]),)
            if algorithm in MULTI:
                secondary = record.get("secondary")
                y += (None if secondary is None else float(secondary),)
                if algorithm == "torch_esmm" and y == (0, 1):
                    raise ValueError("ESMM requires conversion to imply click")
            if not math.isfinite(y[0]) or (
                algorithm != "torch_regression"
                and any(v not in (0, 1, None) for v in y)
            ):
                raise ValueError("invalid task label")
            scene = 0
            if algorithm in SCENE:
                index = opts["scene_index"]
                if not 0 <= index < width:
                    raise ValueError("scene column out of range")
                # Spark's categorical hash is a discrete fraction in [0, 1).
                scene = float(x[index])
            event = Event(
                record["id"],
                record["user"],
                record["item"],
                record["group"],
                t,
                known,
                x,
                y,
                weight,
                scene,
            )
            folds[record["split"]].append(event)
    previous = None
    for rows in folds.values():
        if not any(r.weight > 0 for r in rows):
            raise ValueError("each split requires positive sample mass")
        rows.sort(key=lambda r: (r.time, r.id))
        if (
            not snapshot
            and previous
            and (
                previous[-1].time >= rows[0].time
                or max(r.known for r in previous) > rows[0].time
            )
        ):
            raise ValueError("event or label crosses split boundary")
        previous = rows
    return folds


def exchange_digest(folds):
    """Bind the sample payload independently of partition order and gzip metadata."""
    digest = hashlib.sha256()
    for split in FOLDS:
        for r in folds[split]:
            fields = [
                split,
                r.id,
                r.user,
                r.item,
                r.group,
                r.time,
                r.known,
                r.y,
                r.weight,
            ]
            digest.update(json.dumps(fields, separators=(",", ":")).encode("utf-8"))
            digest.update(r.x.astype(">f8", copy=False).tobytes())
    return digest.hexdigest()


def read_candidates(folds, pool, digest):
    """Read exactly one bounded, ordered Spark shortlist per frozen subject."""
    users = set()
    items = {}
    for split in FOLDS:
        for r in folds[split]:
            users.add(r.user)
            items[r.item] = r.item
    path = Path("candidates.jsonl.gz")
    if (
        not isinstance(digest, str)
        or not re.fullmatch(r"[0-9a-f]{64}", digest)
        or path.is_symlink()
        or not path.is_file()
        or path.stat().st_size > 64 * 1024 * 1024
        or type(pool) is not int
        or not 1 <= pool <= 100
    ):
        raise ValueError("invalid candidate exchange")

    def parse_pairs(pairs):
        if len(pairs) != 2 or {k for k, _ in pairs} != {"subject", "items"}:
            raise ValueError("invalid candidate fields")
        return dict(pairs)

    ordinal = re.compile(r"[1-9][0-9]{0,5}")
    result = {}
    with path.open("rb") as compressed:
        if hashlib.file_digest(compressed, "sha256").hexdigest() != digest:
            raise ValueError("candidate digest mismatch")
        compressed.seek(0)
        with gzip.GzipFile(fileobj=compressed) as source:
            while line := source.readline(4097):
                if len(line) > 4096:
                    raise ValueError("oversized candidate row")
                row = json.loads(line, object_pairs_hook=parse_pairs)
                if type(row) is not dict:
                    raise ValueError("invalid candidate row")
                user, choices = row["subject"], row["items"]
                if (
                    type(user) is not str
                    or not ordinal.fullmatch(user)
                    or user not in users
                    or user in result
                ):
                    raise ValueError("invalid or repeated candidate subject")
                # The exchange dictionary covers all folds. Known keys that
                # lack a training profile are declined later, per query.
                if (
                    type(choices) is not list
                    or len(choices) > pool
                    or any(
                        type(i) is not str or not ordinal.fullmatch(i) or i not in items
                        for i in choices
                    )
                    or len(set(choices)) != len(choices)
                ):
                    raise ValueError("invalid, oversized or duplicate candidate list")
                result[user] = [items[i] for i in choices]
    if result.keys() != users:
        raise ValueError("incomplete candidate subject coverage")
    return result


class Profile:
    """Known observations for one subject or one training item."""

    def __init__(self, width):
        self.x = np.zeros(width)
        self.count = self.positive = 0
        self.seen = set()
        self.groups = Counter()
        self.likes = Counter()
        self.history = []

    def add(self, row, subject=True):
        self.x += row.x
        self.count += 1
        self.positive += row.y[0] == 1
        if subject:
            self.seen.add(row.item)
            self.groups[row.group] += 1
            if row.y[0] == 1:
                self.likes[row.group] += 1
                # Arrival order can differ from the event-time order.
                insort(self.history, (row.time, row.id, row.item))

    def mean(self):
        return self.x / max(self.count, 1)

    def ranking_x(self, article, group):
        user, item = self.mean(), article.mean()
        prefix = (
            (self.positive + 1) / (self.count + 2),
            (article.positive + 1) / (article.count + 2),
            (self.likes[group] + 1) / (self.groups[group] + 2),
            math.log1p(article.count),
            math.log1p(self.groups[group]),
        )
        return np.concatenate((prefix, user, item, user * item))


def vocabulary(values):
    # Reserve 0 for padding, 1 for unknown keys.
    return {v: i for i, v in enumerate(sorted(set(values)), start=2)}


class Features:
    """Train-only dictionaries and catalog, plus the frozen numerical transform."""

    def __init__(self, config, training):
        self.algorithm = config["algorithm"]
        self.params = config["params"]
        self.opts = self.params["torch"]
        self.rec = self.algorithm not in ROW_TASKS
        self.paired = self.algorithm in RETRIEVAL
        self.width = training[0].x.size
        active = [r for r in training if r.weight > 0]
        self.users = vocabulary(r.user for r in active)
        self.items = vocabulary(r.item for r in active)
        self.groups = vocabulary(r.group for r in active)
        self.scenes = vocabulary(r.scene for r in active)
        if self.algorithm in SCENE and not 2 <= len(self.scenes) <= 64:
            raise ValueError("expected 2–64 distinct training scenes")
        self.sizes = {
            "users": len(self.users) + 2,
            "items": len(self.items) + 2,
            "groups": len(self.groups) + 2,
            "scenes": len(self.scenes) + 2,
            "features": self.width
            if not self.rec or self.paired
            else 5 + 3 * self.width,
            "tasks": 2 if self.algorithm in MULTI else 1,
        }
        self.group_for = {}
        self.catalog = defaultdict(dict)
        if self.rec:
            for r in active:
                key = (r.scene, r.item)
                if self.group_for.setdefault(key, r.group) != r.group:
                    raise ValueError("unstable item group in training catalog")
                articles = self.catalog[r.scene]
                if r.item not in articles:
                    articles[r.item] = Profile(self.width)
                articles[r.item].add(r, subject=False)
        if self.algorithm == "torch_generative":
            # Only training items get codes. With no grouping signal, partition
            # the ordered vocabulary into deterministic, near-square ID blocks.
            items = sorted(self.items, key=self.items.get)
            codes = [self.groups[self.group_for[0, i]] for i in items]
            if len(set(codes)) == 1:
                width = math.ceil(math.sqrt(len(items)))
                codes = [i // width for i in range(len(items))]
            self.sizes["item_codes"] = codes
        self.popular = {
            scene: sorted(
                (k for k, v in articles.items() if v.positive),
                key=lambda k: (-articles[k].positive, k),
            )
            for scene, articles in self.catalog.items()
        }
        self.mean = self.scale = None

    def frozen(self):
        return dict(
            sizes=self.sizes,
            users=self.users,
            items=self.items,
            scenes=self.scenes,
            groups=self.groups,
            mean=self.mean,
            scale=self.scale,
        )

    def restore(self, state):
        self.mean, self.scale = state["mean"], state["scale"]
        if self.frozen() != state:
            raise ValueError("feature dictionary changed")

    def standardize(self, x, weights=None):
        if weights is not None:
            mean = np.average(x, axis=0, weights=weights)
            scale = np.sqrt(np.average(np.square(x - mean), axis=0, weights=weights))
            self.mean = mean.tolist()
            self.scale = np.where(scale > 1e-12, scale, 1.0).tolist()
        result = ((x - self.mean) / self.scale).astype(np.float32)
        if not np.isfinite(result).all():
            raise ValueError("nonfinite standardized feature")
        return torch.from_numpy(result)

    def sequences(self, history, now):
        length = self.opts["sequence_length"]

        def encode(events):
            return [0] * (length - len(events)) + [
                self.items.get(e[2], 1) for e in events
            ]

        if self.algorithm == "torch_hstu":
            prefix = history[-length:]
            return {
                "history": encode(prefix),
                "history_time": [0] * (length - len(prefix)) + [e[0] for e in prefix],
            }
        if self.algorithm != "torch_hgru":
            return {"history": encode(history[-length:])}
        # Keep the current prefix separate from up to four complete sessions.
        gap = self.opts["session_gap_minutes"] * 60_000_000
        sessions = [[]]
        later, count = now, 4
        for event in reversed(history):
            if later - event[0] > gap:
                if len(sessions) == count + 1:
                    break
                sessions.append([])
            if len(sessions[-1]) < length:
                sessions[-1].append(event)
            later = event[0]
        completed = ([[]] * (count + 1 - len(sessions))) + sessions[:0:-1]
        return {
            "history": encode(sessions[0][::-1]),
            "sessions": [encode(s[::-1]) for s in completed],
            "gap": (now - history[-1][0]) / HOUR if history else 0.0,
            "session_gaps": [(now - s[0][0]) / HOUR if s else 0.0 for s in completed],
        }

    def example(self, user, scene, profile, item, group, article, now):
        value = profile.mean() if self.paired else profile.ranking_x(article, group)
        out = {
            "x": value,
            "user": self.users.get(user, 1),
            "item": self.items.get(item, 1),
            "group": self.groups.get(group, 1),
            "scene": self.scenes.get(scene, 1),
        }
        if self.algorithm in SEQUENTIAL:
            out.update(self.sequences(profile.history, now))
        return out

    def tensors(self, examples, fit=False):
        batch = {}
        for k in examples[0]:
            values = [e[k] for e in examples]
            if k == "x":
                w = [e["weight"] for e in examples] if fit else None
                batch[k] = self.standardize(np.stack(values), w)
            else:
                floating = k in {"y", "weight", "mask", "gap", "session_gaps"}
                batch[k] = torch.tensor(
                    values, dtype=torch.float32 if floating else torch.long
                )
                if floating and not torch.isfinite(batch[k]).all():
                    raise ValueError("nonfinite sample tensor")
        return batch

    def candidates(self, profile, scene):
        """Reciprocal rank fusion, with independent popular and content quotas."""
        pool = self.params["pool"]
        popular = [i for i in self.popular.get(scene, ()) if i not in profile.seen]
        likes = profile.likes
        content = [
            i
            for i in popular
            if self.group_for[scene, i] and likes[self.group_for[scene, i]]
        ]
        content.sort(key=lambda i: -likes[self.group_for[scene, i]])
        scores = Counter()
        for route in (popular[: min(30, pool)], content[: min(50, pool)]):
            for rank, i in enumerate(route, 1):
                scores[i] += 1 / (60 + rank)
        return sorted(scores, key=lambda i: (-scores[i], i))[:pool]


def sample_controls(row, seen, articles, params):
    """Weighted sampling without replacement from the as-of training catalog."""
    seed = hashlib.sha256(f"{params['seed']}:{row.id}".encode()).digest()
    rng = random.Random(seed)
    pool = [i for i in articles if i != row.item and i not in seen]
    n = min(len(pool), params["negative_ratio"])
    if params["torch"]["sampling"] == "uniform":
        return rng.sample(pool, n)
    counts = [articles[i].positive + 1 for i in pool]
    result = []
    for _ in range(n):
        ix = rng.choices(range(len(pool)), weights=counts)[0]
        result.append(pool.pop(ix))
        counts.pop(ix)
    return result


def supervised(features, rows, prior=(), *, training=False):
    """Fit sees only training rows. Holdouts keep the observed distribution."""
    active = [r for r in rows if r.weight > 0]
    known = sorted(
        (r for source in (prior, active) for r in source if r.weight > 0),
        key=lambda r: (r.known, r.time, r.id),
    )
    cursor = 0
    profiles = defaultdict(lambda: Profile(features.width))
    articles = defaultdict(dict)
    examples, pairs = [], []
    stats = Counter()
    targets = defaultdict(set)
    if training and features.paired:
        for r in active:
            if r.y[0] == 1:
                targets[r.user, r.time].add(r.item)
    for r in active:
        if features.rec:
            while cursor < len(known) and known[cursor].known < r.time:
                past = known[cursor]
                cursor += 1
                profiles[past.user, past.scene].add(past)
                if training:
                    catalog = articles[past.scene]
                    if past.item not in catalog:
                        catalog[past.item] = Profile(features.width)
                    catalog[past.item].add(past, subject=False)
            profile = profiles[r.user, r.scene]
            catalog = (
                articles[r.scene] if training else features.catalog.get(r.scene, {})
            )
            article = catalog.get(r.item) or Profile(features.width)
            e = features.example(
                r.user, r.scene, profile, r.item, r.group, article, r.time
            )
        else:
            e = {"x": r.x}
        e.update(
            y=[0 if y is None else y for y in r.y],
            mask=[y is not None for y in r.y],
            weight=r.weight,
        )
        examples.append(e)
        if training and features.paired and r.y[0] == 1:
            stats["positives"] += 1
            # Multiple purchases at one instant share the same query. Neither
            # another target in that basket nor a previously seen item is a control.
            blocked = profile.seen | targets[r.user, r.time]
            controls = sample_controls(r, blocked, catalog, features.params)
            if not controls:
                stats["empty_groups"] += 1
            for item in controls:
                pairs.append(
                    (
                        len(examples) - 1,
                        features.items[item],
                        features.groups[features.group_for[r.scene, item]],
                    )
                )
    batch = features.tensors(examples, fit=training)
    if not training and features.rec:
        # Model OOV embeddings share one index, but distinct held-out subjects
        # must not be collapsed into a single GAUC group.
        groups = {}
        batch["metric_group"] = torch.tensor(
            [groups.setdefault((r.user, r.scene), len(groups)) for r in active]
        )
    if training:
        if features.algorithm in SCENE:
            stats.update(
                Counter(f"scene_{features.scenes[r.scene]}/rows" for r in active)
            )
        if features.paired:
            if not pairs:
                raise ValueError("no eligible training pairs")
            stats.update(pairs=len(pairs), actual_ratio=len(pairs) / stats["positives"])
            batch = {k: t[[i[0] for i in pairs]] for k, t in batch.items()}
            batch["negative_item"] = torch.tensor([i[1] for i in pairs])
            batch["negative_group"] = torch.tensor([i[2] for i in pairs])
        elif features.algorithm != "torch_regression":
            for j in range(features.sizes["tasks"]):
                if {r.y[j] for r in active if r.y[j] is not None} != {0, 1}:
                    raise ValueError(
                        "each binary head requires both observed classes in training"
                    )
            positive = [i for i, r in enumerate(active) if 1 in r.y]
            negative = [i for i, r in enumerate(active) if 1 not in r.y]
            ratio = features.params["negative_ratio"]
            if ratio and len(negative) > ratio * len(positive):
                seed = features.params["seed"]
                negative.sort(
                    key=lambda i: hashlib.sha256(
                        f"{seed}:{active[i].id}".encode()
                    ).digest()
                )
                negative = negative[: ratio * len(positive)]
                batch = {k: t[sorted(positive + negative)] for k, t in batch.items()}
            stats.update(
                positives=len(positive),
                negatives=len(negative),
                actual_ratio=len(negative) / len(positive),
            )
    return batch, dict(stats)

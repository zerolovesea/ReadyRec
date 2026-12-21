"""Spark shortlist exchange and per-candidate scoring against frozen checkpoints."""

from contextlib import chdir, redirect_stdout
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import unittest

import torch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import evaluation
import runner
import samples
import smoke


def exchange(records):
    path = Path("candidates.jsonl.gz")
    with gzip.open(path, "wt") as stream:
        for record in records:
            stream.write(
                (record if isinstance(record, str) else runner.encoded(record)) + "\n"
            )
    return hashlib.sha256(path.read_bytes()).hexdigest()


def empty_lists(rows):
    return [dict(subject=user, items=[]) for user in sorted({r["user"] for r in rows})]


class CascadeTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.addClassCleanup(torch.set_num_threads, torch.get_num_threads())
        torch.set_num_threads(1)
        cls.addClassCleanup(os.umask, os.umask(0o077))

    def setUp(self):
        self.enterContext(chdir(self.enterContext(tempfile.TemporaryDirectory())))

    def test_only_predictions_may_bind_an_external_shortlist(self):
        for algorithm in ("torch_mlp", "torch_two_tower"):
            request, rows = smoke.fixture(algorithm, ordinal=True)
            folds = samples.read_features(request["config"])
            features = samples.Features(request["config"], folds["train"])
            request.update(cascade={"stage": "coarse", "external": True})
            request["candidate_digest"] = exchange(empty_lists(rows))
            with self.assertRaisesRegex(ValueError, "cascade stage"):
                runner.cascade_inputs(request, features, folds)
            request["phase"] = "predict"
            if not features.rec:
                with self.assertRaisesRegex(ValueError, "cascade stage"):
                    runner.cascade_inputs(request, features, folds)
                continue
            for stage in ("coarse", "rank", "rerank"):
                request["cascade"]["stage"] = stage
                self.assertEqual(
                    len(runner.cascade_inputs(request, features, folds)), 24
                )
            for node in (
                {"stage": "recall", "external": True},
                {"stage": "coarse", "external": False},
                {"stage": "rank", "external": 1},
                {"stage": "unknown", "external": False},
                {},
                None,
            ):
                request["cascade"] = node
                with self.assertRaisesRegex(ValueError, "cascade stage"):
                    runner.cascade_inputs(request, features, folds)
            del request["cascade"]
            with self.assertRaisesRegex(ValueError, "unexpected"):
                runner.cascade_inputs(request, features, folds)

    def test_shortlist_rejects_tampering_missing_or_extra_keys_and_bad_ordinals(self):
        request, rows = smoke.fixture("torch_sasrec", ordinal=True)
        folds = samples.read_features(request["config"])
        pools = empty_lists(rows)
        sha = exchange(pools)
        exchange([pools[1], *pools[1:]])
        with self.assertRaisesRegex(ValueError, "digest mismatch"):
            samples.read_candidates(folds, 2, sha)
        for bad in (
            pools[1:],
            [pools[1], *pools[1:]],
            [dict(subject="25", items=[]), *pools],
            [dict(pools[0], extra=3), *pools[1:]],
            ['{"subject":"1","items":[],"items":[]}', *pools[1:]],
            [" " * 4100 + runner.encoded(pools[0]), *pools[1:]],
        ):
            with self.assertRaises(ValueError):
                samples.read_candidates(folds, 2, exchange(bad))
        for bad_items in (
            None,
            "1",
            ["1", "1"],
            ["1", "2", "3"],
            ["0"],
            ["01"],
            ["18"],
            [1],
            [{}],
        ):
            pools[0]["items"] = bad_items
            with self.subTest(items=bad_items), self.assertRaises(ValueError):
                samples.read_candidates(folds, 2, exchange(pools))
        Path("candidates.jsonl.gz").unlink()
        with self.assertRaises(ValueError):
            samples.read_candidates(folds, 2, sha)

    def test_shortlist_scores_match_direct_frozen_pair_scoring(self):
        for algorithm in (
            "torch_two_tower",
            "torch_joint",
            "torch_dien",
            "torch_esmm",
            "torch_mmoe",
            "torch_hstu",
            "torch_wukong",
            "torch_stem",
            "torch_hinet",
        ):
            with (
                self.subTest(algorithm=algorithm),
                tempfile.TemporaryDirectory() as tmp,
                chdir(tmp),
            ):
                request, rows = smoke.fixture(algorithm, ordinal=True)
                config = request["config"]
                config["params"]["torch"]["utility"] = 0.85
                runner.save("request.json", request)
                with redirect_stdout(io.StringIO()):
                    runner.run("train", cpu_test=True)
                pools = empty_lists(rows)
                user = pools[0]["subject"]
                seen = {r["item"] for r in rows if r["user"] == user}
                articles = sorted({r["item"] for r in rows} - seen)
                pools[0]["items"] = articles
                request.update(
                    phase="predict",
                    cascade={"stage": "rank", "external": True},
                    candidate_digest=exchange(pools),
                )
                runner.save("request.json", request)
                runner.run("predict", cpu_test=True)
                with gzip.open("predictions.jsonl.gz") as result:
                    outputs = [
                        r for r in map(json.loads, result) if r["subject"] == user
                    ]
                self.assertGreater(len(outputs), config["params"]["top_k"])
                folds = samples.read_features(config)
                features = samples.Features(config, folds["train"])
                binding = dict(
                    runner.identity(request),
                    exchange_digest=samples.exchange_digest(folds),
                )
                device = torch.device("cpu")
                model = runner.reload_model(binding, features, device)
                queries = evaluation.queries(features, sum(folds.values(), []), None)
                u, s, p, t = next(query for query in queries if query[0] == user)
                examples = [
                    features.example(
                        u, s, p, i, features.group_for[s, i], features.catalog[s][i], t
                    )
                    for i in articles
                ]
                logits = evaluation.score(model, features.tensors(examples), device, 4)
                if features.paired:
                    scores = logits[:, 0]
                elif logits.size(1) == 2:
                    scores = logits.sigmoid() @ torch.tensor([0.15, 0.85])
                else:
                    scores = logits.sigmoid()[:, 0]
                actual = {r["item"]: r["score"] for r in outputs}
                torch.testing.assert_close(
                    torch.tensor([actual[i] for i in articles]), scores
                )

    def test_multiscene_seen_and_holdout_only_candidates_are_explicitly_declined(self):
        for algorithm in ("torch_multiscene", "torch_hinet"):
            with (
                self.subTest(algorithm=algorithm),
                tempfile.TemporaryDirectory() as tmp,
                chdir(tmp),
            ):
                self.check_declined_items(algorithm)

    def check_declined_items(self, algorithm):
        request, rows = smoke.fixture(algorithm, ordinal=True)
        # Item 18 occurs only in the test fold. Item 19 is available only
        # outside this subject's scene. Item 1 is already observed.
        rows[-1]["item"] = "18"
        rows[1]["item"] = "19"
        with gzip.open("features.jsonl.gz", "wt") as stream:
            for row in rows:
                stream.write(runner.encoded(row) + "\n")
        with redirect_stdout(io.StringIO()):
            runner.run("train", cpu_test=True)
        pools = empty_lists(rows)
        pools[0]["items"] = ["18", "19", "1"]
        request.update(
            phase="predict",
            cascade={"stage": "rerank", "external": True},
            candidate_digest=exchange(pools),
        )
        runner.save("request.json", request)
        runner.run("predict", cpu_test=True)
        with gzip.open("predictions.jsonl.gz") as result:
            outputs = [r for r in map(json.loads, result) if r["subject"] == "1"]
        self.assertEqual(
            outputs[0],
            dict(subject="1", item="", rank=0, reason="NO_CANDIDATE", score=0),
        )
        self.assertEqual(
            outputs[1:],
            [
                dict(subject="1", item=i, rank=-1, reason="INELIGIBLE", score=0)
                for i in pools[0]["items"]
            ],
        )


if __name__ == "__main__":
    unittest.main()

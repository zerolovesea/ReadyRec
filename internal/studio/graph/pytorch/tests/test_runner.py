"""Contract tests for the frozen Spark exchange and isolated PyTorch worker."""

from contextlib import chdir, redirect_stdout
import gzip
import io
import json
import os
from pathlib import Path
import random
import sys
import tempfile
import unittest
from unittest.mock import patch

import numpy as np
import torch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import evaluation
from generative import WEIGHTS
import runner
import samples
import smoke


def write_rows(rows):
    with gzip.open("features.jsonl.gz", "wt") as output:
        for row in rows:
            output.write(runner.encoded(row) + "\n")


def predictions():
    with gzip.open("predictions.jsonl.gz") as source:
        return [json.loads(line) for line in source]


def snapshot_fixture(algorithm):
    request, rows = smoke.fixture(algorithm)
    request["config"]["split_mode"] = "snapshot"
    rows = rows[:20]
    random.Random(42).shuffle(rows)
    for i, row in enumerate(rows):
        row.update(
            split="train" if i < 16 else "valid" if i < 18 else "test",
            user=f"u{i}" if i % 2 else "",
            item="",
            group="",
            time=1_795_651_200_000_000,
            known=1_796_256_000_000_000,
            label=i % 2,
        )
    return request, rows


def run(phase="train"):
    with redirect_stdout(io.StringIO()):
        return runner.run(phase, cpu_test=True)["metrics"]


class WorkerTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.addClassCleanup(torch.set_num_threads, torch.get_num_threads())
        torch.set_num_threads(1)
        cls.addClassCleanup(os.umask, os.umask(0o077))

    def setUp(self):
        tmp = self.enterContext(tempfile.TemporaryDirectory())
        self.enterContext(chdir(tmp))

    def test_no_implicit_cpu_fallback(self):
        with patch("torch.cuda.is_available", return_value=False):
            with self.assertRaisesRegex(RuntimeError, "CUDA unavailable"):
                runner.run("train")

    def test_reject_duplicate_keys_delayed_maturity_and_overlapping_folds(self):
        request, rows = smoke.fixture("torch_mlp")
        for field, value, message in (
            ("id", rows[1]["id"], "duplicate"),
            ("known", rows[-1]["known"], "boundary"),
            ("time", rows[-1]["time"], "boundary"),
            ("weight", -1, "weight"),
            ("label", 3, "label"),
            ("x", [3], "feature vector"),
        ):
            with self.subTest(field=field):
                row = dict(rows[0], **{field: value})
                if field == "time":
                    row["known"] = value
                write_rows([row, *rows[1:]])
                with self.assertRaisesRegex(ValueError, message):
                    samples.read_features(request["config"])

    def test_snapshot_row_models_keep_real_timestamps_and_subject_splits(self):
        for algorithm in sorted(samples.ROW_TASKS):
            with (
                self.subTest(algorithm=algorithm),
                tempfile.TemporaryDirectory() as tmp,
                chdir(tmp),
            ):
                request, rows = snapshot_fixture(algorithm)
                write_rows(rows)
                folds = samples.read_features(request["config"])
                self.assertEqual([len(folds[k]) for k in samples.FOLDS], [16, 2, 2])
                expected = {
                    row["id"]: (
                        row["user"] or row["id"],
                        row["split"],
                        row["time"],
                        row["known"],
                    )
                    for row in rows
                }
                actual = {
                    r.id: (r.user, split, r.time, r.known)
                    for split, values in folds.items()
                    for r in values
                }
                self.assertEqual(actual, expected)
                runner.save("request.json", request)
                self.assertIn("test/loss", run())
                runner.save("request.json", dict(request, phase="predict"))
                run("predict")
                self.assertEqual({r["subject"] for r in predictions()}, set(expected))

    def test_snapshot_fails_closed_for_mixed_dates_or_ambiguous_subjects(self):
        request, rows = snapshot_fixture("torch_mlp")
        config = request["config"]
        for changes, message in (
            ({"user": rows[1]["user"]}, "duplicate snapshot subject"),
            ({"user": rows[0]["id"], "weight": 0}, "duplicate snapshot subject"),
            ({"user": rows[-2]["id"]}, "duplicate snapshot subject"),
            ({"id": rows[1]["id"]}, "duplicate sample ID"),
            ({"item": "x"}, "empty item and group"),
            ({"group": "x"}, "empty item and group"),
            ({"time": rows[0]["time"] + 1}, "common event"),
            ({"known": rows[0]["known"] - 1}, "common event"),
            ({"known": rows[0]["time"] - 1}, "invalid event"),
        ):
            with self.subTest(changes=changes):
                write_rows([*rows[:-1], dict(rows[-1], **changes)])
                with self.assertRaisesRegex(ValueError, message):
                    samples.read_features(config)
        write_rows(rows)
        with self.assertRaisesRegex(ValueError, "single-target row model"):
            samples.read_features(dict(config, algorithm="torch_dnn"))
        for mode in (None, "chronological", "unrecognized"):
            with self.assertRaisesRegex(ValueError, "boundary"):
                samples.read_features(dict(config, split_mode=mode))
        write_rows(dict(row, weight=0 if row["split"] == "test" else 1) for row in rows)
        with self.assertRaisesRegex(ValueError, "positive sample mass"):
            samples.read_features(config)

    def test_no_future_history_even_when_maturity_is_out_of_order(self):
        config = smoke.fixture("torch_dnn")[0]["config"]
        rows = [
            samples.Event(
                str(i),
                "u",
                str(i),
                "g",
                time,
                known,
                np.array([i + 1.0]),
                (label,),
                1.0,
            )
            for i, (time, known, label) in enumerate(
                [(1, 5, 1), (2, 2, 1), (3, 3, 1), (3, 3, 0), (5, 5, 0), (6, 6, 0)]
            )
        ]
        features = samples.Features(config, rows)
        batch, _ = samples.supervised(features, rows, training=True)
        histories = [[i for i in row if i] for row in batch["history"].tolist()]
        self.assertEqual(histories, [[], [], [3], [3], [3, 4], [2, 3, 4]])
        raw = batch["x"].numpy() * features.scale + features.mean
        self.assertAlmostEqual(raw[3, 5], 2.0, places=5)

        # HSTU uses the same as-of item IDs and the corresponding original
        # event times, even when labels become known out of order.
        config = smoke.fixture("torch_hstu")[0]["config"]
        features = samples.Features(config, rows)
        features.mean, features.scale = [0], [1]
        observed, _ = samples.supervised(features, rows)
        torch.testing.assert_close(observed["history"], batch["history"])
        self.assertEqual(
            observed["history_time"][:, -3:].tolist(),
            [[0, 0, 0], [0, 0, 0], [0, 0, 2], [0, 0, 2], [0, 2, 3], [1, 2, 3]],
        )

    def test_eligible_controls_exclude_other_targets_and_immature_items(self):
        config = smoke.fixture("torch_two_tower")[0]["config"]
        rows = [
            samples.Event(
                str(i), user, item, "g", time, known, np.zeros(1), (label,), 1.0
            )
            for i, (user, item, time, known, label) in enumerate(
                [
                    ("u", "seen", 1, 1, 0),
                    ("v", "allowed", 1, 1, 0),
                    ("v", "delayed", 2, 10, 0),
                    ("w", "a", 2, 2, 0),
                    ("w", "b", 2, 2, 0),
                    ("u", "a", 4, 4, 1),
                    ("u", "b", 4, 4, 1),
                ]
            )
        ]
        for method in ("uniform", "popular"):
            config["params"]["torch"]["sampling"] = method
            features = samples.Features(config, rows)
            batch, stats = samples.supervised(features, rows, training=True)
            self.assertEqual(
                batch["negative_item"].tolist(), [features.items["allowed"]] * 2
            )
            self.assertEqual(stats["actual_ratio"], 1)
            rows_without_controls = [r for r in rows if r.item != "allowed"]
            with self.assertRaisesRegex(ValueError, "no eligible training pairs"):
                samples.supervised(features, rows_without_controls, training=True)

    def test_moments_before_sampling_and_observed_holdouts(self):
        request, rows = smoke.fixture("torch_mlp")
        request["config"]["params"]["negative_ratio"] = 1
        for row in rows:
            row["label"] = int(int(row["id"]) % 8 == 0)
        write_rows(rows)
        folds = samples.read_features(request["config"])
        features = samples.Features(request["config"], folds["train"])
        train, _ = samples.supervised(features, folds["train"], training=True)
        valid, _ = samples.supervised(features, folds["valid"])
        self.assertEqual(len(train["x"]), 48)
        self.assertEqual(len(valid["x"]), 48)
        expected = np.average(
            [r.x for r in folds["train"]],
            axis=0,
            weights=[r.weight for r in folds["train"]],
        )
        np.testing.assert_allclose(features.mean, expected)

    def test_label_masks_weighting_and_esmm_invariant(self):
        request, rows = smoke.fixture("torch_esmm")
        config = request["config"]
        features = samples.Features(config, samples.read_features(config)["train"])
        config["params"]["positive_weight"] = 2
        features.opts["secondary_weight"] = 3.0
        logits = torch.tensor([[2.0, -4.0], [-1.0, 0.5]])
        batch = dict(
            weight=torch.tensor([1.0, 3.0]),
            y=torch.tensor([[1.0, 0.0], [0.0, 0.0]]),
            mask=torch.tensor([[1.0, 0.0], [1.0, 1.0]]),
        )

        def model(_):
            return {"logits": logits}

        first = (np.logaddexp(0, -2) * 2 + np.logaddexp(0, -1) * 3) / 5
        second = np.logaddexp(0, 0.5)
        self.assertAlmostEqual(
            runner.objective(model, batch, features).item(),
            (first + 3 * second) / 4,
            places=6,
        )
        batch["mask"][:, 1] = 0
        self.assertAlmostEqual(
            runner.objective(model, batch, features).item(), first, places=6
        )
        rows[0].update(label=0, secondary=1)
        write_rows(rows)
        with self.assertRaisesRegex(ValueError, "conversion"):
            samples.read_features(config)

    def test_metrics_handle_ties_single_class_and_constant_targets(self):
        y = np.array([0.0, 1.0, 1.0])
        scores = np.array([0.0, 0.0, 1.0])
        weights = np.array([1.0, 1.0, 3.0])
        self.assertEqual(evaluation.weighted_auc(y, scores, weights), 0.875)
        self.assertNotIn("auc", evaluation.binary(y * 0, scores, weights, 0.5))
        constant = evaluation.regression(
            y * 0, scores, weights, {"loss": "huber", "huber": 0.5}
        )
        self.assertNotIn("r2", constant)
        self.assertAlmostEqual(constant["loss"], 0.225)

    def test_checkpoint_resumes_exactly_and_keeps_best_weights(self):
        request, _ = smoke.fixture("torch_bert4rec", epochs=3)
        request["config"]["params"]["torch"]["scheduler"] = "cosine"
        runner.save("request.json", request)
        original = runner.train_epoch
        calls = 0

        def interrupted(*args):
            nonlocal calls
            calls += 1
            if calls == 2:
                raise InterruptedError()
            return original(*args)

        with patch.object(runner, "train_epoch", side_effect=interrupted):
            with self.assertRaises(InterruptedError):
                run()
        self.assertEqual(json.loads(Path("progress.json").read_text())["best_epoch"], 1)
        Path("best.pt").unlink()
        resumed = run()
        resumed_state = torch.load("best.pt", weights_only=True)
        Path("checkpoint.pt").unlink()
        fresh = run()
        self.assertEqual(fresh, resumed)
        for key, expected in torch.load("best.pt", weights_only=True)[
            "weights"
        ].items():
            torch.testing.assert_close(
                resumed_state["weights"][key], expected, atol=0, rtol=0
            )
        self.assertFalse(list(Path().glob("*.partial")))

    def test_tampering_and_reordered_transfer(self):
        request, rows = smoke.fixture("torch_mlp")
        run()
        request["phase"] = "predict"
        runner.save("request.json", request)
        write_rows(reversed(rows))
        run("predict")
        self.assertEqual(len(predictions()), len(rows))
        rows[0]["x"][0] += 1
        write_rows(rows)
        with self.assertRaisesRegex(ValueError, "incompatible"):
            run("predict")
        rows[0]["x"][0] -= 1
        write_rows(rows)
        request["config"]["params"]["seed"] += 1
        runner.save("request.json", request)
        with self.assertRaisesRegex(ValueError, "incompatible"):
            run("predict")

    def test_multiscene_catalog_and_unseen_scene_empty_list(self):
        for algorithm in ("torch_multiscene", "torch_hinet"):
            with (
                self.subTest(algorithm=algorithm),
                tempfile.TemporaryDirectory() as tmp,
                chdir(tmp),
            ):
                self.check_scene_catalog(algorithm)

    def check_scene_catalog(self, algorithm):
        request, rows = smoke.fixture(algorithm)
        for row in rows:
            row["x"][1] = 0.125 if row["x"][1] else 0.75
            row["item"] += "a" if row["x"][1] == 0.125 else "b"
        rows[-1]["x"][1] = 0.3
        write_rows(rows)
        metrics = run()
        self.assertIn("test/scene_1/rows", metrics)
        self.assertIn("train/scene_2/rows", metrics)
        if algorithm == "torch_hinet":
            self.assertIn("test/secondary/loss", metrics)
            self.assertIn("valid/secondary/auc", metrics)
        request["phase"] = "predict"
        runner.save("request.json", request)
        run("predict")
        cold = rows[-1]["user"]
        results = predictions()
        self.assertEqual(
            [r for r in results if r["subject"] == cold],
            [dict(subject=cold, item="", score=0, reason="NO_CANDIDATE", rank=0)],
        )
        for r in results:
            if r["item"]:
                self.assertEqual(r["item"][-1], "a" if int(r["subject"]) % 2 else "b")

    def test_hinet_needs_both_scenes_and_secondary_supervision(self):
        request, rows = smoke.fixture("torch_hinet")
        config = request["config"]
        folds = samples.read_features(config)
        training = folds["train"]
        with self.assertRaisesRegex(ValueError, "distinct training scenes"):
            samples.Features(config, [r for r in training if r.scene == 1])
        features = samples.Features(config, training)
        for row in training:
            row.y = (row.y[0], None)
        with self.assertRaisesRegex(ValueError, "both observed classes"):
            samples.supervised(features, training, training=True)

    def test_test_labels_do_not_affect_selection_or_training(self):
        _, rows = smoke.fixture("torch_dnn", epochs=2)
        first = run()
        weights = torch.load("best.pt", weights_only=True)["weights"]
        for row in rows:
            if row["split"] == "test":
                row["label"] = 1 - row["label"]
        write_rows(rows)
        Path("checkpoint.pt").unlink()
        second = run()
        self.assertNotEqual(first["test/loss"], second["test/loss"])
        for key in ("train/loss", "valid/loss", "best_epoch"):
            self.assertEqual(first[key], second[key])
        for key, value in torch.load("best.pt", weights_only=True)["weights"].items():
            torch.testing.assert_close(value, weights[key], atol=0, rtol=0)

    def test_end_to_end_every_registered_architecture(self):
        for name in smoke._MODELS:
            with self.subTest(name=name), redirect_stdout(io.StringIO()):
                if name == "torch_llm4rec" and not WEIGHTS.is_file():
                    self.skipTest("optional local SmolLM2-135M weights not installed")
                smoke.exercise(name, cpu_test=True)


if __name__ == "__main__":
    unittest.main()

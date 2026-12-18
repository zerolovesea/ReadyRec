"""Synthetic checks for all registered architectures, independent of Hive or CUDA."""

import io
import itertools
from pathlib import Path
import sys
import unittest

import torch
from torch.nn import functional as F

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import models  # noqa: E402


RETRIEVAL = (
    "torch_dot",
    "torch_two_tower",
    "torch_youtube_dnn",
    "torch_gru4rec",
    "torch_hgru",
    "torch_sasrec",
    "torch_bert4rec",
    "torch_joint",
)
MULTI = ("torch_shared_bottom", "torch_mmoe", "torch_ple", "torch_esmm")
ALGORITHMS = (
    RETRIEVAL
    + MULTI
    + (
        "torch_mlp",
        "torch_regression",
        "torch_dnn",
        "torch_deepfm",
        "torch_wide_deep",
        "torch_dcn",
        "torch_din",
        "torch_dien",
        "torch_multiscene",
    )
)


def make(algorithm, tasks=None, **options):
    params = dict(
        embedding_dim=8,
        sequence_length=6,
        dropout=0.1,
        heads=2,
        layers=2,
        experts=2,
        temperature=0.2,
    )
    params.update(options)
    if tasks is None:
        tasks = 2 if algorithm in MULTI else 1
    return models.build_model(
        dict(algorithm=algorithm, params=dict(torch=params, hidden=[12, 6])),
        dict(features=3, tasks=tasks, users=6, items=11, groups=5, scenes=4),
    )


def examples():
    return {
        "x": torch.randn(4, 3),
        "user": torch.tensor([2, 3, 4, 5]),
        "item": torch.tensor([6, 7, 8, 9]),
        "group": torch.tensor([2, 3, 4, 2]),
        "scene": torch.tensor([2, 3, 3, 2]),
        "history": torch.tensor(
            [[0, 2, 3, 4], [0, 0, 4, 2], [0, 1, 2, 1], [0, 0, 0, 0]]
        ),
        "sessions": torch.tensor(
            [
                [[0, 2, 3], [0, 0, 4]],
                [[0, 0, 0], [0, 0, 0]],
                [[0, 0, 0], [0, 5, 3]],
                [[0, 0, 0], [0, 0, 0]],
            ]
        ),
        "gap": torch.tensor([1.0, 2.0, 0.0, 0.0]),
        "session_gaps": torch.tensor([[5.0, 2.0], [0.0, 0.0], [0.0, 3.0], [0.0, 0.0]]),
    }


class ModelTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        threads = torch.get_num_threads()
        torch.set_num_threads(1)
        cls.addClassCleanup(torch.set_num_threads, threads)

    def setUp(self):
        torch.manual_seed(42)
        self.batch = examples()

    def test_registry_constraints(self):
        self.assertEqual(set(models._MODELS), set(ALGORITHMS))
        for algo in ("torch_sasrec", "torch_bert4rec"):
            with self.assertRaisesRegex(ValueError, "divisible"):
                make(algo, heads=3)
        with self.assertRaisesRegex(ValueError, "targets"):
            make("torch_esmm", tasks=1)
        with self.assertRaisesRegex(ValueError, "unknown"):
            make("unknown")
        with self.assertRaisesRegex(ValueError, "temperature"):
            make("torch_two_tower", temperature=0)

    def test_optimizer_step_and_reload(self):
        for algo in ALGORITHMS:
            with self.subTest(algo):
                model = make(algo)
                optimizer = torch.optim.AdamW(model.parameters(), lr=0.01)
                batch = self.batch
                if algo in ("torch_mlp", "torch_regression"):
                    batch = {"x": batch["x"]}
                initial = model.eval()(batch)["logits"].detach()
                result = model.train()(batch)
                scores = result["logits"]
                self.assertEqual(scores.shape, (4, 2 if algo in MULTI else 1))
                target = torch.tensor([[1, 1], [1, 0], [0, 0], [0, 0]]).float()
                if algo in RETRIEVAL:
                    negative = model(dict(batch, item=torch.tensor([10, 10, 3, 2])))
                    loss = F.softplus(negative["logits"] - scores).mean()
                    if algo == "torch_joint":
                        loss += F.softplus(
                            negative["retrieval_logits"] - result["retrieval_logits"]
                        ).mean()
                elif algo == "torch_regression":
                    loss = F.mse_loss(scores, target[:, :1])
                else:
                    loss = F.binary_cross_entropy_with_logits(
                        scores, target[:, : scores.size(1)]
                    )
                if algo in ("torch_dien", "torch_bert4rec"):
                    aux = result["aux_loss"]
                    self.assertEqual(aux.shape, (4,))
                    self.assertGreater(aux[0], 0)
                    self.assertEqual(aux[-1], 0)
                    if algo == "torch_dien":
                        self.assertEqual(aux[2], 0)
                    loss += aux.mean()
                self.assertTrue(torch.isfinite(loss))
                loss.backward()
                for name, parameter in model.named_parameters():
                    self.assertIsNotNone(parameter.grad, name)
                    self.assertTrue(torch.isfinite(parameter.grad).all(), name)
                optimizer.step()
                trained = model.eval()(batch)
                self.assertNotIn("aux_loss", trained)
                self.assertFalse(torch.allclose(initial, trained["logits"]))
                checkpoint = io.BytesIO()
                torch.save(model.state_dict(), checkpoint)
                checkpoint.seek(0)
                clone = make(algo)
                clone.load_state_dict(
                    torch.load(checkpoint, weights_only=True), strict=True
                )
                reloaded = clone.eval()(batch)
                torch.testing.assert_close(reloaded, trained)
                single = {k: v[0:1] for k, v in batch.items()}
                torch.testing.assert_close(
                    clone(single)["logits"], trained["logits"][:1]
                )

    def test_block_retrieval_equals_pair_scoring(self):
        for algo in RETRIEVAL:
            with self.subTest(algo):
                model = make(algo).eval()
                batch = self.batch
                query_input = {
                    k: v for k, v in batch.items() if k not in ("item", "group")
                }
                query = model.query(query_input)
                catalog = model.catalog(
                    {"item": batch["item"], "group": batch["group"]}
                )
                matrix = query @ catalog.T
                for index in range(4):
                    controls = dict(
                        batch,
                        item=batch["item"][index].expand(4),
                        group=batch["group"][index].expand(4),
                    )
                    scores = model(controls)
                    raw = scores.get("retrieval_logits", scores["logits"])
                    torch.testing.assert_close(raw[:, 0], matrix[:, index])
                    if algo == "torch_joint":
                        paired = catalog[index].expand_as(query)
                        torch.testing.assert_close(
                            model.rank(query, paired), scores["logits"]
                        )

    def test_histories_ignore_padding_and_unknowns(self):
        for algo in RETRIEVAL + ("torch_dnn", "torch_din", "torch_dien"):
            with self.subTest(algo):
                model = make(algo).eval()
                original = self.batch
                ids = original["history"]
                changed = F.pad(ids.masked_fill(ids == 1, 0), (1, 1), value=1)
                updated = dict(original, history=changed)
                torch.testing.assert_close(model(original), model(updated))
                empty = dict(original, history=torch.zeros_like(ids))
                self.assertTrue(torch.isfinite(model(empty)["logits"]).all())

    def test_sasrec_future_token_cannot_change_prefix(self):
        model = make("torch_sasrec").eval()
        sequences = torch.tensor([[3, 4, 5, 6], [3, 4, 5, 2]])
        outputs = model.encode(model.items(sequences))
        torch.testing.assert_close(outputs[0, :3], outputs[1, :3])
        self.assertFalse(torch.allclose(outputs[0, 3], outputs[1, 3]))

    def test_bert_sees_both_sides_but_not_masked_answer(self):
        model = make("torch_bert4rec").eval()
        tokens = torch.tensor([[3, 4, 5], [3, 9, 5], [3, 4, 9], [9, 4, 5]])
        states = model.masked_state(
            tokens, torch.tensor([3] * 4), torch.tensor([1] * 4)
        )
        torch.testing.assert_close(states[0], states[1])
        self.assertFalse(torch.allclose(states[0], states[2]))
        self.assertFalse(torch.allclose(states[0], states[3]))

    def test_hgru_uses_session_boundaries_and_ignores_absent_branch(self):
        model = make("torch_hgru").eval()
        batch = self.batch
        query = model.query(batch)
        newer = model.query(dict(batch, gap=batch["gap"] + 10))
        self.assertFalse(torch.allclose(query[0], newer[0]))
        torch.testing.assert_close(query[1], newer[1])  # only current
        torch.testing.assert_close(query[3], newer[3])  # neither
        changed = batch["sessions"].clone()
        changed[0] = torch.tensor([[0, 0, 2], [0, 3, 4]])
        regrouped = model.query(dict(batch, sessions=changed))
        self.assertFalse(torch.allclose(query[0], regrouped[0]))
        old_only = dict(batch, history=torch.zeros_like(batch["history"]))
        torch.testing.assert_close(
            model.query(old_only), model.query(dict(old_only, gap=newer[:, 1].abs()))
        )
        padded = F.pad(batch["sessions"], (0, 0, 1, 0))
        gaps = F.pad(batch["session_gaps"], (1, 0), value=42)
        torch.testing.assert_close(
            query, model.query(dict(batch, sessions=padded, session_gaps=gaps))
        )

    def test_deepfm_is_all_unordered_pair_interactions(self):
        fields = torch.randn(4, 6, 8)
        manual = sum(
            (fields[:, a] * fields[:, b]).sum(-1, keepdim=True)
            for a, b in itertools.combinations(range(6), 2)
        )
        torch.testing.assert_close(manual, models.DeepFM.interactions(fields))

    def test_task_gates_are_independent_at_final_layer(self):
        for algo in ("torch_ple", "torch_mmoe"):
            with self.subTest(algo), torch.no_grad():
                model = make(algo).eval()
                before = model(self.batch)["logits"]
                layer = model.last if algo == "torch_ple" else model
                layer.gates[0].bias[0].add_(5)
                after = model(self.batch)["logits"]
                self.assertFalse(torch.allclose(before[:, 0], after[:, 0]))
                torch.testing.assert_close(before[:, 1], after[:, 1])

    def test_esmm_all_space_conversion(self):
        click = torch.tensor([[-500.0], [100.0], [2.0], [0.0], [3.0]])
        conditional = torch.tensor([[-500.0], [-100.0], [-4.0], [0.0], [5.0]])
        logits = models.ESMM.joint_logit(click, conditional)
        self.assertTrue(torch.isfinite(logits).all())
        torch.testing.assert_close(
            logits.sigmoid(), click.sigmoid() * conditional.sigmoid()
        )
        model = make("torch_esmm")
        scores = model(self.batch)["logits"].sigmoid()
        self.assertTrue((scores[:, 1] <= scores[:, 0]).all())


if __name__ == "__main__":
    unittest.main()

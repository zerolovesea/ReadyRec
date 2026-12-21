"""Synthetic checks for all registered architectures, independent of Hive or CUDA."""

import io
import itertools
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

import torch
from torch.nn import functional as F

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import models  # noqa: E402
from generative import WEIGHTS  # noqa: E402


RETRIEVAL = (
    "torch_dot",
    "torch_two_tower",
    "torch_youtube_dnn",
    "torch_gru4rec",
    "torch_hgru",
    "torch_hstu",
    "torch_generative",
    "torch_llm4rec",
    "torch_sasrec",
    "torch_bert4rec",
    "torch_joint",
)
MULTI = (
    "torch_shared_bottom",
    "torch_mmoe",
    "torch_ple",
    "torch_esmm",
    "torch_stem",
    "torch_hinet",
)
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
        "torch_wukong",
        "torch_din",
        "torch_dien",
        "torch_multiscene",
    )
)


def make(algorithm, tasks=None, **options):
    if algorithm == "torch_llm4rec" and not WEIGHTS.is_file():
        raise unittest.SkipTest("optional local SmolLM2-135M weights not installed")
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
        dict(
            features=3,
            tasks=tasks,
            users=6,
            items=11,
            groups=5,
            scenes=4,
            item_codes=[2, 2, 2, 3, 2, 3, 4, 2, 4],
        ),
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
        "history_time": torch.tensor(
            [[0, 2, 3, 20], [0, 0, 2, 5], [0, 1, 7, 12], [0, 0, 0, 0]]
        )
        * 1_000_000,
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
        for algo in ("torch_sasrec", "torch_bert4rec", "torch_hstu"):
            with self.assertRaisesRegex(ValueError, "divisible"):
                make(algo, heads=3)
        for algo in MULTI:
            with self.assertRaisesRegex(ValueError, "targets"):
                make(algo, tasks=1)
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
                updated = dict(
                    original,
                    history=changed,
                    history_time=F.pad(original["history_time"], (1, 1), value=42),
                )
                torch.testing.assert_close(model(original), model(updated))
                empty = dict(original, history=torch.zeros_like(ids))
                self.assertTrue(torch.isfinite(model(empty)["logits"]).all())

    def test_constrained_decoder_mass_and_objective(self):
        model = make("torch_generative").eval()
        batch = dict(self.batch, negative_item=torch.tensor([3, 3, 4, 8]))
        logits = model.query(batch)
        probabilities = (logits[:, 2:] - model.offset).exp()
        torch.testing.assert_close(probabilities.sum(-1), torch.ones(4))
        # Summing over every valid child must recover the parent distribution.
        expected = model.start(model.encoder.query(batch)).softmax(-1)
        parents = torch.zeros_like(expected).scatter_add_(
            1, model.prefix.expand_as(probabilities), probabilities
        )
        torch.testing.assert_close(parents, expected)
        pos, neg = (
            logits[torch.arange(4), batch[k]] for k in ("item", "negative_item")
        )
        target = probabilities[torch.arange(4), batch["item"] - 2]
        torch.testing.assert_close(
            model.pair_losses(batch), F.softplus(neg - pos) - target.log()
        )

    def test_llm_backbone_is_local_and_frozen(self):
        from generative import FrozenSmolLM

        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "model.safetensors"
            with patch("generative.WEIGHTS", path):
                with self.assertRaises(FileNotFoundError):
                    FrozenSmolLM()
                if WEIGHTS.is_file():
                    path.write_bytes(b"wrong revision")
                    with self.assertRaisesRegex(ValueError, "checksum"):
                        FrozenSmolLM()
        if WEIGHTS.is_file():
            model = make("torch_llm4rec")
            self.assertEqual(len(model.lm.blocks), 30)
            self.assertFalse(list(model.lm.parameters()))
            self.assertFalse(any(k.startswith("lm.") for k in model.state_dict()))
            model(self.batch)["logits"].sum().backward()
            self.assertGreater(model.project[1].weight.grad.norm().item(), 0)
            self.assertGreater(model.head.weight.grad.norm().item(), 0)

    def test_sasrec_future_token_cannot_change_prefix(self):
        model = make("torch_sasrec").eval()
        sequences = torch.tensor([[3, 4, 5, 6], [3, 4, 5, 2]])
        outputs = model.encode(model.items(sequences))
        torch.testing.assert_close(outputs[0, :3], outputs[1, :3])
        self.assertFalse(torch.allclose(outputs[0, 3], outputs[1, 3]))

    def test_hstu_is_causal_and_uses_elapsed_time(self):
        model = make("torch_hstu").eval()
        items = torch.tensor([[2, 3, 4], [2, 3, 5], [2, 3, 4], [2, 3, 4]])
        times = torch.tensor([[1, 2, 3], [1, 2, 3], [1, 2, 900], [41, 42, 43]])
        states = model.encode(model.items(items), times * 1_000_000)
        torch.testing.assert_close(states[0], states[3])
        for i in (1, 2):
            torch.testing.assert_close(states[0, :2], states[i, :2])
            self.assertFalse(torch.allclose(states[0, 2], states[i, 2]))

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

    def test_wukong_stacks_factorized_and_linear_fields(self):
        model = make("torch_wukong", layers=3).eval()
        self.assertEqual(len(model.blocks), 3)
        fields = torch.randn(4, 6, 8)
        block = model.blocks[0]
        products = (fields @ fields.transpose(1, 2)) @ block.compress.weight.T
        factors = block.factor(products.flatten(1)).reshape(4, 4, 8)
        linear = block.linear.weight @ fields
        residual = block.skip.weight @ fields
        expected = block.norm(torch.cat([factors, linear], 1) + residual)
        torch.testing.assert_close(block(fields), expected)

    def test_stem_cross_task_transfer_only_in_forward_pass(self):
        model = make("torch_stem").eval()
        logits = model(self.batch)["logits"]
        logits[:, 0].sum().backward()
        self.assertGreater(model.items.weight.grad.abs().sum(), 0)
        self.assertGreater(model.tables[0].items.weight.grad.abs().sum(), 0)
        # Both heads are concatenated. The unused head can have zero gradients.
        for p in itertools.chain(
            model.tables[1].parameters(), model.private[1].parameters()
        ):
            self.assertTrue(p.grad is None or p.grad.count_nonzero() == 0)
        with torch.no_grad():
            model.tables[1].items.weight[2:].add_(1.0)
            other = model(self.batch)["logits"]
        self.assertFalse(torch.allclose(logits[:, 0], other[:, 0]))

    def test_hinet_attention_excludes_own_scenario(self):
        model = make("torch_hinet").eval()
        x = model.features(self.batch)[:1].expand(3, -1)
        shared, own, others = model.scenario(x, torch.tensor([2, 3, 1])).chunk(
            3, dim=-1
        )
        torch.testing.assert_close(shared[0], shared[1])
        torch.testing.assert_close(own[0], others[1])
        torch.testing.assert_close(own[1], others[0])
        self.assertFalse(torch.allclose(own[0], own[1]))
        torch.testing.assert_close(own[2], shared[2])
        self.assertTrue(torch.isfinite(others[2]).all())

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

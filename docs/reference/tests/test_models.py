"""从项目根目录执行 python3.12 -B -m unittest discover -s tests -p 'test_models.py'。"""
import json
import unittest
from unittest.mock import patch

import torch
from torch import nn

from models.demo import EXAMPLES, example_pairs, fit, neighbors, restore, signature
from models.registry import DEFAULT, NEXT_MODELS, build, catalog, resolve


class ModelTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        torch.set_num_threads(1)
        cls.variants = json.loads((EXAMPLES / 'variants.json').read_text())
        cls.vocab, (cls.train, cls.valid, cls.test_pairs) = example_pairs()

    def test_defaults(self):
        self.assertEqual(resolve(DEFAULT)['params'],
                         {'dim':32, 'hidden':[64], 'activation':'relu', 'dropout':0.0})
        self.assertEqual(signature(DEFAULT, self.vocab),
                         signature(resolve(DEFAULT), self.vocab))
        self.assertEqual(len(catalog()), len(NEXT_MODELS))
        self.assertEqual(sum(isinstance(m, nn.Linear) for m in build(self.variants[1], 16).modules()), 3)

    def test_reject(self):
        for spec in (None, DEFAULT | {'name':'unknown'}, DEFAULT | {'version':99},
                     DEFAULT | {'params':{'hidden':[0]}}, DEFAULT | {'params':{'dropout':1}},
                     DEFAULT | {'params':{'activation':'bad'}},
                     self.variants[2] | {'params':{'hidden':[32]}}):
            with self.subTest(spec=spec), self.assertRaises(ValueError):
                build(spec, len(self.vocab))

    def test_swap_and_reload(self):
        for spec in self.variants:
            with self.subTest(spec=spec):
                weights, _, _ = fit(spec, self.vocab, self.train, self.valid)
                model = restore(weights, spec, self.vocab)
                pools = neighbors(model, self.train, len(self.vocab))
                self.assertEqual(len(pools), len(self.vocab))
                for seed, items in pools.items():
                    self.assertNotIn(seed, items)
                    self.assertEqual(len(set(items)), len(self.vocab)-1)
                predictions = model(self.valid[:,0])
                repeated = restore(weights, spec, self.vocab)(self.valid[:,0])
                torch.testing.assert_close(predictions, repeated, rtol=0, atol=0)
                with self.assertRaisesRegex(ValueError, 'SIGNATURE'):
                    restore(weights, spec, self.vocab[::-1])
                with self.assertRaisesRegex(ValueError, 'SIGNATURE'):
                    restore(weights, self.variants[1] if spec == DEFAULT else DEFAULT, self.vocab)

    def test_extension_without_runner_changes(self):
        # 第三种模型仅注册工厂，复用 fit / restore / neighbors。
        entry = ('测试', lambda n: nn.Embedding(n, n), {})
        with patch.dict(NEXT_MODELS, {('test_table', 1):entry}):
            spec = {'name':'test_table','version':1,'params':{}}
            weights, _, _ = fit(spec, self.vocab, self.train, self.valid)
            model = restore(weights, spec, self.vocab)
            self.assertEqual(len(neighbors(model, self.train, len(self.vocab))), 16)

    def test_output_contract(self):
        seeds = torch.tensor([[0, 1], [0, 2]])
        self.assertEqual(neighbors(lambda x: torch.zeros(len(x), 4), seeds, 4), {0:[1,2]})
        for row in [torch.zeros(1, 3), torch.full((1, 4), float('nan'))]:
            with self.assertRaisesRegex(ValueError, 'INVALID_MODEL_OUTPUT'):
                neighbors(lambda x: row, seeds, 4)

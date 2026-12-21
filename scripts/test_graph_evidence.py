"""All tests run offline and contain no site or user data."""

import copy
import unittest

from graph_evidence import MEASUREMENTS, observed_attempts, statements, summarize


def samples():
    return [
        dict(
            dict.fromkeys(MEASUREMENTS, 1),
            rows=n,
            algorithm=a,
            round=r,
            empty=0,
            short=0,
            total_ms=10 + r,
            spill_bytes=0,
        )
        for n in (100000, 1000000, 1800000)
        for r in (3, 1, 2)
        for a in (0, 1, 2)
    ]


class Evidence(unittest.TestCase):
    def test_sorted_median_and_extreme(self):
        rows = samples()
        summary = summarize(rows)
        self.assertEqual(len(summary), 9)
        self.assertEqual(
            [s["algorithm"] for s in summary[:3]], ["popular", "content", "rank_lr"]
        )
        self.assertEqual(summary[-1]["total_ms_median"], 12)
        self.assertEqual(summary[-1]["total_ms_max"], 13)
        self.assertEqual(summary[-1]["tasks"], 3)
        self.assertEqual(summary[-1]["spill_bytes"], 0)

    def test_incomplete_or_duplicate(self):
        original = samples()
        for change in (
            {"round": 2},
            {"round": 1.1},
            {"algorithm": 20},
            {"empty": 2},
            {"mean_task_ms": float("nan")},
            {"tasks": 0},
        ):
            rows = copy.deepcopy(original)
            rows[0].update(change)
            with self.assertRaises(ValueError):
                summarize(rows)
        with self.assertRaises(ValueError):
            summarize(original[1:])

    def test_exact_partition_is_preserved(self):
        source = "FROM `sandbox`.`example` WHERE `delivery_id`='one'"
        job = dict(
            receipt=dict(sql="SELECT `x` " + source + " ORDER BY `x` LIMIT 10"),
            target=dict(columns=["subject", "item", "rank"]),
        )
        script = statements(job)
        self.assertEqual(script.count(source), 3)
        self.assertIn("COUNT(DISTINCT `rank`)", script)
        self.assertIn("COUNT(DISTINCT `item`)", script)

    def test_rejects_unmatched_attempt(self):
        job = dict(
            id="example",
            applications=["application_42_1"],
            logs=[
                "2026-12-17T00:04:03Z · 已登记 train · a_"
                + "0" * 32
                + " · YARN default"
            ],
        )
        with self.assertRaises(ValueError):
            observed_attempts(job)
        job["logs"].append("2026-12-17T00:05:04Z · 已核实 train · application_42_1")
        self.assertEqual(observed_attempts(job)[0]["phase"], "train")


if __name__ == "__main__":
    unittest.main()

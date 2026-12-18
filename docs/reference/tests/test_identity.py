"""多表、历史归属与时点特征的独立 SQL 对照。"""
from pathlib import Path
import sqlite3
import unittest


class PointInTime(unittest.TestCase):
    def setUp(self):
        self.db = sqlite3.connect(':memory:')
        self.addCleanup(self.db.close)
        self.sql = self.db.execute
        path = Path(__file__).resolve().parents[1] / 'examples/advanced/identity.sql'
        self.db.executescript(path.read_text())

    def profile(self, key):
        return self.sql('SELECT subject,plays,ntags,value,at,rev FROM profiles WHERE sample=?',
                        (key,)).fetchone()

    def test_one_row_no_fanout(self):
        self.assertEqual(self.sql('SELECT count(*) FROM profiles').fetchone()[0], 4)
        self.assertEqual(self.profile('early'), ('A', 3, 2, 12, 570, 1))
        self.assertEqual(self.profile('cold'), ('C', 0, 0, None, None, None))

    def test_late_correction(self):
        self.assertEqual(self.profile('later'), ('A', 4, 2, 15, 570, 2))
        self.sql("INSERT INTO observation VALUES ('music','A','score',570,3,660,NULL)")
        self.assertIsNone(self.profile('later')[3])
        self.assertEqual(self.profile('early')[3], 12)

    def test_exact_handover(self):
        self.assertEqual(self.profile('handover'), ('B', 0, 1, 3, 720, 1))
        self.sql("INSERT INTO anchor VALUES ('after','music','N01',721)")
        self.assertEqual(self.profile('after')[:2], ('B', 1))

    def test_domain_separation(self):
        self.sql("INSERT INTO anchor VALUES ('other','other','N01',600)")
        self.assertEqual(self.profile('other'), ('X', 0, 0, None, None, None))

    def test_conflict_and_gap(self):
        self.sql("INSERT INTO binding VALUES ('music','N01',590,1,NULL,660,'X')")
        self.assertIsNone(self.profile('later'))
        self.assertEqual(self.profile('early')[0], 'A')
        self.sql("INSERT INTO anchor VALUES ('missing','music','N03',600)")
        self.assertIsNone(self.profile('missing'))
        self.assertEqual(self.sql("SELECT sample,matches FROM identity_issues WHERE eid='' ORDER BY sample").fetchall(),
                         [('handover', 2), ('later', 2), ('missing', 0)])

    def test_ttl_and_window_boundaries(self):
        self.sql("INSERT INTO anchor VALUES ('expired','music','N01',690)")
        self.assertIsNone(self.profile('expired')[3])
        self.sql("INSERT INTO activity VALUES ('music','app','6','N01',420,600)")
        self.assertEqual(self.profile('early')[1], 4)

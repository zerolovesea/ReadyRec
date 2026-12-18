"""用 SQLite 复核预测时点、标签成熟和水位违约。"""
import sqlite3
import unittest
from pathlib import Path

EX = Path(__file__).resolve().parents[1] / 'examples/advanced'


class History(unittest.TestCase):
    def setUp(self):
        self.db = sqlite3.connect(':memory:')
        self.addCleanup(self.db.close)
        self.db.executescript((EX / 'history.sql').read_text())
        self.query = (EX / 'samples.sql').read_text()

    def snapshot(self, cutoff):
        overlap = self.db.execute("""
            SELECT 1 FROM visible GROUP BY request_id,item,pos HAVING count(*)>1
        """).fetchone()
        if overlap:
            raise ValueError('OVERLAP')
        late = self.db.execute("""
            SELECT 1 FROM action a JOIN watermark w USING(task)
            WHERE a.occurred<w.through_s AND w.received<a.received AND a.received<=?
        """, (cutoff,)).fetchone()
        if late:
            raise ValueError('WATERMARK_BREACH')
        return list(self.db.execute(self.query, {'cutoff':cutoff}))

    def test_maturity(self):
        self.assertEqual(self.snapshot(0), [])
        self.assertEqual(self.snapshot(3600), [
            ('q','A',1,'click',None,1,1), ('q','A',1,'complete',None,0,0)])
        self.assertEqual(self.snapshot(86400)[1][-2:], (0,1))

    def test_missing_or_delayed_watermark(self):
        self.assertEqual(self.snapshot(1899)[0][-2:], (0,0))
        self.assertEqual(self.snapshot(1900)[0][-2:], (1,1))
        self.db.execute("DELETE FROM watermark WHERE task='complete'")
        self.assertEqual(self.snapshot(99999)[1][-2:], (0,0))

    def test_attribution_is_exact_and_half_open(self):
        self.db.execute('DELETE FROM action')
        for i, (item,pos,t) in enumerate([('B',1,50),('A',2,60),('A',1,-1),('A',1,1800)]):
            self.db.execute("INSERT INTO action VALUES (?,'q',?,?,'click',?,?)",
                            (str(i),item,pos,t,t+1))
        self.assertEqual(self.snapshot(3600)[0][-2:], (0,1))
        self.db.execute("INSERT INTO action VALUES ('5','q','A',1,'click',0,1)")
        self.assertEqual(self.snapshot(3600)[0][-2:], (1,1))

    def test_revision_and_overlap(self):
        self.db.execute("INSERT INTO feature VALUES ('A',-900,1,NULL,0,0.3)")
        self.assertEqual(self.snapshot(3600)[0][4], 0.3)
        self.db.execute("INSERT INTO feature VALUES ('A',-900,2,0,0,0.4)")
        self.assertIsNone(self.snapshot(3600)[0][4])
        self.db.executemany("INSERT INTO feature VALUES ('A',?,1,NULL,0,1)", [(-2,),(-1,)])
        with self.assertRaisesRegex(ValueError,'OVERLAP'):
            self.snapshot(3600)

    def test_broken_promise_requires_rebuild(self):
        self.db.execute("INSERT INTO action VALUES ('late','q','A',1,'complete',100,90000)")
        self.assertEqual(self.snapshot(86400)[1][-2:], (0,1))
        with self.assertRaisesRegex(ValueError,'WATERMARK_BREACH'):
            self.snapshot(90000)


if __name__ == '__main__':
    unittest.main()

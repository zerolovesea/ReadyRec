"""用真实文件和独立连接演练 SQLite 切换。只覆盖 SQL 与事务边界。"""

import sqlite3
import tempfile
import unittest
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
from pathlib import Path
from threading import Barrier

DB = Path(__file__).resolve().parents[1] / "db"
PUBLISH = (DB / "publish.sql").read_text()
ROLLBACK = (DB / "rollback.sql").read_text()
LOG = """
INSERT INTO live_log
SELECT generation, ?, active_id, catalog_id, enabled, 'admin', 10, ?
FROM workspace WHERE singleton=1
"""


class LiveTest(unittest.TestCase):
    def setUp(self) -> None:
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.path = Path(temp.name) / "control.db"
        self.db = self.connect()
        self.addCleanup(self.db.close)
        for migration in sorted(DB.glob("00[123]*.sql")):
            self.db.executescript(migration.read_text())
        with self.db:
            self.db.execute("""
                INSERT INTO datasets(dataset_id,mode,spec,status,stage,progress,digest,
                    report,observed_us,valid_until_us,created_us,actor,request_hash)
                VALUES ('ds','materialize','{}','ready','seal',100,'d','{}',1,100,1,'admin','h')
            """)
            for name in ("a", "b"):
                self.db.execute(
                    """
                    INSERT INTO builds(build_id,dataset_id,status,stage,progress,mapping,
                        strategy,observed_us,valid_until_us,catalog_digest,catalog_complete,
                        sha256,report,created_us,actor,request_hash)
                    VALUES (?,'ds','ready','save',100,'{}','{}',1,100,?,1,'s','{}',2,'admin','h')
                    """,
                    (name, name * 64),
                )

    def connect(self) -> sqlite3.Connection:
        db = sqlite3.connect(self.path, timeout=5)
        db.execute("PRAGMA foreign_keys=ON")
        db.execute("PRAGMA synchronous=FULL")
        return db

    def publish(
        self, target: str, expected: int, barrier: Barrier | None = None
    ) -> int:
        with closing(self.connect()) as db:
            if barrier:
                barrier.wait(timeout=5)
            with db:
                db.execute("BEGIN IMMEDIATE")
                count = db.execute(
                    PUBLISH,
                    dict(
                        target=target, expected=expected, confirmed=target * 64, now=10
                    ),
                ).rowcount
                if count == 1:
                    db.execute(LOG, ("publish", target * 64))
                else:
                    db.rollback()
                return count

    def test_same_generation(self) -> None:
        barrier = Barrier(2)
        with ThreadPoolExecutor(max_workers=2) as pool:
            targets = ["a", "b"]
            jobs = [pool.submit(self.publish, name, 0, barrier) for name in targets]
            counts = [job.result() for job in jobs]
        self.assertEqual(sorted(counts), [0, 1])
        winner = targets[counts.index(1)]
        self.assertEqual(
            self.db.execute("SELECT generation,active_id FROM live_log").fetchall(),
            [(1, winner)],
        )
        self.assertEqual(
            self.db.execute("SELECT generation,active_id FROM workspace").fetchone(),
            (1, winner),
        )

    def test_log_failure_rolls_back_pointer(self) -> None:
        with self.db:
            self.db.execute("""
                CREATE TRIGGER fail_log BEFORE INSERT ON live_log
                BEGIN SELECT RAISE(ABORT,'LOG_FAILED'); END
            """)
        with self.assertRaisesRegex(sqlite3.IntegrityError, "LOG_FAILED"):
            self.publish("a", 0)
        self.assertEqual(
            self.db.execute("SELECT generation,active_id FROM workspace").fetchone(),
            (0, None),
        )

    def test_rollback(self) -> None:
        self.assertEqual(self.publish("a", 0), 1)
        self.assertEqual(self.publish("b", 1), 1)
        args = dict(
            target="a",
            outgoing="b",
            catalog="b",
            expected=2,
            has_item_entry=1,
            protocol=1,
            now=10,
        )
        with self.db:
            self.db.execute("BEGIN IMMEDIATE")
            for change in (dict(now=100), dict(expected=1), dict(protocol=2)):
                self.assertEqual(self.db.execute(ROLLBACK, args | change).rowcount, 0)
            self.db.execute("SAVEPOINT withdrawn")
            self.db.execute(
                "INSERT INTO invalidations VALUES ('build/a','revoke',9,'pending')"
            )
            self.assertEqual(self.db.execute(ROLLBACK, args).rowcount, 0)
            self.db.execute("ROLLBACK TO withdrawn")
            self.db.execute("RELEASE withdrawn")
            self.db.execute("SAVEPOINT subject_only")
            self.assertEqual(
                self.db.execute(ROLLBACK, args | dict(has_item_entry=0)).rowcount, 1
            )
            self.assertEqual(
                self.db.execute("SELECT enabled FROM workspace").fetchone(), (0,)
            )
            self.db.execute("ROLLBACK TO subject_only")
            self.db.execute("RELEASE subject_only")
            self.assertEqual(self.db.execute(ROLLBACK, args).rowcount, 1)
            self.db.execute("INSERT INTO retired VALUES('b',3,'rollback')")
            self.db.execute(LOG, ("rollback", None))
        self.assertEqual(
            self.db.execute(
                "SELECT active_id,previous_id,catalog_id,enabled,generation FROM workspace"
            ).fetchone(),
            ("a", None, "b", 1, 3),
        )
        self.assertEqual(self.publish("b", 3), 0)
        self.assertEqual(self.db.execute(ROLLBACK, args | dict(expected=3)).rowcount, 0)

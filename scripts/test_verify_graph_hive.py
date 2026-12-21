"""Offline only. Run python3 -B scripts/test_verify_graph_hive.py.

RR_TEST_GRAPH_HIVE_LOCAL=1 also tests the aggregations on an isolated local
Spark installation. No external metastore, SSH connection or site files.
"""

import contextlib
import copy
import hashlib
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import unittest

from graph_hive_receipt import bind, compact, digest, site_config
from graph_hive_readback import (
    artifact,
    compare,
    equal_rows,
    metadata,
    verify_artifacts,
    verify_lineage,
)


SITE = dict(
    Alias="test", Env="/opt/test/env", Java="/opt/java", Database="tmp", Prefix="test"
)
PROJECT, GRAPH = "p_" + "1" * 32, "g_" + "2" * 32
TRAIN, PREDICT = "a_" + "3" * 32, "a_" + "4" * 32


def fixture(sink="user"):
    version = dict(
        id="feature_" + "5" * 32, signature="6" * 64, columns=["age"], rows=4
    )
    plan = dict(
        id="p_" + "7" * 32,
        digest="",
        signature=version["signature"],
        columns=version["columns"],
        config=dict(
            feature_version=version["id"],
            params=dict(top_k=2),
            name="a&b",
            version_name="v1",
        ),
        rows=100000,
        site_digest=digest(SITE),
        input_digest="8" * 64,
    )
    plan["digest"] = digest(plan)
    first = (
        ["user_id", "course_id", "ranking"]
        if sink == "user"
        else ["seed_id", "item_id", "pos"]
    )
    columns = first + ["score", "reason", "model_id", "build_id", "generation"]
    date = "biz_date" if sink == "user" else "dt"
    table = "test_" + sink + "_" + GRAPH[2:26]
    target = dict(
        sink=sink,
        database="tmp",
        table=table,
        columns=columns,
        partitions=[date, "scene", "delivery_id"],
    )
    dest = dict(
        sink=sink,
        date="1998-04-23",
        scene="home",
        format="yyyy-MM-dd" if sink == "user" else "yyyyMMdd",
    )
    output = "9" * 64
    delivery = "delivery_" + digest([GRAPH, output, 1, target, dest])
    day = "1998-04-23" if sink == "user" else "19980423"
    sql = (
        "SELECT `"
        + "`, `".join(columns)
        + "` FROM `tmp`.`"
        + table
        + "` WHERE `"
        + date
        + "`='"
        + day
        + "' AND `scene`='home' AND `delivery_id`='"
        + delivery
        + "' ORDER BY `"
        + first[0]
        + "`, `"
        + first[2]
        + "` LIMIT 10"
    )
    rows = [
        [sub, item, rank, score, "POPULAR", TRAIN, PREDICT, "1"]
        for sub, item, rank, score in (
            ("A", "i", "1", "1.25"),
            ("A", "j", "2", "1.0"),
            ("B", "i", "1", "0.5"),
        )
    ]
    receipt = dict(
        dest,
        verified_at="2026-01-01T00:01:00Z",
        row_count=3,
        subjects=2,
        rows=rows,
        sql=sql,
        delivery_id=delivery,
    )
    stats = dict(
        rows=4,
        train_rows=2,
        valid_rows=1,
        test_rows=1,
        subjects=3,
        result_rows=3,
        short=2,
        empty=1,
    )
    job = dict(
        id=GRAPH,
        plan=copy.deepcopy(plan),
        digest=output,
        output_digest=output,
        model_digest="b" * 64,
        attempt="a_" + "c" * 32,
        phase="deliver",
        state="delivered",
        generation=1,
        approved_at="2026-01-01T00:00:00Z",
        decision="review text",
        cancel=False,
        error="",
        train_id=TRAIN,
        predict_id=PREDICT,
        metrics=stats,
        receipt=receipt,
        preview=[row[:5] for row in rows],
        target=target,
        targets=[target],
        destination=dest,
        delivery_id=delivery,
    )
    return job, plan, version


def cascade_fixture():
    job, plan, version = fixture()
    plan["config"].update(algorithm="rank_lr", params=dict(top_k=2, pool=5))
    nodes = []
    job.update(node_artifacts=[], node_runs=[])
    for i, (key, algorithm) in enumerate(
        (("tower", "torch_two_tower"), ("pop", "popular"), ("lr", "rank_lr"))
    ):
        config = dict(plan["config"], algorithm=algorithm, name="private display name")
        nodes.append(
            dict(
                id=key,
                config=config,
                stage="rank" if i == 2 else "recall",
                inputs=["tower", "pop"] if i == 2 else [],
                limit=2,
                diversity=0.5 if i == 2 else 0,
            )
        )
        job["node_runs"].append(dict(id=key, state="predicted"))
        job["node_artifacts"].append(
            dict(
                train=TRAIN if i == 2 else "a_" + ("a" if i else "b") * 32,
                model=digest([i, "model"]),
                predict=PREDICT if i == 2 else "a_" + ("d" if i else "e") * 32,
                output=job["output_digest"] if i == 2 else digest([i, "output"]),
            )
        )
    plan.update(cascade=dict(nodes=nodes))
    seal(job, plan)
    return job, plan, version


def seal(job, plan):
    plan["digest"] = ""
    plan["digest"] = digest(plan)
    job["plan"] = copy.deepcopy(plan)
    if "cascade" not in plan:
        return
    parts = [plan["digest"]]
    for node, saved in zip(plan["cascade"]["nodes"], job["node_artifacts"]):
        parts.extend([node["id"], saved["train"], saved["model"]])
    job["model_digest"] = digest(parts)


class TestReceipt(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name)
        self.db = self.path / "studio.db"

    def write(self, job, plan, version):
        with contextlib.closing(sqlite3.connect(self.db)) as conn, conn:
            conn.execute(
                "CREATE TABLE IF NOT EXISTS resources(project,kind,id,body, PRIMARY KEY(project,kind,id))"
            )
            for project, key, obj in (
                ("", "project", dict(id=PROJECT)),
                (PROJECT, "spark_graph", job),
                (PROJECT, "spark_plan", plan),
                (PROJECT, "feature_version", version),
            ):
                conn.execute(
                    "INSERT OR REPLACE INTO resources VALUES(?,?,?,?)",
                    (project, key, obj["id"], compact(obj)),
                )
            key = hashlib.sha256(rb'["a\u0026b","v1"]').hexdigest()
            conn.execute(
                "INSERT OR REPLACE INTO resources VALUES(?,?,?,?)",
                (PROJECT, "spark_version", key, compact(GRAPH)),
            )

    def test_both_destinations_read_only(self):
        for sink, day in (("user", "1998-04-23"), ("detail", "19980423")):
            self.write(*fixture(sink))
            before = self.db.read_bytes()
            req = bind(self.path, PROJECT, GRAPH, SITE)
            self.assertEqual(req["values"][0], day)
            self.assertEqual(req["target"]["sink"], sink)
            self.assertEqual(req, bind(self.db, PROJECT, GRAPH, SITE))
            self.assertEqual(before, self.db.read_bytes())
            for private in (b"review text", b"SELECT", b"POPULAR", b"feature_"):
                self.assertNotIn(private, compact(req))

    def test_hive_actual_rows_only(self):
        job, plan, version = fixture()
        plan.update(rows=4, digest="", hive=True)
        plan["digest"] = digest(plan)
        job["plan"] = copy.deepcopy(plan)
        version["hive"] = True
        self.write(job, plan, version)
        request = bind(self.path, PROJECT, GRAPH, SITE)
        self.assertEqual(request["raw_rows"], 4)
        self.assertTrue(request["hive"])
        version["rows"] = 100000
        self.write(job, plan, version)
        with self.assertRaises(ValueError):
            bind(self.path, PROJECT, GRAPH, SITE)

    def test_cascade_binds_approved_set_and_final_output(self):
        job, plan, version = cascade_fixture()
        self.write(job, plan, version)
        request = bind(self.db, PROJECT, GRAPH, SITE)
        self.assertEqual(
            [node["id"] for node in request["nodes"]], ["tower", "pop", "lr"]
        )
        self.assertEqual(request["nodes"][-1]["inputs"], ["pop", "tower"])
        self.assertEqual(request["nodes"][-1]["predict"], PREDICT)
        self.assertNotIn(b"private display name", compact(request))
        self.assertNotIn(b"feature_", compact(request))
        self.assertNotIn(b"SELECT", compact(request))
        for change in (
            lambda j: j["node_artifacts"].pop(1),
            lambda j: j["node_artifacts"].reverse(),
            lambda j: j["node_artifacts"][0].update(train=TRAIN),
            lambda j: j["node_artifacts"][0].update(model="0" * 64),
            lambda j: j["node_artifacts"][0].update(predict=j["attempt"]),
            lambda j: j["node_artifacts"][0].update(predict="../other"),
            lambda j: j["node_artifacts"][0].update(output="invalid"),
            lambda j: j["node_artifacts"][-1].update(predict="a_" + "1" * 32),
            lambda j: j["node_artifacts"][-1].update(output="0" * 64),
            lambda j: j.update(model_digest=j["node_artifacts"][-1]["model"]),
            lambda j: j["node_runs"][1].update(state="failed"),
            lambda j: j["node_runs"][1].update(id="tower"),
        ):
            modified = copy.deepcopy(job)
            change(modified)
            self.write(modified, plan, version)
            with self.subTest(change=change), self.assertRaises(ValueError):
                bind(self.db, PROJECT, GRAPH, SITE)

    def test_secondary_is_bound_to_its_own_model(self):
        for make in (fixture, cascade_fixture):
            job, plan, version = make()
            self.write(job, plan, version)
            self.assertNotIn(b"secondary", compact(bind(self.db, PROJECT, GRAPH, SITE)))
            config = plan["config"]
            gpu = {}
            if "cascade" in plan:
                config = plan["cascade"]["nodes"][0]["config"]
                plan["node_gpus"] = {"tower": gpu}
            else:
                plan["gpu"] = gpu
            for algorithm in (
                "torch_shared_bottom",
                "torch_mmoe",
                "torch_ple",
                "torch_esmm",
                "torch_stem",
            ):
                options = dict(secondary_version="feature_" + "d" * 32)
                config.update(
                    algorithm=algorithm, params=dict(config["params"], torch=options)
                )
                gpu.update(secondary_digest=digest([algorithm]))
                seal(job, plan)
                self.write(job, plan, version)
                req = bind(self.db, PROJECT, GRAPH, SITE)
                self.assertEqual(
                    req.get("nodes", [req])[0]["secondary"], gpu["secondary_digest"]
                )
                self.assertEqual(compact(req).count(b'"secondary"'), 1)
                self.assertNotIn(b"feature_", compact(req))
            for obj, key, bad in (
                (gpu, "secondary_digest", None),
                (gpu, "secondary_digest", "../fake"),
                (gpu, "secondary_digest", plan["input_digest"]),
                (options, "secondary_version", version["id"]),
                (options, "secondary_version", ""),
                (config, "algorithm", "torch_two_tower"),
            ):
                original = obj.pop(key)
                if bad is not None:
                    obj[key] = bad
                seal(job, plan)
                self.write(job, plan, version)
                with (
                    self.subTest(make=make, key=key, value=bad),
                    self.assertRaises(ValueError),
                ):
                    bind(self.db, PROJECT, GRAPH, SITE)
                obj[key] = original
            if "cascade" in plan:
                plan["node_gpus"] = {"pop": gpu}
                seal(job, plan)
                self.write(job, plan, version)
                with self.assertRaises(ValueError):
                    bind(self.db, PROJECT, GRAPH, SITE)

    def test_hinet_binds_scene_and_secondary_at_output_only(self):
        for make in (fixture, cascade_fixture):
            job, plan, version = make()
            opts = dict(secondary_version="feature_" + "d" * 32, scene_index=0)
            gpu = dict(secondary_digest=digest(["torch_hinet"]))
            config = plan["config"]
            config.update(
                algorithm="torch_hinet", params=dict(config["params"], torch=opts)
            )
            if "cascade" in plan:
                first, _, last = plan["cascade"]["nodes"]
                last["config"] = config
                plan["node_gpus"] = {last["id"]: gpu}
            else:
                plan["gpu"] = gpu

            def verify():
                seal(job, plan)
                self.write(job, plan, version)
                return bind(self.db, PROJECT, GRAPH, SITE)

            req = verify()
            self.assertEqual(
                req.get("nodes", [req])[-1]["secondary"], gpu["secondary_digest"]
            )
            self.assertNotIn(b"scene_index", compact(req))
            for invalid in (None, -1, len(version["columns"]), True):
                opts["scene_index"] = invalid
                with self.assertRaises(ValueError):
                    verify()
            opts["scene_index"] = 0
            secondary = gpu.pop("secondary_digest")
            with self.assertRaises(ValueError):
                verify()
            gpu["secondary_digest"] = secondary
            if "cascade" in plan:
                first["config"] = config
                plan["node_gpus"][first["id"]] = gpu
                with self.assertRaises(ValueError):
                    verify()

    def test_cross_project_unapproved_and_tampering(self):
        self.write(*fixture())
        for project, graph, site in (
            ("p_" + "f" * 32, GRAPH, SITE),
            (PROJECT, "g_" + "a" * 32, SITE),
            (PROJECT, GRAPH + ";", SITE),
            (PROJECT, GRAPH, dict(SITE, Alias="other")),
        ):
            with self.assertRaises(ValueError):
                bind(self.db, project, graph, site)
        for path, forged in (
            ("state", "published"),
            ("receipt", None),
            ("approved_at", None),
            ("receipt.sql", "DROP TABLE tmp.forbidden"),
            ("receipt.row_count", 4),
            ("target.table", "other"),
            ("destination.date", "1998-02-30"),
            ("metrics.rows", 4000),
            ("plan.rows", 1800000),
            ("generation", 2),
            ("train_id", PREDICT),
            ("attempt", "../"),
            ("delivery_id", "delivery_" + "0" * 64),
            ("preview", []),
        ):
            job, plan, version = fixture()
            obj = job
            for key in path.split(".")[:-1]:
                obj = obj[key]
            obj[path.split(".")[-1]] = forged
            self.write(job, plan, version)
            with self.subTest(path=path), self.assertRaises(ValueError):
                bind(self.db, PROJECT, GRAPH, SITE)
        job, plan, version = fixture()
        job["plan"]["rows"] = plan["rows"] = 1000000
        self.write(job, plan, version)
        with self.assertRaisesRegex(ValueError, "摘要"):
            bind(self.path, PROJECT, GRAPH, SITE)

    def configure(self):
        cfg = self.path / ".rr-private"
        cfg.mkdir(mode=0o700)
        cluster, hive = cfg / "cluster.env", cfg / "hive.env"
        cluster.write_text(
            "RR_SSH=test\nRR_ENV=/opt/test/env\nRR_JAVA_HOME=/opt/java\nRR_QUEUE=default\n"
        )
        hive.write_text("RR_HIVE_DATABASE=tmp\nRR_HIVE_PREFIX=test\n")
        for file in (cluster, hive):
            file.chmod(0o600)
        return cluster, hive

    def test_site_requires_private_files_and_default_queue(self):
        cluster, hive = self.configure()
        self.assertEqual(site_config(self.path), SITE)
        hive.chmod(0o644)
        with self.assertRaises(ValueError):
            site_config(self.path)
        hive.chmod(0o600)
        cluster.write_text(cluster.read_text().replace("default", "other"))
        with self.assertRaises(subprocess.CalledProcessError):
            site_config(self.path)

    def test_cli_only_sends_validated_binding(self):
        self.configure()
        self.write(*fixture())
        folder = self.path / "scripts"
        folder.mkdir()
        for name in (
            "verify-graph-hive.sh",
            "graph_hive_receipt.py",
            "graph_hive_readback.py",
        ):
            shutil.copyfile(Path(__file__).resolve().parent / name, folder / name)
        # No actual SSH client is visible. The substitute only parses the
        # generated shell program without executing it.
        for program in ("bash", "cat", "dirname"):
            (folder / program).symlink_to(shutil.which(program))
        (folder / "python3").symlink_to(sys.executable)
        stub = folder / "ssh"
        stub.write_text(
            '#!/bin/bash\ncat > "$HOME/request"\n/bin/bash -n "$HOME/request"\n'
        )
        stub.chmod(0o700)
        command = [
            "/bin/bash",
            str(folder / "verify-graph-hive.sh"),
            str(self.path),
            PROJECT,
        ]
        env = {"HOME": str(self.path), "PATH": str(folder)}
        invalid = subprocess.run(
            command + ["g_" + "0" * 32], env=env, capture_output=True
        )
        self.assertNotEqual(invalid.returncode, 0)
        self.assertFalse((self.path / "request").exists())
        subprocess.run(command + [GRAPH], env=env, check=True)
        request = (self.path / "request").read_text()
        self.assertIn("--queue default", request)
        self.assertIn("GRAPH_HIVE_VERIFIED", request)
        self.assertNotIn("review text", request)
        self.assertNotIn("DROP TABLE", request)

    def test_ownership_and_physical_location(self):
        self.write(*fixture())
        req = bind(self.path, PROJECT, GRAPH, SITE)
        root, target = "hdfs://example/user/test/readyrec-" + GRAPH, req["target"]
        types = [
            "string",
            "string",
            "int",
            "double",
            "string",
            "string",
            "string",
            "bigint",
        ] + ["string"] * 3
        desc = list(zip(target["columns"] + target["partitions"], types)) + [
            ("Type", "EXTERNAL"),
            ("Provider", "hive"),
            (
                "InputFormat",
                "org.apache.hadoop.hive.ql.io.parquet.MapredParquetInputFormat",
            ),
            ("Owner", "test"),
            ("Location", root + "/hive/" + target["table"]),
        ]
        properties = [("readyrec.run", GRAPH), ("readyrec.delivery", req["values"][2])]
        partitions = [
            (
                "/".join(
                    k + "=" + v for k, v in zip(target["partitions"], req["values"])
                ),
            )
        ]
        part = [
            ("# Detailed Partition Information", ""),
            ("Location", root + "/delivery/" + req["values"][2]),
        ]

        class Catalog:
            def sql(self, query):
                if query.startswith("DESCRIBE FORMATTED "):
                    self.rows = part if " PARTITION (" in query else desc
                elif query.startswith("SHOW TBLPROPERTIES "):
                    self.rows = properties
                elif query.startswith("SHOW PARTITIONS "):
                    self.rows = partitions
                else:
                    raise AssertionError("unexpected SQL")
                return self

            def take(self, n):
                return self.rows[:n]

        expected = part[1][1]
        self.assertEqual(metadata(Catalog(), req, root, {"test"})[1], expected)
        part.extend([("# Detailed Table Information", ""), desc[-1]])
        self.assertEqual(metadata(Catalog(), req, root, {"test"})[1], expected)
        part[1], part[-1] = part[-1], part[1]
        with self.assertRaisesRegex(RuntimeError, "PARTITION_LOCATION"):
            metadata(Catalog(), req, root, {"test"})
        part[1] = ("Location", expected)
        del part[2:]
        for rows, forged in (
            (part, ("Location", root)),
            (desc, ("Owner", "other")),
            (partitions, ("unexpected",)),
            (properties, ("readyrec.run", "other")),
        ):
            rows.append(forged)
            with self.assertRaises(RuntimeError):
                metadata(Catalog(), req, root, {"test"})
            rows.pop()

    @unittest.skipUnless(
        os.getenv("RR_TEST_GRAPH_HIVE_LOCAL") == "1", "requires local PySpark"
    )
    def test_local_spark_readback(self):
        from pyspark.sql import SparkSession, functions as F

        spark = (
            SparkSession.builder.master("local[2]")
            .appName("graph-verify-test")
            .config("spark.ui.enabled", "false")
            .config("spark.hadoop.fs.defaultFS", "file:///")
            .config("spark.sql.shuffle.partitions", "2")
            .config("spark.sql.catalogImplementation", "in-memory")
            .config("spark.sql.warehouse.dir", str(self.path / "warehouse"))
            .getOrCreate()
        )
        self.addCleanup(spark.stop)
        sc = spark.sparkContext
        sc.setLogLevel("ERROR")
        self.assertTrue(sc.master.startswith("local"))
        jvm = sc._jvm
        fs = jvm.org.apache.hadoop.fs.FileSystem.getLocal(sc._jsc.hadoopConfiguration())
        files = self.path / "files"
        files.mkdir()
        (files / "a").write_bytes(b"abcd")
        (files / "b").write_bytes(b"ef")
        self.assertEqual(
            artifact(jvm, fs, [jvm.org.apache.hadoop.fs.Path(str(files))]),
            hashlib.sha256(b"a:4:abcdb:2:ef").hexdigest(),
        )
        # Local listStatus() returns qualified file: paths even when the root
        # has no scheme. Only the relative model path belongs in the digest.
        (files / "meta").mkdir()
        (files / "meta" / "part").write_bytes(b"xy")
        expected = hashlib.sha256(b"a:4:abcdb:2:efmeta/part:2:xy").hexdigest()
        for root in (str(files), files.as_uri()):
            self.assertEqual(
                artifact(jvm, fs, [jvm.org.apache.hadoop.fs.Path(root)]), expected
            )
        self.write(*fixture())
        req = bind(self.path, PROJECT, GRAPH, SITE)
        features = spark.sql("""SELECT * FROM VALUES ('A','train'),('B','train'),('C','valid'),('A','test')
                               AS x(user,split)""")
        predictions = spark.sql("""SELECT * FROM VALUES ('A','i','POPULAR',1,1.25D),('A','j','POPULAR',2,1.0D),
                ('B','i','POPULAR',1,0.5D),('C','','NO_CANDIDATE',0,0.0D) AS x(subject,item,reason,rank,score)""")
        physical = (
            predictions.where("rank>0")
            .select(
                "subject",
                "item",
                "rank",
                "score",
                "reason",
                F.lit(TRAIN),
                F.lit(PREDICT),
                F.lit(1).cast("long"),
            )
            .toDF(*req["target"]["columns"])
        )
        actual = physical
        for name, value in zip(req["target"]["partitions"], req["values"]):
            actual = actual.withColumn(name, F.lit(value))
        result = compare(spark, req, features, predictions, actual, physical)
        self.assertEqual(
            (
                result["delivered_subjects"],
                result["max_rank"],
                result["difference_rows"],
            ),
            (2, 2, 0),
        )
        with self.assertRaisesRegex(RuntimeError, "CATALOG_DATA"):
            equal_rows(
                actual, actual.withColumn("score", F.col("score") + 0.01), "CATALOG"
            )
        with self.assertRaisesRegex(RuntimeError, "CATALOG_DATA"):
            equal_rows(actual, actual.union(actual.limit(1)), "CATALOG")
        with self.assertRaisesRegex(RuntimeError, "RANK_COVERAGE"):
            compare(
                spark,
                req,
                features,
                predictions.withColumn("rank", F.lit(1)),
                actual,
                physical,
            )

    @unittest.skipUnless(
        os.getenv("RR_TEST_GRAPH_HIVE_LOCAL") == "1", "requires local PySpark"
    )
    def test_local_cascade_digests_and_lineage(self):
        from pyspark.sql import SparkSession, functions as F

        spark = (
            SparkSession.builder.master("local[2]")
            .appName("cascade-verify-test")
            .config("spark.ui.enabled", "false")
            .config("spark.hadoop.fs.defaultFS", "file:///")
            .config("spark.sql.shuffle.partitions", "2")
            .config("spark.sql.catalogImplementation", "in-memory")
            .config("spark.sql.warehouse.dir", str(self.path / "warehouse"))
            .getOrCreate()
        )
        self.addCleanup(spark.stop)
        sc = spark.sparkContext
        sc.setLogLevel("ERROR")
        self.assertTrue(sc.master.startswith("local"))
        jvm = sc._jvm
        fs = jvm.org.apache.hadoop.fs.FileSystem.getLocal(sc._jsc.hadoopConfiguration())
        path = jvm.org.apache.hadoop.fs.Path
        self.write(*cascade_fixture())
        req = bind(self.db, PROJECT, GRAPH, SITE)
        root = self.path / ("readyrec-" + GRAPH)
        req["feature"] = digest(dict(format=1))
        for node in req["nodes"]:
            base = root / node["train"]
            (base / "input").mkdir(parents=True)
            (base / "input" / "feature.json").write_bytes(compact(dict(format=1)))
            model = [base / "features", base / "model"]
            output = root / node["predict"] / "predictions"
            for p in model + [output]:
                p.mkdir(parents=True)
                (p / "part").write_text(node["id"])
            node["model"] = artifact(jvm, fs, [path(str(p)) for p in model])
            node["output"] = artifact(jvm, fs, [path(str(output))])
        self.assertEqual(
            verify_artifacts(jvm, fs, path, req, str(root)), dict(format=1)
        )
        first = req["nodes"][0]
        for p, error in (
            (root / first["predict"] / "predictions" / "part", "PREDICTION_DIGEST"),
            (root / first["train"] / "model" / "part", "MODEL_DIGEST"),
            (root / first["train"] / "input" / "feature.json", "INPUT_DIGEST"),
        ):
            original = p.read_bytes()
            p.write_bytes(b"x" * len(original))
            with self.assertRaisesRegex(RuntimeError, error):
                verify_artifacts(jvm, fs, path, req, str(root))
            p.write_bytes(original)

        self.check_secondary_manifests(jvm, fs, path, copy.deepcopy(req), root)

        def recommendations(reason):
            return spark.sql(
                """SELECT * FROM VALUES ('A','i',1,0.5D,'%s'),('B','',0,0.0D,'NO_CANDIDATE')
                             AS x(subject,item,rank,score,reason)"""
                % reason
            )

        frames = dict(
            pop=recommendations("POPULAR@pop"),
            tower=recommendations("TORCH_TWO_TOWER@tower"),
            lr=recommendations("RANK_LR@pop,tower,lr+mmr"),
        )
        verify_lineage(req["nodes"], lambda n: frames[n["id"]])
        for forged in (
            recommendations("RANK_LR@tower,lr"),
            recommendations("RANK_LR@tower,pop,lr"),
            frames["lr"].withColumn(
                "item", F.when(F.col("rank") > 0, "other").otherwise("")
            ),
        ):
            frames["lr"] = forged
            with self.assertRaisesRegex(RuntimeError, "CANDIDATE_LINEAGE"):
                verify_lineage(req["nodes"], lambda n: frames[n["id"]])

    def check_secondary_manifests(self, jvm, fs, path, req, root):
        nodes = req["nodes"]
        counts = dict(train=2, valid=1, test=1)
        data = {
            name + ".jsonl": name.encode() for name in ("ratings", "users", "movies")
        }
        sources = {
            key: hashlib.sha256(value).hexdigest() for key, value in data.items()
        }
        for hive in (False, True):
            primary = (
                dict(format=2, tables=[dict(rows=4)])
                if hive
                else dict(format=1, sources=sources)
            )
            primary.update(counts=counts, label_kind="binary")
            req.update(hive=hive, feature=digest(primary))
            for i, node in enumerate(nodes):
                train = root / node["train"]
                (train / "input" / "feature.json").write_bytes(compact(primary))
                if i == 1:
                    continue
                other = train / "other"
                other.mkdir(exist_ok=True)
                secondary = dict(primary, threshold=i + 2)
                node["secondary"] = digest(secondary)
                (other / "feature.json").write_bytes(compact(secondary))
                for name, value in data.items():
                    if hive:
                        (other / name).unlink()
                    else:
                        (other / name).write_bytes(value)

            single = dict(nodes[0], hive=hive, feature=req["feature"])
            for request in (req, single):
                self.assertEqual(
                    verify_artifacts(jvm, fs, path, request, str(root)), primary
                )
                folder = root / nodes[0]["train"] / "other"
                manifest = folder / "feature.json"
                original = manifest.read_bytes()
                manifest.unlink()
                with self.assertRaisesRegex(RuntimeError, "SECONDARY_MISSING"):
                    verify_artifacts(jvm, fs, path, request, str(root))
                manifest.write_bytes(
                    (root / nodes[2]["train"] / "other" / "feature.json").read_bytes()
                )
                with self.assertRaisesRegex(RuntimeError, "SECONDARY_DIGEST"):
                    verify_artifacts(jvm, fs, path, request, str(root))
                manifest.write_bytes(original)
                if not hive:
                    (folder / "ratings.jsonl").write_bytes(b"changed")
                    with self.assertRaisesRegex(
                        RuntimeError, "SECONDARY_SOURCE_DIGEST"
                    ):
                        verify_artifacts(jvm, fs, path, request, str(root))
                    (folder / "ratings.jsonl").write_bytes(data["ratings.jsonl"])

            other = root / nodes[-1]["train"] / "other" / "feature.json"
            mismatched = dict(primary, counts=dict(train=1, valid=2, test=1))
            nodes[-1]["secondary"] = digest(mismatched)
            other.write_bytes(compact(mismatched))
            with self.assertRaisesRegex(RuntimeError, "SECONDARY_INPUT"):
                verify_artifacts(jvm, fs, path, req, str(root))


if __name__ == "__main__":
    unittest.main()

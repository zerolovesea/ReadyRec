"""仅操作本次 MovieLens 回放的临时外部表。已授权库模式禁止库级 DDL。"""

import json
import os
import re
import sys
from pathlib import Path

TABLES = {
    "hive_detail": ("detail", ["seed_id", "item_id", "pos"], "dt"),
    "hive_user": ("user", ["user_id", "course_id", "ranking"], "biz_date"),
}
TYPES = ["string", "string", "int", "string", "string", "bigint", "string"]


def require(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def namespace(run, database, prefix):
    require(re.fullmatch("[a-f0-9]{24}", run), "invalid run")
    if database or prefix:
        require(re.fullmatch("[a-z][a-z0-9_]{0,63}", database), "invalid database")
        require(re.fullmatch("[a-z][a-z0-9_]{0,25}", prefix), "invalid prefix")
        return database, prefix + "_", "_" + run
    return "rr_" + run, "rec_", ""


def layouts(run, database, prefix):
    db, stem, suffix = namespace(run, database, prefix)
    for sink, (table, names, date) in TABLES.items():
        yield (
            sink,
            {
                "parent": "replay",
                "table": f"{db}.{stem}{table}{suffix}",
                "columns": names + ["reason", "build_id", "generation", "valid_until"],
                "partitions": [date, "scene", "delivery_id"],
                "date_formats": ["yyyyMMdd", "yyyy-MM-dd"],
                "queue": "default",
                "submit": str(Path(os.environ["SPARK_HOME"]) / "bin/spark-submit"),
                "jar": str(Path.cwd() / "worker.jar"),
            },
        )


def configure(run, database, prefix):
    """登记入口均绑定同一个回放目录。登录材料不进入浏览器。"""
    replay = json.loads(Path("receiver.json").read_bytes())
    require(
        replay["hdfs_uri"] == f"readyrec-{run}/deliveries", "unexpected replay root"
    )
    with Path("sinks.yaml").open("a") as sinks:
        for sink, cfg in layouts(run, database, prefix):
            with Path(f"{sink}.json").open("x") as credentials:
                json.dump(dict(replay, spark_hive=cfg), credentials)
            scopes = dict(
                driver="hive",
                connection_ref=sink,
                modes=["append"],
                by=["subject"],
                scenes=["home"],
                max_k=20,
            )
            sinks.write(f"  {sink}: {json.dumps(scopes)}\n")


class Fixture:
    def __init__(self, spark, run, root, database="", prefix=""):
        self.sql = spark.sql
        self.exists = spark._jsparkSession.catalog().tableExists
        self.db, self.stem, self.suffix = namespace(run, database, prefix)
        self.prefix = prefix
        self.database = database
        self.marker = run
        self.catalog = f"{root}/hive-catalog/{self.db}"
        self.tables = f"{root}/deliveries/hive/{self.db}"
        require(
            re.fullmatch(r"[a-zA-Z0-9.:/_-]+/readyrec-" + run, root)
            and ".." not in root,
            "unexpected workspace",
        )

    def create(self):
        # 不复用同名库。库目录与表文件分开，DROP DATABASE 不负责删除交付文件。
        if not self.database:
            self.sql(
                f"CREATE DATABASE {self.db} LOCATION '{self.catalog}' "
                f"WITH DBPROPERTIES ('readyrec.run'='{self.marker}')"
            )
        else:
            require(not self.existing(), "unexpected replay table collision")
        for _, layout in layouts(self.marker, self.database, self.prefix):
            name = layout["table"].split(".")[1]
            table = f"`{self.db}`.`{name}`"
            cols = ", ".join(
                f"`{name}` {kind}" for name, kind in zip(layout["columns"], TYPES)
            )
            keys = ", ".join(f"`{name}` string" for name in layout["partitions"])
            location = self.tables + "/" + name
            self.sql(
                f"CREATE EXTERNAL TABLE {table} ({cols}) PARTITIONED BY ({keys}) "
                f"STORED AS PARQUET LOCATION '{location}' "
                f"TBLPROPERTIES ('readyrec.run'='{self.marker}')"
            )
        require(len(self.owned()) == len(TABLES), "external tables not visible")

    def existing(self):
        """共享测试库只查询本次生成的两个精确表名，不扫描其他表。"""
        if self.database:
            candidates = (self.stem + v[0] + self.suffix for v in TABLES.values())
            return [name for name in candidates if self.exists(self.db, name)]
        details = {
            row[0]: row[1]
            for row in self.sql(f"DESCRIBE DATABASE EXTENDED {self.db}").collect()
        }
        require(
            details["Location"].rstrip("/") == self.catalog
            and f"(readyrec.run,{self.marker})" in details["Properties"],
            "database ownership mismatch",
        )
        names = [
            row.tableName for row in self.sql(f"SHOW TABLES IN {self.db}").collect()
        ]
        require(
            set(names) <= {self.stem + v[0] for v in TABLES.values()},
            "unexpected table",
        )
        return names

    def owned(self):
        """先逐项复核本次随机所有权标记、外部类型及真实地址，再允许回查或清理。"""
        names = self.existing()
        for name in names:
            table = f"`{self.db}`.`{name}`"
            fields = {
                row[0]: row[1]
                for row in self.sql(f"DESCRIBE TABLE EXTENDED {table}").collect()
            }
            props = dict(self.sql(f"SHOW TBLPROPERTIES {table}").collect())
            require(
                fields["Type"] == "EXTERNAL"
                and fields["Location"].rstrip("/") == self.tables + "/" + name
                and props["readyrec.run"] == self.marker,
                "table ownership mismatch",
            )
        return names

    def clean(self):
        if (
            not self.database
            and not self.sql(f"SHOW DATABASES LIKE '{self.db}'").count()
        ):
            return
        for name in self.owned():
            self.sql(f"DROP TABLE `{self.db}`.`{name}`")
        if self.database:
            require(not self.existing(), "replay table retained")
            return
        self.sql(f"DROP DATABASE {self.db} RESTRICT")
        require(
            not self.sql(f"SHOW DATABASES LIKE '{self.db}'").count(),
            "database retained",
        )

    def verify(self):
        """独立客户端按浏览器交付号回查，避免把仅有 HDFS 的签收误作 Hive 验收。"""
        name = self.stem + "user" + self.suffix
        require(name in self.owned(), "missing user table")
        (ledger,) = Path("ledger/spark-deliveries").glob("*.receipt")
        receipt = json.loads(ledger.read_bytes())
        batch = json.loads(ledger.with_suffix(".json").read_bytes())
        delivery = receipt["delivery_id"]
        spec = batch["spec"]
        require(
            re.fullmatch(r"delivery_[0-9a-f]{64}", delivery)
            and re.fullmatch(r"hive-[0-9a-f]{64}", receipt["receipt"])
            and ledger.stem == batch["delivery_id"] == delivery
            and receipt["digest"] == batch["digest"]
            and spec["sink_id"] == "hive_user"
            and spec["business_date"] == "1998-04-23"
            and spec["scene"] == "home"
            and receipt["top_k"] == spec["top_k"] == 20
            and receipt["keys"] == 943
            and receipt["empty"] == 0
            and receipt["row_count"] == 17526,
            "unexpected receipt",
        )
        table = f"`{self.db}`.`{name}`"
        partition = f"biz_date=1998-04-23/scene=home/delivery_id={delivery}"
        require(
            [row[0] for row in self.sql(f"SHOW PARTITIONS {table}").collect()]
            == [partition],
            "expected a single new partition",
        )
        result = self.sql(f"""
            SELECT count(*), count(DISTINCT user_id), count(DISTINCT user_id, course_id),
                   count(DISTINCT user_id, ranking), min(ranking), max(ranking),
                   min(build_id), max(build_id), min(generation), max(generation)
            FROM {table}
            WHERE biz_date='1998-04-23' AND scene='home' AND delivery_id='{delivery}'
        """).first()
        require(
            tuple(result)
            == (
                17526,
                943,
                17526,
                17526,
                1,
                20,
                spec["build_id"],
                spec["build_id"],
                receipt["generation"],
                receipt["generation"],
            ),
            "Hive SQL readback mismatch",
        )
        print("HIVE_READBACK_OK", receipt["receipt"], delivery, 943, 17526, flush=True)


def main(action):
    os.umask(0o077)
    run = Path("OWNER").read_text()
    require(
        re.fullmatch("[a-f0-9]{24}", run)
        and os.environ["RUN"] == run
        and os.environ["RR_SPARK_HIVE"] == "1"
        and os.environ["RR_QUEUE"] == "default"
        and os.environ["RR_HDFS_TARGET"] == f"readyrec-{run}/deliveries"
        and action in ("configure", "create", "verify", "clean"),
        "expected isolated Hive replay",
    )
    database = os.environ.get("RR_HIVE_DATABASE", "")
    prefix = os.environ.get("RR_HIVE_PREFIX", "")
    namespace(run, database, prefix)
    # 重连或清理时不得切换授权库，也不得回退至创建临时库。
    scope = Path("hive-scope.json")
    expected = {"run": run, "database": database, "prefix": prefix}
    if action == "configure":
        configure(run, database, prefix)
        with scope.open("x") as out:
            json.dump(expected, out)
        return
    require(json.loads(scope.read_bytes()) == expected, "Hive replay scope changed")
    from pyspark.sql import SparkSession

    spark = SparkSession.builder.enableHiveSupport().getOrCreate()
    try:
        sc = spark.sparkContext
        jvm = sc._jvm
        fs = jvm.org.apache.hadoop.fs.FileSystem.get(sc._jsc.hadoopConfiguration())
        # 必须连接已部署的 Metastore，禁止在提交端意外回退到内置 Derby。
        hive = jvm.org.apache.hadoop.hive.conf.HiveConf()
        require(
            sc.master == "yarn"
            and spark.conf.get("spark.sql.catalogImplementation") == "hive"
            and hive.get("hive.metastore.uris", "").strip()
            and fs.getUri().getScheme() == "hdfs",
            "expected YARN, HDFS and a managed Hive catalog",
        )
        root = fs.getWorkingDirectory().toString().rstrip("/") + "/readyrec-" + run
        workspace = Fixture(spark, run, root, database, prefix)
        if action == "create":
            workspace.create()
        else:
            if action == "verify":
                workspace.verify()
            workspace.clean()
        print("HIVE_CATALOG_OK", action, sc.applicationId, flush=True)
    finally:
        spark.stop()


if __name__ == "__main__":
    main(sys.argv[1])

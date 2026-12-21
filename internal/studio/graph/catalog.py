"""Trusted read-only Hive adapter. All names come from the scoped Go gateway."""

import hashlib
import json
import re
import select
import struct
import sys
from urllib.parse import unquote

from pyspark.sql import SparkSession, Window, functions as F


class Refused(Exception):
    pass


def check(ok, reason):
    if not ok:
        raise Refused(reason)


def identifier(s):
    return bool(re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]{0,63}", s))


def qualified(q):
    check(identifier(q["database"]) and identifier(q["table"]), "NAME")
    return "`{}`.`{}`".format(q["database"], q["table"])


def metadata(q, clause=""):
    rows = spark.sql("DESCRIBE FORMATTED " + qualified(q) + clause).take(2049)
    check(len(rows) <= 2048, "SCHEMA")
    keys, info = [], {}
    section = ""
    for row in rows:
        name = (row[0] or "").strip()
        if name.startswith("#") and not name.startswith("# col_name"):
            section = name
        elif section == "# Partition Information" and name and not name.startswith("#"):
            check(identifier(name), "SCHEMA")
            keys.append(name)
        elif section.startswith("# Detailed") and name and row[1]:
            info.setdefault(name, row[1].strip())
    return keys, info


def partition_keys(q):
    keys, info = metadata(q)
    check(
        info.get("Type") in ("MANAGED", "EXTERNAL")
        and info.get("Provider", "").lower()
        in ("parquet", "orc", "hive", "csv", "json", "text"),
        "TYPE",
    )
    return keys, info


def valid_value(v):
    return (
        bool(re.fullmatch(r"[a-zA-Z0-9_.:+ -]{1,128}", v))
        and v != "__HIVE_DEFAULT_PARTITION__"
    )


def describe(q):
    keys, _ = partition_keys(q)
    fields = spark.table(qualified(q)).schema.fields
    cols = []
    allowed = q["allowed"]
    for field in fields:
        name = field.name
        if "*" not in allowed and name not in allowed:
            check(name not in keys, "PARTITION")
            continue
        datatype = field.dataType.simpleString()
        scalar = datatype.split("(")[0] in {
            "string",
            "boolean",
            "int",
            "tinyint",
            "smallint",
            "bigint",
            "date",
            "timestamp",
            "timestamp_ntz",
            "decimal",
            "float",
            "double",
            "char",
            "varchar",
        }
        cols.append(
            dict(
                name=name,
                type=datatype if scalar else field.dataType.typeName(),
                partition=name in keys,
                selectable=scalar and identifier(name) and name.lower() != "__rr_id",
            )
        )
    parts = []
    truncated = False
    if keys:
        rows = spark.sql("SHOW PARTITIONS " + qualified(q)).take(501)
        truncated = len(rows) > 500
        for row in rows[:500]:
            part = dict(pair.split("=", 1) for pair in row[0].split("/"))
            part = {k: unquote(v) for k, v in part.items()}
            if sorted(part) == sorted(keys) and all(
                valid_value(v) for v in part.values()
            ):
                parts.append(part)
            else:
                truncated = True
    return dict(columns=cols, partitions=parts, truncated=truncated)


def projection(q):
    """Bound physical reads before executing the projection. Partition filters
    are also applied to the logical table so Hive authorization is preserved."""
    keys, info = partition_keys(q)
    partition = q["partition"]
    check(
        sorted(partition) == sorted(keys)
        and all(valid_value(v) for v in partition.values()),
        "PARTITION",
    )
    if keys:
        clause = ", ".join("`{}`='{}'".format(k, partition[k]) for k in keys)
        _, info = metadata(q, " PARTITION (" + clause + ")")
    location = Path(info["Location"])
    check(
        location.toUri().getScheme() == "hdfs"
        and location.getFileSystem(conf).getUri().equals(fs.getUri()),
        "STORAGE",
    )
    stat = fs.getContentSummary(location)
    check(
        stat.getLength() <= 64 * 1024 * 1024 and stat.getFileCount() <= 2048, "PHYSICAL"
    )
    columns = q["columns"]
    check(all(identifier(c) for c in columns), "SCHEMA")
    frame = spark.table(qualified(q))
    for key in keys:
        frame = frame.filter(F.col(key) == F.lit(partition[key]))
    fields = {f.name: f.dataType.typeName() for f in frame.schema}
    check(
        all(
            c in fields
            and fields[c] not in ("binary", "map", "array", "struct", "void")
            for c in columns
        ),
        "SCHEMA",
    )
    return frame.select(
        *[F.coalesce(F.col(c).cast("string"), F.lit("")).alias(c) for c in columns]
    )


def sizes(frame, maximum):
    sizes = [F.length(F.encode(F.col(c), "UTF-8")) for c in frame.columns]
    longest = F.greatest(*sizes) if len(sizes) > 1 else sizes[0]
    n, total, largest = frame.agg(
        F.count("*"), F.sum(sum(sizes)), F.max(longest)
    ).first()
    check(
        n <= maximum and (largest or 0) <= 4096 and (total or 0) <= 32 * 1024 * 1024,
        "BUDGET",
    )
    return n, total or 0


def freeze(q):
    batch = q["batch"]
    check(
        re.fullmatch("s_[a-f0-9]{32}", batch) and fs.getUri().getScheme() == "hdfs",
        "STORAGE",
    )
    base = "readyrec-hive/" + batch
    root = Path(fs.getWorkingDirectory(), base)
    perm = sc._jvm.org.apache.hadoop.fs.permission.FsPermission("700")
    check(not fs.exists(root) and fs.mkdirs(root, perm), "STORAGE")
    out = []
    cells = total = 0
    for i, table in enumerate(q["tables"]):
        df = projection(table).limit(100001).persist()
        columns = table["columns"]
        try:
            n, size = sizes(df, 100000)
            check(n > 0, "EMPTY")
            cells += n * len(columns)
            total += size
            check(cells <= 1800000 and total <= 32 * 1024 * 1024, "BUDGET")
            path = Path(root, str(i)).toString()
            index = F.row_number().over(Window.orderBy(*columns)).cast("long")
            df.withColumn("__rr_id", index).write.parquet(path)
        finally:
            df.unpersist()
        rows = spark.read.parquet(path).orderBy("__rr_id").select(*columns).collect()
        check(len(rows) == n, "STORAGE")
        digest = hashlib.sha256()
        for row in rows:
            for value in row:
                raw = value.encode("utf-8")
                digest.update(struct.pack(">I", len(raw)))
                digest.update(raw)
        out.append(dict(rows=rows, digest=digest.hexdigest()))
    return dict(tables=out)


def execute(q):
    action = q["op"]
    if action == "list":
        names = set()
        db = q.get("database")
        for prefix in q["patterns"]:
            check(
                (identifier(prefix) or not prefix) and (not db or identifier(db)),
                "NAME",
            )
            stmt = (
                "SHOW TABLES IN `{}` LIKE '{}*'".format(db, prefix)
                if db
                else "SHOW DATABASES LIKE '{}'".format(prefix)
            )
            for row in spark.sql(stmt).toLocalIterator():
                name = row[1] if db else row[0]
                if (
                    identifier(name)
                    and (not db or (not row[2] and name.startswith(prefix)))
                    and q["search"] in name.lower()
                ):
                    names.add(name)
                    if len(names) > 500:
                        break
        return dict(items=sorted(names)[:500], truncated=len(names) > 500)
    if action == "describe":
        return describe(q)
    if action == "preview":
        df = projection(q).limit(51).persist()
        try:
            n, _ = sizes(df, 51)
            rows = df.take(50)
            size = sum(len(v.encode("utf-8")) for row in rows for v in row)
            return dict(columns=q["columns"], rows=rows, bytes=size, truncated=n > 50)
        finally:
            df.unpersist()
    check(action == "freeze", "NAME")
    return freeze(q)


spark = SparkSession.builder.enableHiveSupport().getOrCreate()
sc = spark.sparkContext
conf = sc._jsc.hadoopConfiguration()
fs = sc._jvm.org.apache.hadoop.fs.FileSystem.get(conf)
Path = sc._jvm.org.apache.hadoop.fs.Path
try:
    while select.select([sys.stdin], [], [], 90)[0]:
        line = sys.stdin.readline()
        if not line:
            break
        try:
            response = dict(data=execute(json.loads(line)))
        except Refused as error:
            response = dict(error=str(error))
        except Exception as error:
            response = dict(error="QUERY", kind=type(error).__name__)
        response["app"] = sc.applicationId
        print(
            "RRHIVE " + json.dumps(response, ensure_ascii=False, separators=(",", ":")),
            flush=True,
        )
finally:
    spark.stop()

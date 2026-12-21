"""Independent read-only Spark job. Input is the locally validated receipt, never SQL."""

import base64
import hashlib
import json
import re
import struct
import sys


def check(condition, stage):
    if not condition:
        raise RuntimeError("GRAPH_MISMATCH " + stage)


def digest_file(jvm, fs, md, path):
    raw = fs.open(path)
    try:
        stream = jvm.java.security.DigestInputStream(raw, md)
        null = jvm.org.apache.commons.io.output.NullOutputStream()
        jvm.org.apache.commons.io.IOUtils.copyLarge(stream, null)
    finally:
        raw.close()


def artifact(jvm, fs, paths):
    # Mirrors StudioGraph.artifact. A manifest of file lengths alone would
    # permit replacement with different bytes of the same length.
    md = jvm.java.security.MessageDigest.getInstance("SHA-256")

    def walk(folder, depth=0, parent=""):
        entries = fs.listStatus(folder)
        check(depth <= 6 and len(entries) <= 512, "ARTIFACT_DEPTH")
        for entry in entries:
            check(not entry.isSymlink(), "ARTIFACT_LINK")
            name = parent + entry.getPath().getName()
            if entry.isDirectory():
                yield from walk(entry.getPath(), depth + 1, name + "/")
            else:
                yield name, entry

    for path in paths:
        files = sorted(walk(path), key=lambda pair: pair[0])
        check(0 < len(files) <= 512, "ARTIFACT_COUNT")
        for name, entry in files:
            check(
                entry.isFile() and not entry.isSymlink() and entry.getLen() <= 1 << 30,
                "ARTIFACT_FILE",
            )
            prefix = "{}:{}:".format(name, entry.getLen())
            md.update(bytearray(prefix, "utf8"))
            digest_file(jvm, fs, md, entry.getPath())
    return bytes(md.digest()).hex()


def metadata(spark, req, root, owners):
    target = req["target"]
    table = "`{}`.`{}`".format(target["database"], target["table"])
    columns, keys = target["columns"], target["partitions"]
    values = req["values"]
    partition = ", ".join("`{}`='{}'".format(k, v) for k, v in zip(keys, values))

    def describe(suffix):
        rows = spark.sql("DESCRIBE FORMATTED " + table + suffix).take(257)
        check(len(rows) <= 256, "DESCRIBE_LIMIT")
        return [((row[0] or "").strip(), (row[1] or "").strip()) for row in rows]

    entries = describe("")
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
    check(entries[:11] == list(zip(columns + keys, types)), "FIELD_MAPPING")
    info = dict(entries)
    check(
        info.get("Type") == "EXTERNAL"
        and info.get("Provider") == "hive"
        and info.get("InputFormat")
        == "org.apache.hadoop.hive.ql.io.parquet.MapredParquetInputFormat",
        "TABLE_FORMAT",
    )
    check(info.get("Owner") in owners, "TABLE_OWNER")
    check(
        info.get("Location", "").rstrip("/") == root + "/hive/" + target["table"],
        "TABLE_LOCATION",
    )
    properties = dict(
        (r[0], r[1]) for r in spark.sql("SHOW TBLPROPERTIES " + table).take(257)
    )
    check(
        properties.get("readyrec.run") == req["job"]
        and properties.get("readyrec.delivery") == values[2],
        "TABLE_BINDING",
    )
    specs = [row[0] for row in spark.sql("SHOW PARTITIONS " + table).take(2)]
    check(specs == ["/".join(k + "=" + v for k, v in zip(keys, values))], "PARTITIONS")
    physical = root + "/delivery/" + values[2]
    # Spark also describes the parent table after the partition. A dict
    # collapses the two Location fields, losing the partition's own URI.
    part = describe(" PARTITION (" + partition + ")")
    headers = [
        i for i, (k, _) in enumerate(part) if "Detailed Partition Information" in k
    ]
    check(len(headers) == 1, "PARTITION_SECTION")
    locations = []
    for key, value in part[headers[0] + 1 :]:
        if key.startswith("#"):
            break
        if key.rstrip(":") == "Location":
            locations.append(value.rstrip("/"))
    check(locations == [physical], "PARTITION_LOCATION")
    return table, physical


def equal_rows(left, right, stage):
    check(left.dtypes == right.dtypes, stage + "_SCHEMA")
    # Both directions and ALL are essential: a distinct-set check would miss
    # duplication of a previously valid rank while omitting another record.
    check(
        not left.exceptAll(right).take(1) and not right.exceptAll(left).take(1),
        stage + "_DATA",
    )


def compare(spark, req, features, predictions, actual, physical):
    from pyspark.sql import functions as F

    stats = req["stats"]
    k = max(1, req["top_k"])
    columns, keys = req["target"]["columns"], req["target"]["partitions"]
    counts = {row[0]: row[1] for row in features.groupBy("split").count().collect()}
    check(
        counts == {fold: stats[fold + "_rows"] for fold in ("train", "valid", "test")},
        "FOLD_COUNTS",
    )
    check(
        dict(predictions.dtypes)
        == {
            "subject": "string",
            "item": "string",
            "reason": "string",
            "rank": "int",
            "score": "double",
        },
        "PREDICTION_SCHEMA",
    )
    key = "user" if req["top_k"] else "id"
    subjects = features.select(F.col(key).alias("subject")).distinct()
    equal_rows(subjects, predictions.select("subject").distinct(), "SUBJECTS")

    rank, item, score = F.col("rank"), F.col("item"), F.col("score")
    valid = (
        (F.length("subject") > 0)
        & (F.length("reason") > 0)
        & item.isNotNull()
        & rank.between(0, k)
        & ~F.isnan(score)
        & (F.abs(score) <= sys.float_info.max)
    )
    empty = (rank == 0) & (item == "") & (F.col("reason") == "NO_CANDIDATE")
    populated = (rank > 0) & ((F.length(item) > 0) if req["top_k"] else (item == ""))
    grouped = predictions.groupBy("subject").agg(
        F.count("*").alias("n"),
        F.countDistinct(item).alias("items"),
        F.countDistinct(rank).alias("ranks"),
        F.min(rank).alias("lo"),
        F.max(rank).alias("hi"),
        F.min(F.when(valid & (empty | populated), 1).otherwise(0)).alias("ok"),
    )
    n, lo, hi = F.col("n"), F.col("lo"), F.col("hi")
    contiguous = ((lo == 1) & (hi == n)) | ((hi == 0) & (n == 1))
    correct = (
        (F.col("ok") == 1) & (n == F.col("items")) & (n == F.col("ranks")) & contiguous
    )
    totals = grouped.agg(
        F.count("*"),
        F.sum(hi),
        F.sum(F.when(hi == 0, 1).otherwise(0)),
        F.sum(F.when(hi < k, 1).otherwise(0)),
        F.min(F.when(correct, 1).otherwise(0)),
        F.min(F.when(hi > 0, lo)),
        F.max(hi),
    ).first()
    check(
        tuple(totals[:5])
        == (stats["subjects"], stats["result_rows"], stats["empty"], stats["short"], 1),
        "RANK_COVERAGE",
    )

    projected = (
        predictions.where(rank > 0)
        .select(
            "subject",
            "item",
            "rank",
            "score",
            "reason",
            F.lit(req["train"]),
            F.lit(req["predict"]),
            F.lit(1).cast("long"),
        )
        .toDF(*columns)
    )
    equal_rows(projected, physical, "PHYSICAL")
    expected = projected
    for name, value in zip(keys, req["values"]):
        expected = expected.withColumn(name, F.lit(value))
    equal_rows(expected, actual, "CATALOG")
    preview = (
        actual.orderBy(columns[0], columns[2])
        .select(*[F.col(c).cast("string") for c in columns])
        .take(10)
    )
    encoded = json.dumps(
        [list(r) for r in preview], ensure_ascii=False, separators=(",", ":")
    ).encode("utf8")
    check(hashlib.sha256(encoded).hexdigest() == req["preview"], "RECEIPT_PREVIEW")
    original = req["raw_rows"] if req.get("hive") else 100000
    return dict(
        stats,
        raw_rows=original,
        copies=req["raw_rows"] // original,
        expanded_rows=req["raw_rows"],
        delivered_subjects=stats["subjects"] - stats["empty"],
        min_rank=totals[5],
        max_rank=totals[6],
        rank_limit=k,
        difference_rows=0,
    )


def verify_projections(spark, fs, Path, tables):
    check(1 <= len(tables) <= 8, "TABLE_COUNT")
    for i, table in enumerate(tables):
        ref = table["path"]
        check(
            re.fullmatch(r"readyrec-hive/s_[a-f0-9]{32}/" + str(i), ref)
            and ref[:-1] == tables[0]["path"][:-1],
            "SOURCE_PATH",
        )
        path = Path(fs.getWorkingDirectory(), ref)
        frame = spark.read.parquet(path.toString())
        check(frame.columns == table["columns"] + ["__rr_id"], "SOURCE_COLUMNS")
        h = hashlib.sha256()
        n = 0
        for row in frame.orderBy("__rr_id").toLocalIterator():
            n += 1
            check(n <= 100000 and n == row[-1], "SOURCE_SEQUENCE")
            for field in row[:-1]:
                value = field.encode("utf8")
                h.update(struct.pack(">I", len(value)))
                h.update(value)
        check(n == table["rows"] and h.hexdigest() == table["digest"], "SOURCE_DIGEST")


def read_manifest(jvm, fs, path, expected, stage):
    check(fs.exists(path), stage + "_MISSING")
    status = fs.getFileStatus(path)
    check(
        status.isFile() and not status.isSymlink() and status.getLen() <= 1 << 20,
        "MANIFEST_SIZE",
    )
    stream = fs.open(path)
    try:
        raw = bytes(jvm.org.apache.commons.io.IOUtils.toByteArray(stream))
    finally:
        stream.close()
    check(hashlib.sha256(raw).hexdigest() == expected, stage + "_DIGEST")
    return json.loads(raw.decode("utf-8"))


def verify_artifacts(jvm, fs, Path, req, root):
    # The parent model digest binds the ordered list of training attempts.
    # Only a node's own digest can be checked against its actual HDFS files.
    for node in req.get("nodes", [req]):
        train = root + "/" + node["train"]
        prediction = root + "/" + node["predict"] + "/predictions"
        check(
            artifact(jvm, fs, [Path(train + "/features"), Path(train + "/model")])
            == node["model"],
            "MODEL_DIGEST",
        )
        check(
            artifact(jvm, fs, [Path(prediction)]) == node["output"], "PREDICTION_DIGEST"
        )
        primary = read_manifest(
            jvm, fs, Path(train + "/input/feature.json"), req["feature"], "INPUT"
        )
        if "secondary" in node:
            # StudioTorch.withSecondary joins this label after the primary
            # features are frozen. Neither its manifest nor its input copies
            # are part of the digest over features/ and model/.
            other = train + "/other/"
            secondary = read_manifest(
                jvm, fs, Path(other + "feature.json"), node["secondary"], "SECONDARY"
            )
            source = "tables" if req.get("hive") else "sources"
            check(
                secondary["label_kind"] == "binary"
                and secondary["format"] == primary["format"]
                and secondary["counts"] == primary["counts"]
                and secondary[source] == primary[source],
                "SECONDARY_INPUT",
            )
            if not req.get("hive"):
                for filename in ("ratings.jsonl", "users.jsonl", "movies.jsonl"):
                    md = jvm.java.security.MessageDigest.getInstance("SHA-256")
                    digest_file(jvm, fs, md, Path(other + filename))
                    check(
                        bytes(md.digest()).hex() == secondary["sources"][filename],
                        "SECONDARY_SOURCE_DIGEST",
                    )
    # All copies of the primary manifest have the same verified digest.
    return primary


def verify_lineage(nodes, load):
    """Independently reconstruct the ordered provenance of every scored candidate."""
    from pyspark.sql import functions as F

    frames = {}
    for node in nodes:
        frame = load(node)
        check(
            dict(frame.dtypes)
            == {
                "subject": "string",
                "item": "string",
                "reason": "string",
                "rank": "int",
                "score": "double",
            },
            "NODE_SCHEMA",
        )
        key = node["id"]
        prefix = node["algorithm"].upper() + "@"
        expected = F.lit(prefix + key)
        current = frame
        if node["inputs"]:
            # Spark orders paths by upstream node ID and preserves the
            # first occurrence of each ancestor shared by multiple routes.
            edges = None
            for parent in node["inputs"]:
                incoming = (
                    frames[parent]
                    .where("rank > 0")
                    .select(
                        "subject",
                        "item",
                        F.lit(parent).alias("route"),
                        F.split(F.substring_index("reason", "@", -1), ",").alias(
                            "origins"
                        ),
                    )
                )
                edges = incoming if edges is None else edges.unionByName(incoming)
            traces = edges.groupBy("subject", "item").agg(
                F.sort_array(F.collect_list(F.struct("route", "origins"))).alias(
                    "routes"
                )
            )
            current = frame.join(traces, ["subject", "item"], "left")
            paths = F.expr("array_distinct(flatten(transform(routes, r -> r.origins)))")
            expected = F.when(
                F.col("routes").isNotNull(),
                F.concat(F.lit(prefix), F.concat_ws(",", paths), F.lit("," + key)),
            )

        reason, rank = F.col("reason"), F.col("rank")
        match = reason == expected
        if node["mmr"]:
            match = match | (reason == F.concat(expected, F.lit("+mmr")))
        empty = (
            (rank == 0)
            & (F.col("item") == "")
            & (F.col("score") == 0.0)
            & (reason == "NO_CANDIDATE")
        )
        ranked = (
            rank.between(1, node["limit"])
            & (F.length("item") > 0)
            & match
            & ~F.isnan("score")
            & (F.abs(F.col("score")) <= sys.float_info.max)
        )
        valid = (F.length("subject") > 0) & (ranked | empty)
        check(
            not current.where(~F.coalesce(valid, F.lit(False))).take(1),
            "CANDIDATE_LINEAGE",
        )
        frames[key] = frame


def verify(spark, req):
    sc = spark.sparkContext
    jvm = sc._jvm
    fs = jvm.org.apache.hadoop.fs.FileSystem.get(sc._jsc.hadoopConfiguration())
    Path = jvm.org.apache.hadoop.fs.Path
    hive = jvm.org.apache.hadoop.hive.conf.HiveConf()
    check(
        sc.master == "yarn"
        and fs.getUri().getScheme() == "hdfs"
        and spark.conf.get("spark.sql.catalogImplementation") == "hive"
        and (hive.get("hive.metastore.uris", "") or "").strip(),
        "EXECUTION_SITE",
    )
    root = fs.getWorkingDirectory().toString().rstrip("/") + "/readyrec-" + req["job"]
    owner = fs.open(Path(root + "/OWNER"))
    try:
        check(owner.readUTF() == req["job"] and owner.read() == -1, "GRAPH_OWNER")
    finally:
        owner.close()
    owners = {fs.getFileStatus(Path(root)).getOwner(), sc._jsc.sc().sparkUser()}
    table, physical = metadata(spark, req, root, owners)
    train = root + "/" + req["train"]
    prediction = root + "/" + req["predict"] + "/predictions"
    manifest = verify_artifacts(jvm, fs, Path, req, root)
    hive_input = req.get("hive", False)
    check(
        manifest["format"] == (2 if hive_input else 1)
        and manifest["signature"] == req["signature"],
        "FEATURE_FORMAT",
    )
    if hive_input:
        verify_projections(spark, fs, Path, manifest["tables"])
    copies = 1 if hive_input else req["raw_rows"] // 100000
    for fold in ("train", "valid", "test"):
        check(
            manifest["counts"][fold] * copies == req["stats"][fold + "_rows"],
            "EXPECTED_FOLDS",
        )
    for name, size in (
        () if hive_input else (("ratings", 100000), ("users", 943), ("movies", 1682))
    ):
        path = train + "/input/" + name + ".jsonl"
        md = jvm.java.security.MessageDigest.getInstance("SHA-256")
        digest_file(jvm, fs, md, Path(path))
        check(
            bytes(md.digest()).hex() == manifest["sources"][name + ".jsonl"],
            "SOURCE_DIGEST",
        )
        check(spark.read.text(path).count() == size, "SOURCE_ROWS")
    data = spark.read.parquet(prediction)
    if req.get("nodes"):

        def load(node):
            if node["predict"] == req["predict"]:
                return data
            return spark.read.parquet(root + "/" + node["predict"] + "/predictions")

        verify_lineage(req["nodes"], load)
    result = compare(
        spark,
        req,
        spark.read.parquet(train + "/features"),
        data,
        spark.table(table),
        spark.read.parquet(physical),
    )
    if req.get("nodes"):
        result["verified_nodes"] = len(req["nodes"])
    check(metadata(spark, req, root, owners) == (table, physical), "CATALOG_DRIFT")
    return result


if __name__ == "__main__":
    from pyspark.sql import SparkSession

    payload = json.loads(base64.b64decode(sys.argv[1], validate=True).decode("utf-8"))
    spark = SparkSession.builder.enableHiveSupport().getOrCreate()
    try:
        stats = verify(spark, payload)
        print(
            "GRAPH_HIVE_VERIFIED",
            spark.sparkContext.applicationId,
            json.dumps(stats, separators=(",", ":"), sort_keys=True),
            flush=True,
        )
    finally:
        spark.stop()

"""Resolve a single delivered Studio graph to a bounded, read-only verification request."""

import base64
import contextlib
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import stat
import subprocess
import sys


def require(condition, message):
    if not condition:
        raise ValueError(message)


def exact(value, pattern):
    require(isinstance(value, str) and re.fullmatch(pattern, value), "非法标识或摘要")
    return value


def integer(value):
    require(type(value) is int and value >= 0, "无效的作业计数")
    return value


def private_file(path):
    info = path.lstat()
    require(
        stat.S_ISREG(info.st_mode)
        and info.st_uid == os.getuid()
        and not info.st_mode & 0o077,
        "配置应为当前用户的独占普通文件",
    )


def site_config(root):
    require(not (root / ".rr-private").is_symlink(), "不可使用链接配置目录")
    for filename in ("cluster.env", "hive.env"):
        private_file(root / ".rr-private" / filename)
    # Match internal/studio/graph.configuration. Never accept connection settings
    # from a graph record, a SQL string or a command-line override.
    command = r'''source .rr-private/cluster.env
source .rr-private/hive.env
[[ $RR_QUEUE == default ]] || exit 1
printf '%s\n' "$RR_SSH" "$RR_ENV" "$RR_JAVA_HOME" "$RR_HIVE_DATABASE" "$RR_HIVE_PREFIX"'''
    lines = subprocess.check_output(
        ["/bin/bash", "-ec", command], cwd=root, stderr=subprocess.DEVNULL, text=True
    ).splitlines()
    require(len(lines) == 5, "未能加载 default 队列配置")
    alias, env, java, db, prefix = lines
    return dict(
        Alias=exact(alias, r"[a-zA-Z0-9][a-zA-Z0-9._-]*"),
        Env=exact(env, r"/[a-zA-Z0-9._/-]+"),
        Java=exact(java, r"/[a-zA-Z0-9._/-]+"),
        Database=exact(db, r"[a-z][a-z0-9_]{0,63}"),
        Prefix=exact(prefix, r"[a-z][a-z0-9_]{0,25}"),
    )


def compact(value):
    return json.dumps(
        value, separators=(",", ":"), ensure_ascii=False, allow_nan=False
    ).encode("utf-8")


def digest(value):
    return hashlib.sha256(compact(value)).hexdigest()


def model_version_key(config):
    # graph.submit hashes Go's JSON string pair. Match its HTML-safe encoding
    # even for model names containing &, <, > or Unicode line separators.
    encoded = compact([config["name"], config["version_name"]])
    for char in ("&", "<", ">", "\u2028", "\u2029"):
        encoded = encoded.replace(
            char.encode("utf8"), ("\\u%04x" % ord(char)).encode("ascii")
        )
    return hashlib.sha256(encoded).hexdigest()


def no_duplicates(pairs):
    obj = dict(pairs)
    require(len(pairs) == len(obj), "凭证字段重复")
    return obj


def resource(conn, project, kind, ref):
    rows = conn.execute(
        "SELECT body FROM resources WHERE project=? AND kind=? AND id=? LIMIT 2",
        (project, kind, ref),
    ).fetchall()
    require(len(rows) == 1, "指定项目内没有唯一对应的凭证")
    raw = rows[0][0]
    require(isinstance(raw, bytes) and len(raw) <= 8 << 20, "凭证格式或长度错误")
    obj = json.loads(raw, object_pairs_hook=no_duplicates)
    require(obj["id"] == ref, "凭证标识不匹配")
    return obj, raw


SCENE_MODELS = {"torch_multiscene", "torch_hinet"}


def bind_model_inputs(target, config, gpu, plan):
    """Forward only the sealed manifest hash, never the second label's version ID."""
    require(isinstance(gpu, dict), "GPU 凭证格式错误")
    options = config["params"].get("torch", {})
    require(isinstance(options, dict), "模型参数格式错误")
    algorithm = config.get("algorithm")
    if algorithm in SCENE_MODELS:
        require(
            integer(options.get("scene_index")) < len(plan["columns"]),
            "场景列与特征版本不一致",
        )
    version = options.get("secondary_version", "")
    secondary = gpu.get("secondary_digest", "")
    # Matches trainer.MultiTorch. A missing digest on a two-label run must
    # not silently downgrade it to the single-label verification path.
    if algorithm in (
        "torch_shared_bottom",
        "torch_mmoe",
        "torch_ple",
        "torch_esmm",
        "torch_stem",
        "torch_hinet",
    ):
        exact(version, r"feature_[a-f0-9]{32}")
        exact(secondary, r"[a-f0-9]{64}")
        require(
            version != config["feature_version"] and secondary != plan["input_digest"],
            "第二目标与主目标重复",
        )
        target["secondary"] = secondary
    else:
        require(version == "" and secondary == "", "单目标模型包含第二目标凭证")


def bind_nodes(plan, job):
    """Rebuild the approved model set in the sealed, topological node order."""
    nodes = plan["cascade"]["nodes"]
    artifacts, runs = job.get("node_artifacts"), job.get("node_runs")
    require(
        isinstance(nodes, list)
        and 2 <= len(nodes) <= 12
        and isinstance(artifacts, list)
        and isinstance(runs, list)
        and len(nodes) == len(artifacts) == len(runs),
        "编排节点与作业凭证不一致",
    )
    parts = [plan["digest"]]
    attempts = {job["attempt"]}
    stages, parents, result = {}, set(), []
    levels = ["recall", "coarse", "rank", "rerank"]
    gpus = plan.get("node_gpus", {})
    require(isinstance(gpus, dict), "编排 GPU 凭证格式错误")
    for node, artifact, run in zip(nodes, artifacts, runs):
        key = exact(node["id"], r"[A-Za-z][A-Za-z0-9_]{0,23}")
        stage = levels.index(node["stage"])
        inputs = node["inputs"]
        require(
            key not in stages
            and isinstance(inputs, list)
            and len(set(inputs)) == len(inputs)
            and bool(inputs) == (stage != 0)
            and all(k in stages and stages[k] < stage for k in inputs),
            "节点重复或候选依赖无效",
        )
        stages[key] = stage
        parents.update(inputs)
        require(
            run["id"] == key
            and run["state"] == "predicted"
            and not run.get("error")
            and node["config"]["feature_version"] == plan["config"]["feature_version"],
            "节点执行顺序、状态或特征版本不符",
        )
        algorithm = exact(node["config"]["algorithm"], r"[a-z][a-z0-9_]{0,47}")
        limit = integer(node["limit"])
        require(
            1 <= limit <= integer(node["config"]["params"]["pool"]) <= 100,
            "节点候选数量非法",
        )
        train = exact(artifact["train"], r"a_[0-9a-f]{32}")
        predict = exact(artifact["predict"], r"a_[0-9a-f]{32}")
        require(
            train != predict and train not in attempts and predict not in attempts,
            "编排尝试号重复",
        )
        attempts.update((train, predict))
        model = exact(artifact["model"], r"[a-f0-9]{64}")
        output = exact(artifact["output"], r"[a-f0-9]{64}")
        parts.extend([key, train, model])
        # Only bounded identifiers and integrity references may leave the
        # workstation. Never forward free-form labels, parameters or paths.
        entry = dict(
            id=key,
            inputs=sorted(inputs),
            algorithm=algorithm,
            limit=limit,
            mmr=node.get("diversity", 0) > 0,
            train=train,
            predict=predict,
            model=model,
            output=output,
        )
        bind_model_inputs(entry, node["config"], gpus.get(key, {}), plan)
        result.append(entry)
    last = result[-1]
    require(
        set(stages) - parents == {last["id"]}
        and not any(n["mmr"] or n["algorithm"] in SCENE_MODELS for n in result[:-1])
        and last["algorithm"] == plan["config"]["algorithm"]
        and last["limit"] == plan["config"]["params"]["top_k"]
        and last["train"] == job["train_id"]
        and last["predict"] == job["predict_id"]
        and last["output"] == job["output_digest"]
        and digest(parts) == job["model_digest"],
        "整图模型摘要或末节点交付版本不符",
    )
    return result


def bind(path, project, graph, site):
    exact(project, r"p_[a-f0-9]{32}")
    exact(graph, r"g_[a-f0-9]{32}")
    db = Path(path).absolute()
    if db.is_dir():
        db = db / "studio.db"
    parent = db.parent.lstat()
    require(
        db.name == "studio.db"
        and not db.is_symlink()
        and db.is_file()
        and stat.S_ISDIR(parent.st_mode)
        and parent.st_uid == os.getuid()
        and not parent.st_mode & 0o077,
        "需要私有工作区中的 studio.db",
    )
    # mode=ro includes committed WAL pages; immutable=1 could read stale state.
    with contextlib.closing(
        sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)
    ) as conn:
        conn.execute("PRAGMA query_only = ON")
        conn.execute("PRAGMA trusted_schema = OFF")
        conn.execute("BEGIN")
        resource(conn, "", "project", project)
        job, _ = resource(conn, project, "spark_graph", graph)
        require(
            job["state"] == "delivered"
            and job["phase"] in ("check", "deliver")
            and job.get("receipt")
            and job.get("approved_at")
            and job.get("decision")
            and not job["cancel"]
            and not job["error"],
            "任务没有已批准、已签收的有效 Hive 回执",
        )
        plan_id = exact(job["plan"]["id"], r"p_[a-f0-9]{32}")
        plan, raw_plan = resource(conn, project, "spark_plan", plan_id)
        sha = exact(plan["digest"], r"[a-f0-9]{64}")
        # Preserve Go's original number/string encoding when recomputing Plan.sealed().
        token = b'"digest":"' + sha.encode("ascii") + b'"'
        require(
            raw_plan.count(token) == 1
            and job["plan"] == plan
            and hashlib.sha256(raw_plan.replace(token, b'"digest":""')).hexdigest()
            == sha
            and plan["site_digest"] == digest(site),
            "预检摘要或执行站点不匹配",
        )
        version, _ = resource(
            conn,
            project,
            "feature_version",
            exact(plan["config"]["feature_version"], r"feature_[a-f0-9]{32}"),
        )
        require(
            (version["columns"] or []) == plan["columns"]
            and version["signature"] == plan["signature"],
            "特征版本与预检计划不一致",
        )
        registered = conn.execute(
            "SELECT body FROM resources WHERE project=? AND kind='spark_version' AND id=? LIMIT 2",
            (project, model_version_key(plan["config"])),
        ).fetchall()
        require(registered == [(compact(graph),)], "模型版本没有唯一绑定当前作业")

    train, predict, attempt = [
        exact(job[k], r"a_[0-9a-f]{32}") for k in ("train_id", "predict_id", "attempt")
    ]
    require(
        len({train, predict, attempt}) == 3
        and job["digest"] == job["output_digest"]
        and integer(job["generation"]) == 1,
        "版本、尝试号或发布代不匹配",
    )
    receipt = job["receipt"]
    dest = job["destination"]
    sink = exact(dest["sink"], r"user|detail")
    day = exact(dest["date"], r"[0-9]{4}-[0-9]{2}-[0-9]{2}")
    datetime.date.fromisoformat(day)
    scene = exact(dest["scene"], r"[a-z][a-z0-9_]{0,31}")
    layout = exact(dest["format"], r"yyyy-MM-dd|yyyyMMdd")
    canonical_dest = dict(sink=sink, date=day, scene=scene, format=layout)
    cols = (
        ["user_id", "course_id", "ranking"]
        if sink == "user"
        else ["seed_id", "item_id", "pos"]
    )
    cols += ["score", "reason", "model_id", "build_id", "generation"]
    keys = ["biz_date" if sink == "user" else "dt", "scene", "delivery_id"]
    table = site["Prefix"] + "_" + sink + "_" + graph[2:26]
    target = dict(
        sink=sink, database=site["Database"], table=table, columns=cols, partitions=keys
    )
    require(
        job["target"] == target
        and job["targets"].count(target) == 1
        and dest == canonical_dest
        and all(receipt[k] == v for k, v in dest.items()),
        "登记的表名、列或分区映射不匹配",
    )
    delivery = "delivery_" + digest(
        [graph, job["output_digest"], 1, target, canonical_dest]
    )
    require(
        job["delivery_id"] == receipt["delivery_id"] == delivery
        and receipt["verified_at"],
        "交付号与原始发布意图不匹配",
    )
    values = [day.replace("-", "") if layout == "yyyyMMdd" else day, scene, delivery]
    where = " AND ".join("`{}`='{}'".format(k, v) for k, v in zip(keys, values))
    table_sql = "`{}`.`{}`".format(site["Database"], table)
    expected_sql = (
        "SELECT "
        + ", ".join("`" + name + "`" for name in cols)
        + " FROM "
        + table_sql
        + " WHERE "
        + where
        + " ORDER BY `"
        + cols[0]
        + "`, `"
        + cols[2]
        + "` LIMIT 10"
    )
    require(receipt["sql"] == expected_sql, "回执预览语句不匹配")
    metrics = job["metrics"]
    stats = {
        key: integer(metrics[key])
        for key in (
            "rows",
            "train_rows",
            "valid_rows",
            "test_rows",
            "subjects",
            "result_rows",
            "empty",
            "short",
        )
    }
    rows = integer(plan["rows"])
    hive = plan.get("hive", False)
    require(
        isinstance(hive, bool) and version.get("hive", False) is hive,
        "来源模式与特征版本不一致",
    )
    if hive:
        require(
            1 <= rows <= 100000 and rows == version["rows"], "Hive 仅支持原始特征行数"
        )
    else:
        require(rows in (100000, 1000000, 1800000), "公开回放容量档不匹配")
    require(
        stats["rows"] == version["rows"] * (1 if hive else rows // 100000)
        and stats["rows"] == sum(stats[f + "_rows"] for f in ("train", "valid", "test"))
        and 0 < stats["rows"] <= rows,
        "输入规模或切分统计不匹配",
    )
    require(
        stats["result_rows"] == integer(receipt["row_count"]) > 0
        and stats["subjects"] - stats["empty"] == integer(receipt["subjects"]) > 0,
        "签收计数与预测结果不匹配",
    )
    require(
        len(receipt["rows"]) == min(10, stats["result_rows"])
        and [row[:5] for row in receipt["rows"]] == job["preview"]
        and all(
            len(row) == 8 and row[5:] == [train, predict, "1"]
            for row in receipt["rows"]
        ),
        "回执预览的模型、预测版本或发布代不一致",
    )
    top_k = integer(plan["config"]["params"]["top_k"])
    require(
        top_k <= 20
        and stats["empty"] <= stats["short"] <= stats["subjects"] <= stats["rows"]
        and receipt["subjects"]
        <= stats["result_rows"]
        <= receipt["subjects"] * max(1, top_k),
        "非法名单长度或覆盖计数",
    )
    request = dict(
        job=graph,
        train=train,
        predict=predict,
        target=target,
        values=values,
        top_k=top_k,
        raw_rows=rows,
        hive=hive,
        stats=stats,
        preview=digest(receipt["rows"]),
        signature=exact(plan["signature"], r"[a-f0-9]{64}"),
        feature=exact(plan["input_digest"], r"[a-f0-9]{64}"),
        model=exact(job["model_digest"], r"[a-f0-9]{64}"),
        output=exact(job["output_digest"], r"[a-f0-9]{64}"),
    )
    if "cascade" in plan:
        request["nodes"] = bind_nodes(plan, job)
    else:
        require(
            not job.get("node_artifacts") and not job.get("node_runs"),
            "单模型作业包含编排凭证",
        )
        bind_model_inputs(request, plan["config"], plan.get("gpu", {}), plan)
    return request


if __name__ == "__main__":
    try:
        config = site_config(Path(__file__).resolve().parent.parent)
        request = bind(*sys.argv[1:], config)
        print(
            config["Alias"],
            config["Env"],
            config["Java"],
            base64.b64encode(compact(request)).decode("ascii"),
        )
    except (
        ValueError,
        KeyError,
        TypeError,
        OSError,
        sqlite3.Error,
        subprocess.SubprocessError,
    ):
        sys.exit("拒绝复核。请核实私有配置、项目、已签收的作业和交付摘要。")

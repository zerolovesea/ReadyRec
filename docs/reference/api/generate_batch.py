"""从 v1 接口和模型计划生成批处理接口及任务模板 Schema。"""

import copy
import json
import os
from pathlib import Path

import yaml

os.chdir(Path(__file__).resolve().parents[1])
p = Path("api/readyrec.openapi.yaml")
v1 = yaml.safe_load(p.read_text())


def obj(props, opt=""):
    return dict(
        type="object",
        additionalProperties=False,
        required=[k for k in props if k not in opt.split()],
        properties=props,
    )


def enum(*names):
    return dict(type="string", enum=list(names))


def arr(item, n=1, m=256):
    return dict(type="array", items=item, minItems=n, maxItems=m)


def ref(name):
    return {"$ref": "#/components/schemas/" + name}


def union(*args):
    return dict(oneOf=list(args))


def num(n=1, m=2147483647):
    return dict(type="integer", minimum=n, maximum=m)


string = dict(type="string", minLength=1, maxLength=128)
id = dict(string, pattern="^[a-zA-Z0-9_.-]+$")
tm = dict(type="string", format="date-time")
dig = dict(type="string", pattern="^[a-f0-9]{64}$")
K = num(1, 20)
scene = dict(type="string", pattern="^[a-z][a-z0-9_]{0,31}$")
scenes = dict(arr(scene, 1, 4), uniqueItems=True)


def rel(*cols, opt=""):
    return obj(dict.fromkeys(["table", *cols], string), opt)


roles = obj(
    dict(
        subjects=rel("id", "tags"),
        catalog=rel("id", "tags", "group", "state", "active"),
        interactions=rel(
            "id",
            "subject",
            "item",
            "action",
            "time",
            "session",
            "scene",
            "available_at",
            opt="available_at session",
        ),
        bindings=rel(
            "number", "subject", "instance", "start", "stop", "known", "revision"
        ),
        signals=rel(
            "entity",
            "feature",
            "start",
            "stop",
            "known",
            "revision",
            "value",
            opt="stop",
        ),
        catalog_history=rel(
            "item", "start", "stop", "known", "revision", "state", "tags", "group"
        ),
        subject_history=rel("subject", "start", "stop", "known", "revision", "tags"),
    ),
    "bindings signals catalog_history subject_history",
)


def op(name, **kw):
    return obj(dict(name=id, op=enum(name), **kw))


feat = union(
    op(
        "split_set", source=enum("subjects", "catalog"), column=string, separator=string
    ),
    op(
        "count",
        source=enum("interactions"),
        by=arr(string, 1, 3),
        action=string,
        days=num(1, 3650),
    ),
    op(
        "count_distinct",
        source=enum("interactions"),
        by=arr(string, 1, 3),
        action=string,
        days=num(1, 3650),
        column=string,
    ),
    op(
        "sequence",
        source=enum("interactions"),
        by=arr(string, 1, 3),
        column=string,
        time=string,
    ),
    op("jaccard", inputs=arr(id, 2, 2)),
    op(
        "as_of",
        source=enum("signals"),
        feature=id,
        mode=enum("state", "latest", "exact"),
        ttl_s=num(),
        missing=enum("mask", "fail"),
    ),
)
source = obj(
    dict(
        driver=enum("spark_sql", "hive", "hdfs", "local"),
        relations=roles,
        window_days=num(1, 3650),
        as_of=tm,
        batch_id=id,
        valid_until=tm,
        domain=id,
        entity=enum("subject", "number_instance"),
        event_key=enum("subject", "number"),
        evidence=enum("historical", "snapshot", "fixture"),
        grant_ref=id,
        watermark_ref=id,
    )
)
samples = obj(
    dict(
        positive=dict(arr(string, 1, 8), uniqueItems=True),
        dedup=arr(string, 3, 3),
        keep=enum("first"),
        anchor=enum("window_start"),
        history_scenes=scenes,
        exclude_scenes=scenes,
    )
)
execution = obj(
    dict(
        features=enum("go", "spark"),
        fit=enum("go", "spark", "native", "ai"),
        score=enum("go", "spark", "ai", "native"),
        buckets=num(1, 65536),
        budget_ref=id,
    )
)
dataset = obj(
    dict(source=source, features=arr(feat), samples=samples, execution=execution)
)
plan = json.load(open("api/model-plan.schema.json"))
schedule = obj(
    dict(
        zone=string,
        refresh_at=dict(type="string", pattern="^([01][0-9]|2[0-3]):[0-5][0-9]$"),
        features=enum("after_refresh"),
        fit=enum("daily", "weekly", "manual"),
        score=enum("after_features_and_model"),
        publish=enum("manual"),
        deliver=enum("after_publish"),
    )
)
task = obj(
    dict(
        name=id,
        scene=scene,
        goal=enum("next_unseen_study"),
        top_k=K,
        **dataset["properties"],
        model_plan=plan,
        schedule=schedule,
        output=obj(
            dict(
                sink_id=id,
                mode=enum("replace_partition", "append", "upsert"),
                business_date=dict(type="string", format="date"),
                by=enum("subject"),
            )
        ),
    )
)


def dump(path, x):
    Path(path).write_text(json.dumps(x, indent=2, ensure_ascii=False) + "\n")


task_file = copy.deepcopy(task)
task_file["properties"]["model_plan"] = {"$ref": "model-plan.schema.json"}
dump(
    "api/course-task.schema.json",
    {"$schema": plan["$schema"], "title": "ReadyRec 课程任务模板 0.16", **task_file},
)


def convert(x):
    if isinstance(x, dict):
        return {k: convert(v) for k, v in x.items() if k not in ("$schema", "$defs")}
    if isinstance(x, list):
        return list(map(convert, x))
    return (
        x.replace("#/$defs/", "#/components/schemas/Plan_") if isinstance(x, str) else x
    )


C = {
    **{"Plan_" + k: convert(v) for k, v in plan["$defs"].items()},
    "Plan": convert(plan),
    "Prepare": dataset,
}
for name in [
    "DeliverySpec",
    "Delivery",
    "WriteMode",
    "Generation",
    "SceneName",
    "TopK",
    "Id",
    "Live",
    "NullableId",
    "Column",
    "FeatureKey",
    "Error",
]:
    C[name] = v1["components"]["schemas"][name]
C["ChangeLive"] = v1["paths"]["/v1/live"]["put"]["requestBody"]["content"][
    "application/json"
]["schema"]
C["Block"] = v1["paths"]["/v1/blocks"]["put"]["requestBody"]["content"][
    "application/json"
]["schema"]
C["Fit"] = obj(
    dict(
        kind=enum("experiment", "production"),
        plan=ref("Plan"),
        evaluation_k=dict(K,default=20),
        training_cutoff=tm,
        baseline_id=id,
    ),
    "baseline_id evaluation_k",
)
C["Fit"]["allOf"] = [
    {
        "if": {"properties": {"kind": {"const": "experiment"}}},
        "then": {"not": {"required": ["baseline_id"]}},
    }
]
C["Predict"] = obj(dict(model_id=id, dataset_id=id, as_of=tm, scenes=scenes, top_k=K))
C["Review"] = obj(
    dict(
        action=enum("approve", "revoke"),
        digest=dig,
        expected_generation=ref("Generation"),
    )
)
C["Preview"] = obj(dict(build_id=id, scene=scene, subject_id=string, top_k=K))
C["List"] = obj(
    dict(
        build_id=id,
        items=arr(
            obj(
                dict(
                    item_id=string,
                    rank=K,
                    reason=enum("ITEM_CF", "INTEREST_MATCH", "POPULAR", "PERSONALIZED"),
                )
            ),
            0,
            20,
        ),
        reasons=arr(string, 0),
    )
)
C["Coverage"] = obj(
    dict(
        scene=scene,
        processed=num(0),
        nonempty=num(0),
        empty=num(0),
        short=num(0),
        cold=num(0),
        rows=dict(type="integer", minimum=0),
    )
)
C["Strategy"] = obj(
    dict(
        algorithm=enum("hybrid", "item_cf", "content", "popular"),
        top_k=K,
        max_sessions=num(1, 5),
        max_items=K,
        max_per_group=K,
        pool_size=num(1, 100),
        cf_limit=num(0, 100),
        content_limit=num(0, 50),
        fallback_limit=num(1, 30),
    )
)
status = enum("running", "ready", "failed", "cancelled", "invalidated")


def result(key, props, ready):
    x = obj(
        {
            key: id,
            "status": status,
            "stage": id,
            "progress": num(0, 100),
            "error": ref("Error"),
            **props,
        },
        "error " + " ".join(props),
    )
    x["allOf"] = [
        {
            "if": {"properties": {"status": {"const": "ready"}}},
            "then": {
                "required": ready.split(),
                "properties": {"progress": {"const": 100}},
            },
        },
        {
            "if": {"properties": {"status": {"const": "failed"}}},
            "then": {"required": ["error"]},
            "else": {"not": {"required": ["error"]}},
        },
    ]
    return x


C["Dataset"] = result(
    "dataset_id",
    dict(
        digest=dig,
        feature_digest=dig,
        source=source,
        issues=arr(string, 0),
        counts=dict(
            type="object", additionalProperties={"type": "integer", "minimum": 0}
        ),
    ),
    "digest feature_digest counts source",
)
C["Model"] = result(
    "model_id",
    dict(
        strategy=ref("Strategy"),
        dataset_id=id,
        approval=enum("pending", "approved", "revoked"),
        kind=enum("experiment", "production"),
        digest=dig,
        training_cutoff=tm,
        baseline_id=id,
        training_digest=dig,
        feature_digest=dig,
        artifact_counts=dict(
            type="object", additionalProperties={"type": "integer", "minimum": 0}
        ),
        report=dict(
            type="object",
            additionalProperties=obj(
                dict(
                    eligible=num(0),
                    unreachable=num(0),
                    unknown=num(0),
                    immature=num(0),
                    ambiguous=num(0),
                    without_target=num(0),
                    metrics=dict(
                        type="object", additionalProperties=dict(type="number")
                    ),
                )
            ),
        ),
    ),
    "dataset_id kind approval digest training_cutoff training_digest feature_digest report",
)
C["Build"] = result(
    "build_id",
    dict(
        strategy=ref("Strategy"),
        dataset_id=id,
        model_id=id,
        catalog_digest=dig,
        catalog_complete=dict(type="boolean"),
        coverage=arr(ref("Coverage"), 1, 4),
        failed_buckets=arr(num(0), 0, 65536),
    ),
    "dataset_id model_id catalog_digest catalog_complete coverage",
)
C["HiveTarget"] = obj(
    dict(
        sink_id=ref("Id"),
        database=ref("Id"),
        table=ref("Id"),
        columns=dict(**arr(ref("Id"), 7, 7), uniqueItems=True,
                     description="依次映射 query_key、item_id、rank、reason、build_id、generation、valid_until"),
        partitions=dict(**arr(ref("Id"), 3, 3), uniqueItems=True,
                        description="依次映射业务日、场景、交付号"),
        date_formats=dict(**arr(enum("yyyyMMdd", "yyyy-MM-dd"), 1, 2), uniqueItems=True),
        max_k=ref("TopK"),
    )
)
C["HivePreview"] = obj(
    dict(
        delivery_id=ref("Id"),
        row_count=dict(type="integer", minimum=1),
        sql=dict(type="string", minLength=1, maxLength=4096),
        rows=arr(arr(dict(type="string", maxLength=1024), 7, 7), 1, 10),
    )
)
C["SparkWorkspace"] = obj(
    dict(
        name=string,
        prepare=ref("Prepare"),
        plan=ref("Plan"),
        sink_id=ref("Id"),
        purpose=enum("recommendation", "public_replay"),
        queue=id,
        business_date=dict(type="string", format="date"),
        hive_targets=arr(ref("HiveTarget"), 0, 256),
    ),
    "hive_targets",
)
C["Workspace"] = obj(
    dict(
        spark=ref("SparkWorkspace"),
        live=ref("Live"),
        publishable_id=ref("NullableId"),
        pending_delivery_ids=arr(id, 0, 1024),
        recent_deliveries=arr(ref("Delivery"), 0, 20),
        recent_jobs=arr(
            obj(dict(kind=enum("datasets", "models", "builds"), id=id, status=status)),
            0,
            20,
        ),
    ),
    "spark",
)
paths = {}


def route(method, path, operation, out, inp=None, async_=False):
    def body(key):
        return {"application/json": {"schema": ref(key)}}

    params = []
    if "{id}" in path:
        params.append({"in": "path", "name": "id", "required": True, "schema": id})
    if async_:
        params.append(
            {
                "in": "header",
                "name": "Idempotency-Key",
                "required": True,
                "schema": string,
            }
        )
    op = dict(
        operationId=operation,
        parameters=params,
        responses={
            ("202" if async_ else "200"): dict(description=out, content=body(out)),
            "default": dict(description="Failure", content=body("Error")),
        },
    )
    if inp:
        op["requestBody"] = dict(required=True, content=body(inp))
    paths.setdefault("/v2/" + path, {})[method] = op


for path, inp, out in [
    ("datasets", "Prepare", "Dataset"),
    ("models", "Fit", "Model"),
    ("predictions", "Predict", "Build"),
    ("deliveries", "DeliverySpec", "Delivery"),
]:
    route("post", path, "create" + out, out, inp, True)
    key = ("builds" if out == "Build" else path) + "/{id}"
    route("get", key, "read" + out, out)
    if out != "Delivery":
        route("post", key + "/cancel", "cancel" + out, out)
route("get", "deliveries/{id}/preview", "previewHive", "HivePreview")
paths["/v2/deliveries/{id}/preview"]["get"]["description"] = (
    "只读复核当前代次已签收的 Hive 分区，返回固定 SQL 和最多十行结果。"
)
route("put", "models/{id}/approval", "reviewModel", "Model", "Review")
route("get", "workspace", "workspace", "Workspace")
route("put", "live", "changeLive", "Live", "ChangeLive")
route("put", "blocks", "changeBlocks", "Live", "Block")
paths["/v2/blocks"]["put"]["description"] = (
    "Spark 仅接受主体撤回或重新授权。首次撤回要求主体存在于当前受信的主体、历史或行为表。"
    "撤回使旧数据、模型、名单和交付失效，保留可查证回执。重新授权只对之后采集的数据生效。"
    "代次过期返回 409，同一代次重复确认相同状态不推进代次。主体未知或操作越权返回 403。"
)
route("post", "previews", "preview", "List", "Preview")
api = dict(
    openapi="3.1.1",
    info=dict(title="ReadyRec 课程批处理", version="0.16.0"),
    security=[{"AdminToken": []}],
    paths=paths,
    components=dict(
        securitySchemes={"AdminToken": {"type": "http", "scheme": "bearer"}}, schemas=C
    ),
)


class Dump(yaml.SafeDumper):
    def ignore_aliases(self, data):
        return True


Path("api/batch.openapi.yaml").write_text(
    yaml.dump(api, Dumper=Dump, sort_keys=False, allow_unicode=True)
)

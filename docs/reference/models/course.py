"""Development reference for the course compiler, after JSON Schema validation."""

from datetime import datetime
from zoneinfo import ZoneInfo

from .plan import check_plan


def validate_task(task, capabilities, installed, *, production=True):
    def need(value, code):
        if not value:
            raise ValueError(code)

    src, plan = task["source"], task["model_plan"]
    roles, samples = src["relations"], task["samples"]
    when = datetime.fromisoformat(src["as_of"])
    need(
        datetime.fromisoformat(plan["split"]["complete_through"])
        <= when
        < datetime.fromisoformat(src["valid_until"]),
        "INVALID_CUTOFF",
    )
    need(
        str(when.astimezone(ZoneInfo(task["schedule"]["zone"])).date())
        == task["output"]["business_date"],
        "INVALID_DATE",
    )
    if src["event_key"] == "number" or src["entity"] == "number_instance":
        need("bindings" in roles and src["event_key"] == "number", "MISSING_BINDING")
    if production:
        need(src["evidence"] == "historical", "HISTORY_UNPROVEN")
    if src["evidence"] == "historical":
        need(
            "available_at" in roles["interactions"]
            and {"subject_history", "catalog_history"} <= roles.keys(),
            "HISTORY_UNPROVEN",
        )
    need(
        task["scene"] in plan["scenes"]
        and plan["delivery"] == "batch"
        and plan["history"]["scope"] == "subject",
        "DELIVERY_MISMATCH",
    )
    need(
        not plan["tasks"]
        and all(s["ranker"] == "none" for s in plan["scenes"].values()),
        "UNSUPPORTED_OBJECTIVE",
    )
    event = roles["interactions"]
    need(
        samples["dedup"]
        == [event["subject"], event.get("session", "session_id"), event["item"]],
        "INVALID_GRAIN",
    )
    names = {}
    set_sources = {}
    has_interest_match = False
    for f in task["features"]:
        need(f["name"] not in names, "DUPLICATE_FEATURE")
        if f["op"] == "jaccard":
            need(
                all(names.get(k) == "split_set" for k in f["inputs"]), "MISSING_FEATURE"
            )
            # 同侧集合的统计不能作为主体兴趣与物品标签之间的相关性。
            if {set_sources[k] for k in f["inputs"]} == {"subjects", "catalog"}:
                has_interest_match = True
        else:
            need(f["source"] in roles, "MISSING_SOURCE")
            # 表名和上架字面量均为配置值，不能作为输入列授权。
            cols = {
                value
                for field, value in roles[f["source"]].items()
                if field not in {"table", "active"}
            }
            if f["op"] == "split_set":
                set_sources[f["name"]] = f["source"]
            group_keys = cols.copy()
            if f["op"] == "sequence" and "session" not in event:
                group_keys.add("session_id")
            need(
                all(c in group_keys for c in f.get("by", []))
                and all(f[k] in cols for k in ("column", "time") if k in f),
                "UNKNOWN_COLUMN",
            )
            need(f.get("days", 1) <= src["window_days"], "INVALID_WINDOW")
        names[f["name"]] = f["op"]
    check_plan(plan, capabilities)
    for cfg in plan["scenes"].values():
        need(
            cfg.get("exclude_seen") and cfg["pool_size"] >= task["top_k"],
            "INVALID_POOL",
        )
        need(cfg.get("reranker", "none") == "none", "UNSUPPORTED_OBJECTIVE")
        refs = cfg["recall"] + ([cfg["fallback"]] if cfg["fallback"] != "empty" else [])
        for ref in refs:
            name, version = (
                (ref, 1) if isinstance(ref, str) else (ref["name"], ref["version"])
            )
            need(name in {"item_cf", "content", "popular"}, "UNSUPPORTED_ROUTE")
            if name == "content":
                need(has_interest_match, "MISSING_FEATURE")
            for phase in ("fit", "score"):
                need(
                    ("recall", name, version, phase, task["execution"][phase])
                    in installed,
                    "MODEL_UNAVAILABLE",
                )

"""从受信课程任务生成 Dashboard 登记文件。仅写新文件，不启动任何作业。"""

import argparse
import json
import os
import re
from datetime import datetime
from pathlib import Path


def unique(pairs: list[tuple[str, object]]) -> dict:
    """对每层 JSON 对象拒绝重复键，避免不同解析器采信不同的配置。"""
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("重复的任务字段")
        result[key] = value
    return result


def build_profile(task: dict, plan_ref: str, reviewer: str) -> dict:
    """仅投影课程全量生产任务，逻辑引用由服务在启动时对照站点配置复核。"""
    prepare = {k: task[k] for k in ("source", "features", "samples", "execution")}
    source, execution = prepare["source"], prepare["execution"]
    output = task["output"]
    instant = datetime.fromisoformat(source["as_of"].replace("Z", "+00:00"))
    if (
        task["goal"] != "next_unseen_study"
        or task["scene"] != "home"
        or task["top_k"] != 20
        or output["by"] != "subject"
        or output["mode"] != "append"
        or instant.tzinfo is None
        or output["business_date"] != instant.date().isoformat()
        or any(execution[key] != "spark" for key in ("features", "fit", "score"))
    ):
        raise ValueError("请核对 Spark 模板、场景、业务日期和主体追加模式")
    refs = {
        "input_ref": source["watermark_ref"],
        "plan_ref": plan_ref,
        "budget_ref": execution["budget_ref"],
        "sink_id": output["sink_id"],
        "reviewer": reviewer,
    }
    if any(
        not re.fullmatch("[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}", v) for v in refs.values()
    ):
        raise ValueError("缺少有效的逻辑引用")
    return {
        "name": task["name"],
        "prepare": prepare,
        "plan": task["model_plan"],
        **refs,
    }


def main() -> None:
    """从受信文件读取任务，不接收令牌、集群命令或连接串。"""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--task", type=Path, required=True)
    parser.add_argument("--plan-ref", required=True)
    parser.add_argument("--reviewer", required=True)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    if args.task.stat().st_size > 2 << 20:
        parser.error("登记任务过大")
    task = json.loads(args.task.read_bytes(), object_pairs_hook=unique)
    document = build_profile(task, args.plan_ref, args.reviewer)
    data = json.dumps(document, ensure_ascii=False, allow_nan=False, indent=2)
    with args.out.open("x", encoding="utf-8") as target:
        target.write(data + "\n")


if __name__ == "__main__":
    os.umask(0o077)
    main()

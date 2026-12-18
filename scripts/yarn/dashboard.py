"""仅生成本次受信部署。所有任务由浏览器经公开接口发起。"""

import os
import re
from datetime import datetime, timedelta

from make_profile import build_profile
from replay import CONFIG, CUTOFF, HERE, ROOT, initialize, read, save


def provision(run: str) -> None:
    """将公开样本的水位、预算和训练窗口绑定到仓库的固定模板。"""
    if not re.fullmatch("[a-f0-9]{24}", run) or os.environ["RR_SPARK_CONFIG"] != str(
        CONFIG
    ):
        raise ValueError("expected isolated replay root")
    initialize(run)
    task = read(HERE / "docs/reference/examples/course_home/warehouse-task.json")
    prepare = {k: task[k] for k in ("source", "features", "samples", "execution")}
    prepare["source"].update(
        as_of=CUTOFF,
        valid_until=read(ROOT / "grant.json")["valid_until"],
        batch_id="ml_100k_19980423",
        grant_ref="grant.json",
        watermark_ref="input.json",
    )
    prepare["execution"].update(buckets=4, budget_ref="budget.json")
    plan = task["model_plan"]
    end = datetime.strptime(CUTOFF, "%Y-%m-%dT%H:%M:%SZ")
    plan["split"] = {
        key: (end - timedelta(days=days)).strftime("%Y-%m-%dT%H:%M:%SZ")
        for key, days in (
            ("train_end", 42),
            ("valid_end", 21),
            ("test_end", 0),
            ("complete_through", 0),
        )
    }
    task["name"] = "MovieLens 100K"
    if os.environ.get("RR_SPARK_VARIANT") == "capacity":
        count = read(ROOT / "input.json")["interactions"]["rows"]
        task["name"] = f"MovieLens · 容量验证 {count // 10000} 万"
        prepare["source"]["batch_id"] = f"ml_capacity_{count}"
    task["output"].update(sink_id="replay", mode="append", business_date=CUTOFF[:10])
    save(HERE / "profile.json", build_profile(task, "plan.json", "replay_admin"))


if __name__ == "__main__":
    os.umask(0o077)
    provision((HERE / "OWNER").read_text())

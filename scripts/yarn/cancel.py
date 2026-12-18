"""只中止本次隔离回放派生的新尝试。按标签查到 YARN 已取消才算通过。"""

import os
import re
import time

from replay import CONFIG, HERE, ROOT, call, read, save


def check_cancel():
    run = (HERE / "OWNER").read_text()
    if (
        not re.fullmatch("[a-f0-9]{24}", run)
        or os.environ["RR_SPARK_CONFIG"] != str(CONFIG)
        or read(CONFIG)["worker_root"] != "readyrec-" + run
        or read(ROOT / "grant.json")["purpose"] != "public_replay"
    ):
        raise ValueError("expected an isolated public sample")
    job = read(ROOT / "job_prepare.json")
    attempt = "rr_" + run + "_cancel"
    job.update(
        attempt_id=attempt,
        owner_id="cancel_check_" + run,
        output_ref="out_cancel",
    )
    path = ROOT / "job_cancel.json"
    save(path, job)
    _, state = call("submit", "-job", str(path))
    remote = state["remote_id"]
    if not remote or state["attempt_id"] != attempt:
        raise ValueError("unexpected application")
    if state["state"] in ("submitted", "running"):
        call("cancel", "-attempt", attempt)
    for _ in range(30):
        _, status = call("poll", "-attempt", attempt, allow_error=True)
        if status.get("state") == "cancelled" and status["remote_id"] == remote:
            if not call("result", "-attempt", attempt, allow_error=True)[0]:
                raise ValueError("cancelled results must not be readable")
            print("YARN_CANCEL_OK", remote, flush=True)
            return
        if status.get("state") in ("failed", "succeeded"):
            break
        time.sleep(3)
    raise RuntimeError("check original application")


if __name__ == "__main__":
    check_cancel()

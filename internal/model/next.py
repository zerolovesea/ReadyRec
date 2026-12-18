"""ReadyRec 单步训练文件协议 1。入口只读取本次尝试目录中的整数索引。"""

import hashlib
import json
import platform
import sys
from pathlib import Path
from typing import Any

import torch
from torch.nn.functional import cross_entropy

# -I 隔离用户环境。此路径是 Go 在权限为 0700 的目录写入的受信工厂。
sys.path.insert(0, str(Path(__file__).resolve().parent))
from models.registry import build, catalog, resolve  # noqa: E402


def _probe() -> None:
    for item in catalog():
        model = build(
            {"name": item["name"], "version": item["version"], "params": {}}, 3
        )
        model.eval()
        with torch.inference_mode():
            batch = model(torch.tensor([1, 2]))
            if batch.shape != (2, 3) or not torch.isfinite(batch).all():
                raise ValueError("INVALID_MODEL_OUTPUT")
    print(
        json.dumps(
            {
                "catalog": catalog(),
                "python": platform.python_version(),
                "torch": torch.__version__,
            }
        )
    )


def _pairs(values: list[list[int]], n_items: int) -> torch.Tensor:
    pairs = torch.tensor(values)
    if (
        pairs.ndim != 2
        or pairs.shape[1] != 2
        or not 1 <= len(pairs) <= 10000
        or pairs.dtype != torch.int64
        or pairs.min() < 0
        or pairs.max() >= n_items
        or (pairs[:, 0] == pairs[:, 1]).any()
    ):
        raise ValueError("INVALID_PAIRS")
    return pairs


def _fit(
    model: torch.nn.Module, train: torch.Tensor, valid: torch.Tensor, digest: str
) -> tuple[int, float]:
    optimizer = torch.optim.AdamW(model.parameters(), lr=0.01)
    shuffle = torch.Generator().manual_seed(42)
    best_loss, best_epoch = float("inf"), 0
    for epoch in range(1, 11):
        model.train()
        for batch in train[torch.randperm(len(train), generator=shuffle)].split(64):
            loss = cross_entropy(model(batch[:, 0]), batch[:, 1])
            if not torch.isfinite(loss):
                raise ValueError("NONFINITE_LOSS")
            optimizer.zero_grad()
            loss.backward()
            optimizer.step()
        model.eval()
        with torch.inference_mode():
            # 验证也按批处理，避免一次生成全量 logits。
            loss = sum(
                cross_entropy(model(batch[:, 0]), batch[:, 1], reduction="sum").item()
                for batch in valid.split(64)
            ) / len(valid)
        if not 0 <= loss < float("inf"):
            raise ValueError("NONFINITE_LOSS")
        print(json.dumps({"epoch": epoch, "valid_loss": loss}))
        if loss < best_loss:
            best_epoch, best_loss = epoch, loss
            torch.save(
                {"training_digest": digest, "state_dict": model.state_dict()},
                "weights.pt",
            )
    return best_epoch, best_loss


@torch.inference_mode()
def _neighbors(
    model: torch.nn.Module, train: torch.Tensor, n_items: int
) -> list[dict[str, Any]]:
    targets = torch.zeros(n_items, dtype=torch.bool)
    targets[train[:, 1]] = True
    result = []
    for seeds in train[:, 0].unique(sorted=True).split(64):
        scores = model(seeds)
        if (
            scores.shape != (len(seeds), n_items)
            or scores.dtype != torch.float32
            or not torch.isfinite(scores).all()
        ):
            raise ValueError("INVALID_MODEL_OUTPUT")
        for seed, row in zip(seeds.tolist(), scores, strict=True):
            allowed = targets.clone()
            allowed[seed] = False
            order = row.argsort(descending=True, stable=True)
            result.append({"seed": seed, "items": order[allowed[order]][:50].tolist()})
    return result


def _run(expected: str) -> None:
    raw = Path("input.json").read_bytes()
    if hashlib.sha256(raw).hexdigest() != expected:
        raise ValueError("INVALID_DIGEST")
    spec = json.loads(raw)
    n_items = spec["n_items"]
    if (
        spec["format"] != 1
        or spec["model"] != "next_item_v1"
        or not 2 <= n_items <= 10000
    ):
        raise ValueError("INVALID_MODEL_SPEC")
    train, valid = _pairs(spec["train"], n_items), _pairs(spec["valid"], n_items)
    implementation = resolve(spec["implementation"])
    digest = spec["training_digest"]
    epoch, loss = _fit(build(implementation, n_items), train, valid, digest)
    weights = torch.load("weights.pt", map_location="cpu", weights_only=True)
    if weights["training_digest"] != digest:
        raise ValueError("MODEL_SIGNATURE_MISMATCH")
    model = build(implementation, n_items)
    model.load_state_dict(weights["state_dict"], strict=True)
    pools = _neighbors(model.eval(), train, n_items)
    result = {
        "format": 1,
        "input_sha256": expected,
        "training_digest": digest,
        "epoch": epoch,
        "valid_loss": loss,
        "neighbors": pools,
        "weights_sha256": hashlib.sha256(Path("weights.pt").read_bytes()).hexdigest(),
    }
    Path("result.json").write_text(
        json.dumps(result, allow_nan=False), encoding="utf-8"
    )


if __name__ == "__main__":
    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    torch.manual_seed(42)
    torch.use_deterministic_algorithms(True)
    if sys.argv[1] == "probe":
        _probe()
    else:
        _run(sys.argv[1])

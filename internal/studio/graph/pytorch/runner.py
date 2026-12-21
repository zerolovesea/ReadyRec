"""ReadyRec PyTorch adapter. One isolated working directory per attempt."""

from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))

import argparse
import gzip
import hashlib
import json
import math
import os
import time

import torch
import torch.nn.functional as F

from evaluation import evaluate, observed, predict, prefixed, score
from models import build_model
from samples import (
    Features,
    exchange_digest,
    read_candidates,
    read_features,
    supervised,
)


def encoded(value):
    return json.dumps(value, allow_nan=False, separators=(",", ":"), sort_keys=True)


def save(name, value):
    path = Path(name + ".partial")
    if name.endswith(".json"):
        path.write_text(encoded(value), encoding="utf-8")
    else:
        torch.save(value, path)
    path.replace(name)


def identity(request):
    digest = hashlib.sha256()
    for name in (
        "runner.py",
        "samples.py",
        "evaluation.py",
        "models.py",
        "generative.py",
    ):
        digest.update(Path(__file__).with_name(name).read_bytes())
    if not request["feature_digest"]:
        raise ValueError("missing feature digest")
    return {
        "format": 1,
        "adapter": digest.hexdigest(),
        "config": request["config"],
        "feature_digest": request["feature_digest"],
        "torch_version": str(torch.__version__),
    }


def load(name, binding):
    state = torch.load(name, map_location="cpu", weights_only=True)
    if state["binding"] != binding:
        raise ValueError("incompatible engine, configuration or feature snapshot")
    return state


def select_device(cpu_test):
    if cpu_test:
        torch.set_num_threads(1)
        return torch.device("cpu")
    if not torch.cuda.is_available():
        raise RuntimeError("CUDA unavailable, refusing to run a GPU job on CPU")
    device = torch.device("cuda:0")
    torch.cuda.set_device(device)
    torch.cuda.reset_peak_memory_stats(device)
    return device


def memory(device):
    return (
        torch.cuda.max_memory_allocated(device) / 1048576
        if device.type == "cuda"
        else 0.0
    )


def pair_losses(model, batch, algorithm):
    if algorithm == "torch_generative":
        return model.pair_losses(batch)
    # The query (including its dropout mask) must be shared by both items.
    q = model.query(batch)
    positive = model.catalog(batch)
    negative = model.catalog(
        {"item": batch["negative_item"], "group": batch["negative_group"]}
    )
    delta = (q.float() * (positive.float() - negative.float())).sum(-1)
    loss = F.softplus(-delta)
    if algorithm == "torch_joint":
        difference = model.rank(q, positive) - model.rank(q, negative)
        loss = loss + F.softplus(-difference[:, 0].float())
    if algorithm == "torch_bert4rec":
        loss = loss + model.auxiliary_loss(batch).float()
    return loss


def objective(model, batch, features):
    params = features.params
    weight = batch["weight"]
    labels = batch["y"]
    if features.paired:
        loss = pair_losses(model, batch, features.algorithm)
        return (loss * weight).sum() / weight.sum()
    output = model(batch)
    logits = output["logits"].float()
    if logits.shape != labels.shape:
        raise ValueError("model output shape mismatch")
    if features.algorithm == "torch_regression":
        if params["loss"] == "huber":
            losses = F.huber_loss(
                logits, labels, reduction="none", delta=params["huber"]
            )
        elif params["loss"] == "mae":
            losses = (logits - labels).abs()
        else:
            losses = (logits - labels).square()
        return (losses[:, 0] * weight).sum() / weight.sum()
    losses = F.binary_cross_entropy_with_logits(logits, labels, reduction="none")
    effective = (
        weight[:, None]
        * batch["mask"]
        * torch.where(labels == 1, params["positive_weight"], 1.0)
    )
    mass = effective.sum(0)
    coefficients = [1, features.opts["secondary_weight"]][: labels.size(1)]
    factors = labels.new_tensor(coefficients) * (mass > 0)
    heads = (effective * losses).sum(0) / torch.where(mass > 0, mass, 1.0)
    loss = (heads * factors).sum() / factors.sum()
    if "aux_loss" in output:
        loss = loss + (weight * output["aux_loss"].float()).sum() / weight.sum()
    return loss


def optimizer_and_schedule(model, features):
    params, opts = features.params, features.opts
    optimizer_class = {
        "sgd": torch.optim.SGD,
        "adamw": torch.optim.AdamW,
        "adam": torch.optim.Adam,
    }
    optimizer = optimizer_class[opts["optimizer"]](
        model.parameters(), lr=params["learning_rate"], weight_decay=params["l2"]
    )
    schedule = None
    if opts["scheduler"] == "cosine":
        schedule = torch.optim.lr_scheduler.CosineAnnealingLR(
            optimizer, params["epochs"]
        )
    elif opts["scheduler"] == "plateau":
        schedule = torch.optim.lr_scheduler.ReduceLROnPlateau(
            optimizer, patience=0, factor=0.5
        )
    elif opts["scheduler"] != "none":
        raise ValueError("unknown scheduler")
    return optimizer, schedule


def train_epoch(model, features, data, optimizer, scaler, device):
    opts = features.opts
    model.train()
    count = data["x"].size(0)
    order = torch.randperm(count)
    size = opts["batch_size"]
    amp = device.type == "cuda" and opts["amp"]
    dtype = torch.float16 if scaler.is_enabled() else torch.bfloat16
    total = torch.zeros(3, device=device)
    for start in range(0, count, size):
        indexes = order[start : start + size]
        batch = {k: v.index_select(0, indexes).to(device) for k, v in data.items()}
        optimizer.zero_grad(set_to_none=True)
        with torch.autocast(device.type, dtype=dtype, enabled=amp):
            loss = objective(model, batch, features)
        scaler.scale(loss).backward()
        scaler.unscale_(optimizer)
        norm = torch.nn.utils.clip_grad_norm_(
            model.parameters(),
            opts["clip"] or math.inf,
            error_if_nonfinite=not scaler.is_enabled(),
        )
        scaler.step(optimizer)
        scaler.update()
        if scaler.is_enabled() and not torch.isfinite(norm):
            continue
        mass = batch["weight"].sum()
        total += torch.stack([loss.detach() * mass, norm.detach() * mass, mass])
    value, grad, mass = total.tolist()
    if not mass > 0 or not all(math.isfinite(v) for v in (mass, value, grad)):
        raise ValueError("epoch had no valid finite optimizer updates")
    return value / mass, grad / mass


def reload_model(binding, features, device, verification=None):
    state = load("best.pt", binding)
    features.restore(state["features"])
    model = build_model(binding["config"], features.sizes).to(device)
    model.load_state_dict(state["weights"], strict=True)
    model.eval()
    if verification is not None:
        logits = score(model, verification, device, features.opts["batch_size"])
        torch.testing.assert_close(logits, state["probe"], rtol=1e-5, atol=1e-6)
    return model


def fit(binding, features, train, valid, device, context):
    """The optimizer and checkpoint writer never receive held-out test rows."""
    opts, params = features.opts, features.params
    torch.manual_seed(params["seed"])
    data, stats = supervised(features, train, training=True)
    validation, _ = supervised(features, valid, train)
    probe = {k: v[:16] for k, v in validation.items()}
    model = build_model(binding["config"], features.sizes).to(device)
    optimizer, schedule = optimizer_and_schedule(model, features)
    gpu = device.type == "cuda"
    fp16 = gpu and opts["amp"] and not torch.cuda.is_bf16_supported()
    scaler = torch.amp.GradScaler("cuda", enabled=fp16)
    progress = dict(context, epochs=[], best_epoch=0)
    best = None
    if Path("checkpoint.pt").exists():
        saved = load("checkpoint.pt", binding)
        if (
            saved["features"] != features.frozen()
            or saved["device"] != context["device"]
        ):
            raise ValueError("incompatible checkpoint features or device")
        model.load_state_dict(saved["weights"], strict=True)
        optimizer.load_state_dict(saved["optimizer"])
        scaler.load_state_dict(saved["scaler"])
        if schedule:
            schedule.load_state_dict(saved["scheduler"])
        torch.set_rng_state(saved["rng"])
        if gpu:
            torch.cuda.set_rng_state(saved["cuda_rng"], device)
        progress, best = saved["progress"], saved["best"]
        if (
            saved["epoch"] != len(progress["epochs"])
            or best["epoch"] != progress["best_epoch"]
            or best["binding"] != binding
        ):
            raise ValueError("inconsistent checkpoint epoch or model")
        save("best.pt", best)
        del saved
    save("progress.json", progress)
    epochs = progress["epochs"]
    started = time.monotonic() - (epochs[-1]["elapsed_ms"] / 1000 if epochs else 0)
    for epoch in range(len(epochs) + 1, params["epochs"] + 1):
        if (
            opts["patience"]
            and len(epochs) - progress["best_epoch"] >= opts["patience"]
        ):
            break
        begin = time.monotonic()
        lr = optimizer.param_groups[0]["lr"]
        loss, norm = train_epoch(model, features, data, optimizer, scaler, device)
        throughput = data["x"].size(0) / max(time.monotonic() - begin, 1e-6)
        logits = score(model, validation, device, opts["batch_size"])
        values = observed(features, validation, logits, "valid")
        metric = values["valid/loss"]
        if not math.isfinite(metric):
            raise ValueError("nonfinite validation loss")
        if schedule:
            if opts["scheduler"] == "plateau":
                schedule.step(metric)
            else:
                schedule.step()
        if best is None or metric < best["loss"] - params["tolerance"]:
            best = dict(
                binding=binding,
                features=features.frozen(),
                epoch=epoch,
                loss=metric,
                weights={
                    k: v.detach().cpu().clone() for k, v in model.state_dict().items()
                },
                probe=score(model, probe, device, opts["batch_size"]),
            )
            save("best.pt", best)
            progress["best_epoch"] = epoch
        record = dict(
            values,
            epoch=epoch,
            lr=lr,
            grad_norm=norm,
            rows_per_second=throughput,
            gpu_memory_mb=memory(device),
            elapsed_ms=round((time.monotonic() - started) * 1000),
        )
        record["train/loss"] = loss
        epochs.append(record)
        save(
            "checkpoint.pt",
            dict(
                binding=binding,
                features=features.frozen(),
                device=context["device"],
                epoch=epoch,
                weights=model.state_dict(),
                optimizer=optimizer.state_dict(),
                scheduler=schedule.state_dict() if schedule else None,
                scaler=scaler.state_dict(),
                rng=torch.get_rng_state(),
                cuda_rng=torch.cuda.get_rng_state(device) if gpu else None,
                progress=progress,
                best=best,
            ),
        )
        save("progress.json", progress)
        print(encoded(record), flush=True)
    metrics = prefixed("train", stats)
    chosen = epochs[progress["best_epoch"] - 1]
    metrics.update(
        {
            "train/loss": chosen["train/loss"],
            "best_epoch": progress["best_epoch"],
            "epochs": len(epochs),
            "gpu_memory_mb": memory(device),
            "parameters": sum(p.numel() for p in model.parameters()),
        }
    )
    return metrics, probe


def cascade_inputs(request, features, folds):
    """The shortlist belongs to one prediction, not to the trained weights."""
    path = Path("candidates.jsonl.gz")
    if "cascade" in request:
        node = request["cascade"]
        if (
            request["phase"] != "predict"
            or not features.rec
            or not isinstance(node, dict)
            or node.get("stage") not in ("recall", "coarse", "rank", "rerank")
            or node.get("external") is not (node["stage"] != "recall")
        ):
            raise ValueError("invalid cascade stage")
        if node["external"]:
            return read_candidates(
                folds, features.params["pool"], request.get("candidate_digest")
            )
    if "candidate_digest" in request or path.exists() or path.is_symlink():
        raise ValueError("unexpected candidate exchange")
    return None


def run(phase, *, cpu_test=False):
    os.umask(0o077)
    device = select_device(cpu_test)
    context = dict(
        device=torch.cuda.get_device_name(device)
        if device.type == "cuda"
        else "cpu-test",
        torch_version=str(torch.__version__),
    )
    request = json.loads(Path("request.json").read_text(encoding="utf-8"))
    if request["phase"] != phase:
        raise ValueError("request phase mismatch")
    binding = identity(request)
    folds = read_features(request["config"])
    binding["exchange_digest"] = exchange_digest(folds)
    features = Features(request["config"], folds["train"])
    pools = cascade_inputs(request, features, folds)
    if phase == "train":
        metrics, probe = fit(
            binding, features, folds["train"], folds["valid"], device, context
        )
        model = reload_model(binding, features, device, verification=probe)
        metrics.update(evaluate(model, features, folds, device))
    elif phase == "predict":
        model = reload_model(binding, features, device)
        path = Path("predictions.jsonl.gz.partial")
        count = 0
        with gzip.open(path, "wt", encoding="utf-8") as stream:
            for record in predict(
                model,
                features,
                folds,
                device,
                cascade="cascade" in request,
                pools=pools,
            ):
                stream.write(encoded(record) + "\n")
                count += 1
        if not count:
            raise ValueError("no predictions")
        path.replace("predictions.jsonl.gz")
        metrics = {"gpu_memory_mb": memory(device), "predictions": count}
    else:
        raise ValueError("unsupported phase")
    result = dict(context, metrics=metrics)
    if pools is not None:
        result["candidates"] = request["candidate_digest"]
    save("result.json", result)
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="ReadyRec GPU worker")
    parser.add_argument("phase", choices=("train", "predict"))
    parser.add_argument(
        "--cpu-test", action="store_true", help="explicit CPU-only fixture checks"
    )
    args = parser.parse_args()
    run(args.phase, cpu_test=args.cpu_test)

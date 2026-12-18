"""在随仓库提供的两事件会话样例上验证模型替换。不是通用数据导入器。"""
import csv
import hashlib
import io
import json
from pathlib import Path

import torch
from torch.nn.functional import cross_entropy

from .registry import build, resolve

EXAMPLES = Path(__file__).resolve().parents[1] / 'examples/next_item'


def example_pairs():
    with (EXAMPLES / 'events.csv').open(newline='', encoding='utf-8') as stream:
        rows = list(csv.DictReader(stream))
    pairs = []
    for a, b in zip(rows[::2], rows[1::2], strict=True):
        if a['匿名会话'] != b['匿名会话'] or a['发生时间'] >= b['发生时间']:
            raise ValueError("仅接受自带的有序双事件样例")
        pairs.append((a['内容编号'], b['内容编号']))
    train = pairs[:224]
    vocab = sorted({x for pair in train for x in pair})
    ids = {x: i for i, x in enumerate(vocab)}
    encoded = torch.tensor([(ids[x], ids[y]) for x, y in pairs])
    return vocab, encoded.split([224, 48, 48])


def signature(spec, vocab):
    data = json.dumps([resolve(spec), vocab], sort_keys=True, separators=(',', ':'))
    return hashlib.sha256(data.encode()).hexdigest()


def restore(blob, spec, vocab):
    checkpoint = torch.load(io.BytesIO(blob), map_location="cpu", weights_only=True)
    if checkpoint['signature'] != signature(spec, vocab):
        raise ValueError("MODEL_SIGNATURE_MISMATCH")
    model = build(spec, len(vocab))
    model.load_state_dict(checkpoint['state_dict'], strict=True)
    return model.eval()


def fit(spec, vocab, train, valid):
    spec = resolve(spec)
    torch.manual_seed(42)
    shuffle = torch.Generator().manual_seed(42)
    model = build(spec, len(vocab))
    optimizer = torch.optim.AdamW(model.parameters(), lr=0.01)
    best_loss = float('inf')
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
            loss = cross_entropy(model(valid[:, 0]), valid[:, 1]).item()
        if not 0 <= loss < float('inf'):
            raise ValueError("NONFINITE_LOSS")
        if loss < best_loss:
            best_epoch, best_loss = epoch, loss
            buf = io.BytesIO()
            torch.save({'signature': signature(spec, vocab), 'state_dict': model.state_dict()}, buf)
            weights = buf.getvalue()
    return weights, best_epoch, best_loss


@torch.inference_mode()
def neighbors(model, train, n_items):
    targets = torch.zeros(n_items, dtype=torch.bool)
    targets[train[:, 1]] = True
    pools = {}
    for seeds in train[:, 0].unique().split(64):
        scores = model(seeds)
        if scores.shape != (len(seeds), n_items) or not torch.isfinite(scores).all():
            raise ValueError("INVALID_MODEL_OUTPUT")
        for seed, scores_row in zip(seeds.tolist(), scores):
            allowed = targets.clone()
            allowed[seed] = False
            order = scores_row.argsort(descending=True, stable=True)
            pools[seed] = order[allowed[order]][:50].tolist()
    return pools


def main():
    torch.set_num_threads(1)
    vocab, (train, valid, test) = example_pairs()
    for spec in json.loads((EXAMPLES / 'variants.json').read_text()):
        weights, epoch, loss = fit(spec, vocab, train, valid)
        model = restore(weights, spec, vocab)
        pools = neighbors(model, train, len(vocab))
        top5 = [pools.get(x, [])[:5] for x, _ in test.tolist()]
        hits = [1 / (row.index(y) + 1) if y in row else 0
                for row, y in zip(top5, test[:, 1].tolist())]
        print(json.dumps(dict(model=resolve(spec), epoch=epoch, valid_loss=loss,
                              hits_at_5=sum(r > 0 for r in hits), total=len(hits),
                              mrr_at_5=sum(hits)/len(hits))))


if __name__ == '__main__':
    main()

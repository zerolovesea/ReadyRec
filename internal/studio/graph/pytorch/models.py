"""ReadyRec model registry. All batch scores are logits, including ESMM's joint event.

Item IDs start at 2 (PAD=0, unknown=1). Histories are oldest first. Only the
runner constructs prefixes, negative pairs and sample weights. HSTU computes
relative gaps between historical events. No network reads the target label.
"""

from dataclasses import dataclass

import torch
from torch import nn
from torch.nn import functional as F

from generative import CatalogDecoder, LLM4Rec


@dataclass(frozen=True)
class Architecture:
    features: int
    hidden: tuple
    dim: int
    dropout: float
    length: int
    heads: int
    layers: int
    experts: int
    temperature: float


def _embedding(size, dim):
    table = nn.Embedding(size, dim, padding_idx=0)
    with torch.no_grad():
        table.weight.normal_(std=dim**-0.5)
        table.weight[0].zero_()
    return table


def _dense(width, arch, outputs=None):
    blocks = []
    for units in arch.hidden:
        blocks.extend([nn.Linear(width, units), nn.GELU(), nn.Dropout(arch.dropout)])
        width = units
    if outputs is not None:
        blocks.append(nn.Linear(width, outputs))
    return nn.Sequential(*blocks)


def _compact(data, valid):
    """Gather chronological valid entries before padding, entirely on-device."""
    indices = torch.argsort((~valid).long(), dim=1, stable=True)
    rows = torch.arange(data.shape[0], device=data.device)
    return data[rows[:, None], indices], valid.sum(1)


def _tokens(ids):
    known = ids >= 2
    return _compact(ids.masked_fill(~known, 0), known)


def _at(data, positions):
    return data[torch.arange(data.shape[0], device=data.device), positions]


def _last(states, lengths):
    final = _at(states, (lengths - 1).clamp_min(0))
    return final.masked_fill((lengths == 0)[:, None], 0)


def _mean_history(table, history):
    known = history >= 2
    embeddings = table(history.masked_fill(~known, 0))
    return embeddings.sum(1) / known.sum(1, keepdim=True).clamp_min(1)


def _sample_position(count):
    return (torch.rand_like(count, dtype=torch.float) * count).long()


def _token_loss(states, targets, table):
    """One supervised position per row. Padding and UNK never enter the softmax."""
    scores = F.linear(states, table.weight[2:])
    labels = targets.masked_fill(targets < 2, 1) - 2
    return F.cross_entropy(scores, labels, reduction="none", ignore_index=-1)


class Tabular(nn.Module):
    """A single raw output. Classification and regression use different objectives."""

    def __init__(self, arch, sizes):
        super().__init__()
        self.network = _dense(arch.features, arch, 1)

    def forward(self, batch):
        return {"logits": self.network(batch["x"]).float()}


class Retrieval(nn.Module):
    """Pair scoring and exact blocked retrieval use identical vectors."""

    def __init__(self, arch, sizes):
        super().__init__()
        self.items = _embedding(sizes["items"], arch.dim)
        self.dropout = nn.Dropout(arch.dropout)

    def catalog(self, batch):
        return self.items(batch["item"])

    def forward(self, batch):
        query = self.query(batch)
        return {"logits": (query * self.catalog(batch)).sum(-1, keepdim=True).float()}


class LastItem(Retrieval):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        # Directed transitions with separate source and destination spaces.
        self.source = _embedding(sizes["items"], arch.dim)
        self.context = nn.Linear(arch.features, arch.dim)

    def query(self, batch):
        ids, lengths = _tokens(batch["history"])
        recent = self.source(_at(ids, (lengths - 1).clamp_min(0)))
        return self.dropout(recent + self.context(batch["x"])).float()


class TwoTower(Retrieval):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.users = _embedding(sizes["users"], arch.dim)
        self.groups = _embedding(sizes["groups"], arch.dim)
        self.user_tower = _dense(arch.features + arch.dim * 2, arch, arch.dim)
        self.item_tower = _dense(arch.dim * 2, arch, arch.dim)
        self.temperature = arch.temperature

    def query(self, batch):
        history = _mean_history(self.items, batch["history"])
        features = torch.cat([batch["x"], self.users(batch["user"]), history], -1)
        return F.normalize(self.user_tower(features).float()) / self.temperature

    def catalog(self, batch):
        features = torch.cat(
            [self.items(batch["item"]), self.groups(batch["group"])], -1
        )
        return F.normalize(self.item_tower(features).float())


class Joint(TwoTower):
    """Optimize shortlist retrieval and candidate ranking in a single graph."""

    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.ranker = _dense(arch.dim * 3 + 1, arch, 1)

    def rank(self, query, catalog):
        product = query * catalog
        features = torch.cat(
            [query, catalog, product, product.sum(-1, keepdim=True)], -1
        )
        return self.ranker(features).float()

    def forward(self, batch):
        query, catalog = self.query(batch), self.catalog(batch)
        return {
            "logits": self.rank(query, catalog),
            "retrieval_logits": (query * catalog).sum(-1, keepdim=True),
        }


class YouTubeDNN(Retrieval):
    """History-pooled user network with a per-item output weight and prior."""

    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.users = _embedding(sizes["users"], arch.dim)
        self.history = _embedding(sizes["items"], arch.dim)
        self.user_net = _dense(arch.features + arch.dim * 2, arch, arch.dim)
        self.bias = nn.Embedding(sizes["items"], 1, padding_idx=0)
        nn.init.zeros_(self.bias.weight)

    def query(self, batch):
        history = _mean_history(self.history, batch["history"])
        features = torch.cat([batch["x"], self.users(batch["user"]), history], -1)
        state = self.user_net(features).float()
        return torch.cat([state, torch.ones_like(state[:, :1])], -1)

    def catalog(self, batch):
        return torch.cat([super().catalog(batch), self.bias(batch["item"])], -1)


class GRU4Rec(Retrieval):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.gru = nn.GRU(arch.dim, arch.dim, batch_first=True)
        self.context = nn.Linear(arch.features, arch.dim)

    def session(self, history):
        ids, lengths = _tokens(history)
        states, _ = self.gru(self.dropout(self.items(ids)))
        return _last(states, lengths), lengths > 0

    def query(self, batch):
        current, _ = self.session(batch["history"])
        return (current + self.context(batch["x"])).float()


class HierarchicalGRU(GRU4Rec):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.long_gru = nn.GRU(arch.dim + 1, arch.dim, batch_first=True)
        self.gate = nn.Linear(arch.dim * 2 + 1, arch.dim)

    def query(self, batch):
        current, active = self.session(batch["history"])
        sessions = batch["sessions"]
        count, windows, length = sessions.shape
        # Every session starts from its own zero state.
        encoded, valid = self.session(sessions.reshape(-1, length))
        gaps = torch.log1p(batch["session_gaps"]).unsqueeze(-1)
        data = torch.cat([encoded.reshape(count, windows, -1), gaps], -1)
        data, lengths = _compact(data, valid.reshape(count, windows))
        states, _ = self.long_gru(data)
        older = _last(states, lengths)
        gap = torch.log1p(batch["gap"]).reshape(-1, 1)
        gate = torch.sigmoid(self.gate(torch.cat([current, older, gap], -1)))
        both = gate * current + (1 - gate) * older
        combined = torch.where(active[:, None], both, older)
        combined = torch.where((lengths > 0)[:, None], combined, current)
        return (combined + self.context(batch["x"])).float()


class AttentionBlock(nn.Module):
    """Pre-normalized transformer block with explicit visibility and dropout."""

    def __init__(self, arch):
        super().__init__()
        self.heads = arch.heads
        self.attention = nn.Sequential(
            nn.LayerNorm(arch.dim), nn.Linear(arch.dim, 3 * arch.dim)
        )
        self.project = nn.Sequential(
            nn.Linear(arch.dim, arch.dim), nn.Dropout(arch.dropout)
        )
        self.feed = nn.Sequential(
            nn.LayerNorm(arch.dim),
            nn.Linear(arch.dim, 4 * arch.dim),
            nn.GELU(),
            nn.Dropout(arch.dropout),
            nn.Linear(4 * arch.dim, arch.dim),
            nn.Dropout(arch.dropout),
        )
        self.dropout = arch.dropout

    def forward(self, x, visible):
        batch, length, dim = x.shape
        qkv = self.attention(x).view(batch, length, 3, self.heads, dim // self.heads)
        query, key, value = qkv.transpose(1, 3).unbind(2)
        attended = F.scaled_dot_product_attention(
            query,
            key,
            value,
            attn_mask=visible,
            is_causal=visible is None,
            dropout_p=self.dropout if self.training else 0.0,
        )
        result = x + self.project(attended.transpose(1, 2).reshape_as(x))
        return result + self.feed(result)


class HSTUBlock(nn.Module):
    """Dense HSTU variant with shared relative position and elapsed-time biases."""

    def __init__(self, arch):
        super().__init__()
        self.heads = arch.heads
        self.uvqk = nn.Sequential(
            nn.LayerNorm(arch.dim), nn.Linear(arch.dim, 4 * arch.dim), nn.SiLU()
        )
        self.position_bias = nn.Parameter(torch.randn(arch.length) * 0.02)
        self.time_bias = nn.Parameter(torch.randn(32) * 0.02)
        self.norm = nn.LayerNorm(arch.dim)
        self.project = nn.Sequential(
            nn.Linear(arch.dim, arch.dim), nn.Dropout(arch.dropout)
        )

    def forward(self, x, offsets, buckets):
        batch, length, dim = x.shape
        uvqk = self.uvqk(x).view(batch, length, 4, self.heads, dim // self.heads)
        gate, value, query, key = uvqk.transpose(1, 3).unbind(2)
        score = query @ key.transpose(-1, -2)
        bias = self.position_bias[offsets] + self.time_bias[buckets]
        # Non-normalized pointwise aggregation. Future positions contribute zero.
        weights = F.silu(score + bias[:, None].to(score.dtype)).tril()
        context = (weights @ value).transpose(1, 2).reshape_as(x)
        gated = self.norm(context) * gate.transpose(1, 2).reshape_as(x)
        return x + self.project(gated)


class HSTU(Retrieval):
    """HSTU encoder for ReadyRec's pairwise next-item retrieval objective."""

    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        if arch.dim % arch.heads:
            raise ValueError("embedding_dim must be divisible by heads")
        self.blocks = nn.ModuleList(HSTUBlock(arch) for _ in range(arch.layers))
        self.norm = nn.LayerNorm(arch.dim)
        self.context = nn.Linear(arch.features, arch.dim)

    def encode(self, tokens, times):
        pos = torch.arange(tokens.size(1), device=tokens.device)
        offsets = (pos[:, None] - pos[None, :]).clamp_min(0)
        # Timestamps are microseconds. Subtract in integer space before rounding.
        delta = (times[:, :, None] - times[:, None, :]).clamp_min(0)
        buckets = torch.log2(1 + delta.float() / 1_000_000).long().clamp_max(31)
        states = self.dropout(tokens)
        for block in self.blocks:
            states = block(states, offsets, buckets)
        return self.norm(states)

    def query(self, batch):
        ids = batch["history"]
        # Compact IDs and timestamps together, preserving event order.
        events = torch.stack([ids, batch["history_time"]], dim=-1)
        events, lengths = _compact(events, ids >= 2)
        tokens, times = events.unbind(-1)
        final = _last(self.encode(self.items(tokens), times), lengths)
        return (final + self.context(batch["x"])).float()


class SASRec(Retrieval):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        if arch.dim % arch.heads:
            raise ValueError("embedding_dim must be divisible by heads")
        self.positions = nn.Embedding(arch.length + 1, arch.dim)
        self.blocks = nn.ModuleList(AttentionBlock(arch) for _ in range(arch.layers))
        self.norm = nn.LayerNorm(arch.dim)
        self.context = nn.Linear(arch.features, arch.dim)

    def encode(self, tokens, visible=None):
        positions = torch.arange(tokens.shape[1], device=tokens.device)
        states = self.dropout(tokens + self.positions(positions))
        for block in self.blocks:
            states = block(states, visible)
        return self.norm(states)

    def query(self, batch):
        ids, lengths = _tokens(batch["history"])
        # Right padding is never visible from a valid causal position.
        final = _last(self.encode(self.items(ids)), lengths)
        return (final + self.context(batch["x"])).float()


class BERT4Rec(SASRec):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.mask = nn.Parameter(torch.randn(arch.dim) * arch.dim**-0.5)

    def masked_state(self, ids, lengths, position):
        positions = torch.arange(ids.shape[1], device=ids.device)
        tokens = torch.where(
            (positions == position[:, None]).unsqueeze(-1), self.mask, self.items(ids)
        )
        visible = positions < lengths.clamp_min(1)[:, None]
        return _at(self.encode(tokens, visible[:, None, None, :]), position)

    def query(self, batch):
        # Append a single unknown position after the observed prefix.
        ids, lengths = _tokens(batch["history"])
        final = self.masked_state(F.pad(ids, (0, 1)), lengths + 1, lengths)
        return (final + self.context(batch["x"])).float()

    def auxiliary_loss(self, batch):
        ids, lengths = _tokens(batch["history"])
        position = _sample_position(lengths)
        state = self.masked_state(ids, lengths, position)
        return _token_loss(state, _at(ids, position), self.items)

    def forward(self, batch):
        results = super().forward(batch)
        if self.training:
            results["aux_loss"] = self.auxiliary_loss(batch)
        return results


class Candidate(nn.Module):
    """Reusable sparse fields for ranking a candidate against the user."""

    def __init__(self, arch, sizes):
        super().__init__()
        self.users = _embedding(sizes["users"], arch.dim)
        self.items = _embedding(sizes["items"], arch.dim)
        self.groups = _embedding(sizes["groups"], arch.dim)
        self.width = arch.features + arch.dim * 3

    def fields(self, batch):
        return (
            self.users(batch["user"]),
            self.items(batch["item"]),
            self.groups(batch["group"]),
        )

    def features(self, batch):
        return torch.cat([batch["x"], *self.fields(batch)], -1)


class DNN(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.classifier = _dense(self.width + arch.dim, arch, 1)

    def forward(self, batch):
        history = _mean_history(self.items, batch["history"])
        features = torch.cat([self.features(batch), history], -1)
        return {"logits": self.classifier(features).float()}


class Wide(nn.Module):
    def __init__(self, arch, sizes):
        super().__init__()
        self.linear = nn.Linear(arch.features, 1)
        self.users = _embedding(sizes["users"], 1)
        self.items = _embedding(sizes["items"], 1)
        self.groups = _embedding(sizes["groups"], 1)

    def forward(self, batch):
        return (
            self.linear(batch["x"])
            + self.users(batch["user"])
            + self.items(batch["item"])
            + self.groups(batch["group"])
        )


class WideDeep(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.wide = Wide(arch, sizes)
        # Bounded storage for the user x item-group categorical cross.
        self.cross = nn.Embedding(65536, 1)
        nn.init.zeros_(self.cross.weight)
        self.deep = _dense(self.width, arch, 1)

    def forward(self, batch):
        crossed = (batch["user"] * 1000003 + batch["group"]) % self.cross.num_embeddings
        wide = self.wide(batch) + self.cross(crossed)
        return {"logits": (wide + self.deep(self.features(batch))).float()}


class DeepFM(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.wide = Wide(arch, sizes)
        self.numeric = nn.Parameter(
            torch.randn(arch.features, arch.dim) * arch.dim**-0.5
        )
        self.deep = _dense((arch.features + 3) * arch.dim, arch, 1)

    @staticmethod
    def interactions(fields):
        summed = fields.sum(1).square() - fields.square().sum(1)
        return 0.5 * summed.sum(1, keepdim=True)

    def forward(self, batch):
        categorical = torch.stack(self.fields(batch), dim=1)
        numeric = self.numeric * batch["x"].unsqueeze(-1)
        fields = torch.cat([categorical, numeric], dim=1)
        logit = (
            self.wide(batch) + self.interactions(fields) + self.deep(fields.flatten(1))
        )
        return {"logits": logit.float()}


class WukongBlock(nn.Module):
    """Four low-rank interaction fields plus four linearly compressed fields."""

    def __init__(self, arch, count):
        super().__init__()
        self.compress = nn.Linear(count, 4, bias=False)
        self.factor = nn.Sequential(
            nn.LayerNorm(4 * count), _dense(4 * count, arch, 4 * arch.dim)
        )
        self.linear = nn.Linear(count, 4, bias=False)
        self.skip = nn.Identity() if count == 8 else nn.Linear(count, 8, bias=False)
        self.norm = nn.LayerNorm(arch.dim)

    def forward(self, fields):
        columns = fields.transpose(1, 2)
        # Project before the dot product to avoid the full field-by-field matrix.
        products = fields @ self.compress(columns)
        interactions = self.factor(products.flatten(1)).view(fields.size(0), 4, -1)
        linear = self.linear(columns).transpose(1, 2)
        residual = self.skip(columns).transpose(1, 2)
        return self.norm(torch.cat([interactions, linear], 1) + residual)


class Wukong(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.numeric = nn.Parameter(
            torch.randn(arch.features, arch.dim) * arch.dim**-0.5
        )
        self.blocks = nn.Sequential(
            *(
                WukongBlock(arch, arch.features + 3 if i == 0 else 8)
                for i in range(arch.layers)
            )
        )
        self.classifier = _dense(8 * arch.dim, arch, 1)

    def forward(self, batch):
        categorical = torch.stack(self.fields(batch), dim=1)
        numeric = self.numeric * batch["x"].unsqueeze(-1)
        features = self.blocks(torch.cat([categorical, numeric], dim=1))
        return {"logits": self.classifier(features.flatten(1)).float()}


class DCN(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.cross = nn.ModuleList(
            nn.Linear(self.width, 1, bias=False) for _ in range(arch.layers)
        )
        self.bias = nn.Parameter(torch.zeros(arch.layers, self.width))
        self.deep = _dense(self.width, arch)
        self.final = nn.Linear(self.width + arch.hidden[-1], 1)

    def forward(self, batch):
        inputs = crossed = self.features(batch)
        for layer, bias in zip(self.cross, self.bias):
            crossed = crossed + inputs * layer(crossed) + bias
        return {
            "logits": self.final(torch.cat([crossed, self.deep(inputs)], -1)).float()
        }


class DIN(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.activation = _dense(arch.dim * 4, arch, 1)
        self.classifier = _dense(self.width + arch.dim, arch, 1)

    def attention(self, target, states, valid):
        query = target[:, None].expand_as(states)
        features = torch.cat([query, states, query - states, query * states], -1)
        scores = self.activation(features).float().squeeze(-1)
        # Finite fill and a second mask give zero attention on empty histories.
        scores = scores.masked_fill(~valid, torch.finfo(scores.dtype).min)
        return F.softmax(scores, dim=1).masked_fill(~valid, 0).unsqueeze(-1)

    def forward(self, batch):
        ids = batch["history"]
        states = self.items(ids)
        weights = self.attention(self.items(batch["item"]), states, ids >= 2)
        interest = (weights * states).sum(1)
        features = torch.cat([self.features(batch), interest], -1)
        return {"logits": self.classifier(features).float()}


class DIEN(DIN):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.extract = nn.GRU(arch.dim, arch.dim, batch_first=True)
        self.evolve = nn.GRUCell(arch.dim, arch.dim)

    def forward(self, batch):
        ids, lengths = _tokens(batch["history"])
        states, _ = self.extract(self.items(ids))
        attention = self.attention(self.items(batch["item"]), states, ids >= 2)
        interest = torch.zeros_like(states[:, 0])
        for state, strength in zip(states.unbind(1), attention.unbind(1)):
            # AUGRU scales the GRU update, retaining the previous state at zero attention.
            updated = self.evolve(state, interest)
            interest = interest + strength * (updated - interest)
        features = torch.cat([self.features(batch), interest], -1)
        result = {"logits": self.classifier(features).float()}
        if self.training:
            # Supervise an actual transition within the observed prefix only.
            position = _sample_position((lengths - 1).clamp_min(0))
            target = _at(ids, (position + 1).clamp_max(ids.shape[1] - 1))
            target = target.masked_fill(lengths < 2, 0)
            result["aux_loss"] = _token_loss(_at(states, position), target, self.items)
        return result


class MultiScene(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.scenes = _embedding(sizes["scenes"], 8)
        self.bias = nn.Embedding(sizes["scenes"], 1, padding_idx=0)
        nn.init.zeros_(self.bias.weight)
        self.shared = _dense(self.width + 8, arch, 1)

    def forward(self, batch):
        features = torch.cat([self.features(batch), self.scenes(batch["scene"])], -1)
        return {"logits": (self.shared(features) + self.bias(batch["scene"])).float()}


def _heads(arch, tasks):
    return nn.ModuleList(nn.Linear(arch.hidden[-1], 1) for _ in range(tasks))


def _combine(heads, representations):
    scores = [head(features) for head, features in zip(heads, representations)]
    return {"logits": torch.cat(scores, dim=-1).float()}


class SharedBottom(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.shared = _dense(self.width, arch)
        self.heads = _heads(arch, sizes["tasks"])

    def forward(self, batch):
        shared = self.shared(self.features(batch))
        return _combine(self.heads, [shared] * len(self.heads))


def _experts(width, arch):
    return nn.ModuleList(_dense(width, arch) for _ in range(arch.experts))


def _mixture(gate, features, experts):
    weights = F.softmax(gate(features).float(), dim=-1)
    return (weights.unsqueeze(-1) * torch.stack(experts, 1)).sum(1)


class MMoE(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.experts = _experts(self.width, arch)
        self.gates = nn.ModuleList(
            nn.Linear(self.width, arch.experts) for _ in range(sizes["tasks"])
        )
        self.heads = _heads(arch, sizes["tasks"])

    def forward(self, batch):
        features = self.features(batch)
        outputs = [expert(features) for expert in self.experts]
        return _combine(
            self.heads, [_mixture(gate, features, outputs) for gate in self.gates]
        )


class STEM(Candidate):
    """Shared and target-specific embeddings with forward-only cross-task inputs."""

    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        tasks = sizes["tasks"]
        self.tables = nn.ModuleList(Candidate(arch, sizes) for _ in range(tasks))
        self.shared = _experts(self.width, arch)
        self.private = nn.ModuleList(_experts(self.width, arch) for _ in range(tasks))
        self.gates = nn.ModuleList(
            nn.Linear(self.width * 2, (tasks + 1) * arch.experts) for _ in range(tasks)
        )
        self.heads = _heads(arch, tasks)

    def forward(self, batch):
        common = self.features(batch)
        shared = [expert(common) for expert in self.shared]
        inputs = [table.features(batch) for table in self.tables]
        private = [
            [expert(x) for expert in group] for x, group in zip(inputs, self.private)
        ]
        tasks = []
        for i, gate in enumerate(self.gates):
            # Other tasks contribute to this prediction without receiving its loss.
            outputs = [
                value if i == j else value.detach()
                for j, group in enumerate(private)
                for value in group
            ]
            x = torch.cat([common, inputs[i]], -1)
            tasks.append(_mixture(gate, x, shared + outputs))
        return _combine(self.heads, tasks)


class Extraction(nn.Module):
    """One PLE level. Tasks see their private experts and the shared experts."""

    def __init__(self, width, arch, tasks, final=False):
        super().__init__()
        self.private = nn.ModuleList(_experts(width, arch) for _ in range(tasks))
        self.shared = _experts(width, arch)
        self.gates = nn.ModuleList(
            nn.Linear(width, 2 * arch.experts) for _ in range(tasks)
        )
        self.shared_gate = (
            None if final else nn.Linear(width, (tasks + 1) * arch.experts)
        )

    def forward(self, features, common):
        shared = [expert(common) for expert in self.shared]
        all_outputs = shared.copy()
        tasks = []
        for experts, gate, inputs in zip(self.private, self.gates, features):
            outputs = [expert(inputs) for expert in experts]
            all_outputs.extend(outputs)
            tasks.append(_mixture(gate, inputs, outputs + shared))
        mixture = None
        if self.shared_gate is not None:
            mixture = _mixture(self.shared_gate, common, all_outputs)
        return tasks, mixture


class PLE(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.first = Extraction(self.width, arch, sizes["tasks"])
        self.last = Extraction(arch.hidden[-1], arch, sizes["tasks"], final=True)
        self.heads = _heads(arch, sizes["tasks"])

    def forward(self, batch):
        features = self.features(batch)
        tasks, common = self.first([features] * len(self.heads), features)
        tasks, _ = self.last(tasks, common)
        return _combine(self.heads, tasks)


class HiNet(Candidate):
    """Compact scenario extraction and cross-scene attention before task gates."""

    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        count = sizes["scenes"] - 2  # PAD and unknown are not experts.
        if not 2 <= count <= 64:
            raise ValueError("expected 2–64 distinct training scenes")
        width = arch.hidden[-1]
        self.shared = _experts(self.width, arch)
        self.shared_gate = nn.Linear(self.width, arch.experts)
        # Factor the scenario experts into common bases and scene-specific
        # affine transforms. This bounds the parameter count at 64 scenes.
        self.bases = _experts(self.width, arch)
        self.scene_gate = nn.Linear(self.width, count * arch.experts)
        shape = (count, arch.experts, width)
        self.scale = nn.Parameter(torch.ones(shape))
        self.bias = nn.Parameter(torch.zeros(shape))
        self.attention = nn.Sequential(
            _embedding(sizes["scenes"], arch.dim), nn.Linear(arch.dim, count)
        )
        self.task = Extraction(3 * width, arch, sizes["tasks"], final=True)
        self.heads = _heads(arch, sizes["tasks"])

    def scenario(self, x, scene):
        shared = _mixture(self.shared_gate, x, [expert(x) for expert in self.shared])
        basis = torch.stack([expert(x) for expert in self.bases], dim=1)
        count, experts, _ = self.scale.shape
        gates = self.scene_gate(x).view(-1, count, experts).float().softmax(-1)
        # Combine the sub-experts without an explicit four-dimensional tensor.
        specific = torch.einsum("bse,beh,seh->bsh", gates, basis, self.scale)
        specific = specific + torch.einsum("bse,seh->bsh", gates, self.bias)
        index = scene - 2
        current = _at(specific, index.clamp_min(0))
        current = torch.where((index >= 0)[:, None], current, shared)
        own = index[:, None] == torch.arange(count, device=x.device)
        weights = self.attention(scene).float().masked_fill(own, -torch.inf).softmax(-1)
        others = (specific * weights.unsqueeze(-1)).sum(1)
        return torch.cat([shared, current, others], -1)

    def forward(self, batch):
        features = self.scenario(self.features(batch), batch["scene"])
        tasks, _ = self.task([features] * len(self.heads), features)
        return _combine(self.heads, tasks)


class ESMM(Candidate):
    def __init__(self, arch, sizes):
        super().__init__(arch, sizes)
        self.click = _dense(self.width, arch, 1)
        self.conversion = _dense(self.width, arch, 1)

    @staticmethod
    def joint_logit(click, conditional):
        # logit(sigmoid(click) * sigmoid(conditional)), without probability clamping.
        denominator = torch.cat([torch.zeros_like(click), click, conditional], -1)
        return click + conditional - torch.logsumexp(denominator, dim=-1, keepdim=True)

    def forward(self, batch):
        features = self.features(batch)
        click, conditional = (
            self.click(features).float(),
            self.conversion(features).float(),
        )
        joint = self.joint_logit(click, conditional)
        return {"logits": torch.cat([click, joint], -1)}


_MODELS = {
    "torch_mlp": Tabular,
    "torch_regression": Tabular,
    "torch_dnn": DNN,
    "torch_dot": LastItem,
    "torch_two_tower": TwoTower,
    "torch_youtube_dnn": YouTubeDNN,
    "torch_gru4rec": GRU4Rec,
    "torch_sasrec": SASRec,
    "torch_hstu": HSTU,
    "torch_generative": CatalogDecoder,
    "torch_llm4rec": LLM4Rec,
    "torch_bert4rec": BERT4Rec,
    "torch_hgru": HierarchicalGRU,
    "torch_deepfm": DeepFM,
    "torch_wide_deep": WideDeep,
    "torch_dcn": DCN,
    "torch_wukong": Wukong,
    "torch_din": DIN,
    "torch_dien": DIEN,
    "torch_shared_bottom": SharedBottom,
    "torch_mmoe": MMoE,
    "torch_stem": STEM,
    "torch_hinet": HiNet,
    "torch_ple": PLE,
    "torch_esmm": ESMM,
    "torch_multiscene": MultiScene,
    "torch_joint": Joint,
}


def build_model(config, sizes):
    """Construct only a registered architecture. Vocabulary sizes include both special IDs."""
    algorithm = config["algorithm"]
    if algorithm not in _MODELS:
        raise ValueError("unknown PyTorch algorithm")
    cls = _MODELS[algorithm]
    tasks = 2 if cls in (SharedBottom, MMoE, PLE, ESMM, STEM, HiNet) else 1
    if sizes["tasks"] != tasks:
        raise ValueError(f"{algorithm} requires {tasks} supervised targets")
    params = config["params"]
    options = params["torch"]
    arch = Architecture(
        features=sizes["features"],
        hidden=tuple(params["hidden"]),
        dim=options["embedding_dim"],
        dropout=options["dropout"],
        length=options["sequence_length"],
        heads=options["heads"],
        layers=options["layers"],
        experts=options["experts"],
        temperature=options["temperature"],
    )
    if not arch.hidden or not 0 < arch.temperature:
        raise ValueError("invalid hidden layers or temperature")
    return cls(arch, sizes)

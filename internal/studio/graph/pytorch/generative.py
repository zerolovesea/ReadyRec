"""Catalog-constrained autoregressive retrieval and frozen LLM soft prompts."""

import hashlib
import math
from pathlib import Path

import torch
from torch import nn
from torch.nn import functional as F


WEIGHTS = Path.home() / ".readyrec-studio-torch" / "SmolLM2-135M" / "model.safetensors"
# HuggingFaceTB/SmolLM2-135M, revision 93efa2f097d58c2a74874c7e644dbc9b0cee75a2.
WEIGHT_SHA256 = "80521b40281d6ce74e35c9282c22539e75aa0ac8578892b2a59955ef78d55da1"


class CatalogDecoder(nn.Module):
    """Generate two tokens: group, then item conditioned on that group.

    The codebook comes exclusively from the training catalog. Exact decoding
    evaluates all legal paths in parallel. No invalid combinations or beam
    pruning are needed at the worker's bounded catalog size.
    """

    def __init__(self, arch, sizes):
        super().__init__()
        from models import SASRec

        self.encoder = SASRec(arch, sizes)
        codes = torch.tensor(sizes["item_codes"], dtype=torch.long)
        if codes.shape != (sizes["items"] - 2,) or not codes.numel():
            raise ValueError("missing catalog codes")
        groups, indices = torch.unique(codes, sorted=True, return_inverse=True)
        self.register_buffer("prefix", indices)
        self.groups = nn.Embedding(len(groups), arch.dim)
        self.start = nn.Linear(arch.dim, len(groups))
        self.context = nn.Linear(arch.dim, arch.dim)
        self.gate = nn.Linear(arch.dim, arch.dim)
        self.offset = math.log(len(codes))

    def query(self, batch):
        state = self.encoder.query(batch)
        first = F.log_softmax(self.start(state).float(), -1)
        # Gate the next-token decoder by the generated prefix. Factor the
        # linear projection to avoid a [batch, catalog, hidden] activation.
        embeddings = self.encoder.items.weight[2:]
        parent = self.groups(self.prefix)
        weight = embeddings * self.gate(parent).sigmoid()
        scores = F.linear(self.context(state), weight).float() + (
            embeddings * parent
        ).sum(-1)
        codes = self.prefix.expand_as(scores)
        peak = first.new_full(first.shape, -torch.inf)
        peak.scatter_reduce_(1, codes, scores.detach(), "amax")
        shifted = scores - peak.gather(1, codes)
        mass = torch.zeros_like(first).scatter_add_(1, codes, shifted.exp())
        log_p = shifted + (first - mass.log()).gather(1, codes)
        # Zero denotes the uniform prior in observed binary metrics. Unknown
        # IDs have a neutral score and never participate in decoding.
        return F.pad(log_p + self.offset, (2, 0))

    def catalog(self, batch):
        # Compatibility with the pair-scoring API. Bulk decoding uses gather.
        return F.one_hot(batch["item"], self.prefix.numel() + 2).float()

    def forward(self, batch):
        return {"logits": self.query(batch).gather(1, batch["item"][:, None])}

    def pair_losses(self, batch):
        scores = self.query(batch)
        pos, neg = scores.gather(
            1, torch.stack([batch["item"], batch["negative_item"]], 1)
        ).unbind(1)
        # Pairwise preference + negative log likelihood of both target tokens.
        return F.softplus(neg - pos) + (self.offset - pos)


class FrozenSmolLM(nn.Module):
    """SmolLM2-135M decoder for soft prompts, without text input or a language head.

    Keep the pinned base as non-persistent buffers: it moves with the adapter
    but is never optimized or copied into project checkpoints. Gradients still
    flow through all 30 blocks to the trainable input projection.
    """

    width = 576

    def __init__(self):
        super().__init__()
        if not WEIGHTS.is_file():
            raise FileNotFoundError(
                "LLM4Rec requires local SmolLM2-135M weights at " + str(WEIGHTS)
            )
        try:
            from safetensors.torch import load
        except ImportError as err:
            raise RuntimeError(
                "LLM4Rec requires the safetensors package on the worker"
            ) from err
        blob = WEIGHTS.read_bytes()
        if hashlib.sha256(blob).hexdigest() != WEIGHT_SHA256:
            raise ValueError("SmolLM2-135M checksum mismatch")
        tensors = load(blob)
        del blob

        def weight(key):
            return tensors.pop("model." + key + ".weight").float()

        self.register_buffer("norm", weight("norm"), persistent=False)
        self.register_buffer("bos", weight("embed_tokens")[0].clone(), persistent=False)
        self.blocks = nn.ModuleList()
        for i in range(30):
            block = nn.Module()
            for name, key in (
                ("input_norm", "input_layernorm"),
                ("query", "self_attn.q_proj"),
                ("key", "self_attn.k_proj"),
                ("value", "self_attn.v_proj"),
                ("out", "self_attn.o_proj"),
                ("post_norm", "post_attention_layernorm"),
                ("gate", "mlp.gate_proj"),
                ("up", "mlp.up_proj"),
                ("down", "mlp.down_proj"),
            ):
                block.register_buffer(
                    name, weight(f"layers.{i}.{key}"), persistent=False
                )
            self.blocks.append(block)
        inverse = 100000.0 ** (-torch.arange(0, 64, 2, dtype=torch.float) / 64)
        self.register_buffer("inverse", inverse, persistent=False)

    def forward(self, hidden):
        batch, length, _ = hidden.shape
        angles = torch.outer(
            torch.arange(length, device=hidden.device), self.inverse
        ).repeat(1, 2)
        cos, sin = angles.cos(), angles.sin()

        def norm(x, weight):
            return F.rms_norm(x.float(), (self.width,), weight, eps=1e-5)

        def heads(x, weight):
            return F.linear(x, weight).view(batch, length, -1, 64).transpose(1, 2)

        def rotate(x):
            left, right = x.chunk(2, dim=-1)
            return (x * cos + torch.cat((-right, left), -1) * sin).to(x.dtype)

        for layer in self.blocks:
            x = norm(hidden, layer.input_norm)
            q = rotate(heads(x, layer.query))
            k = rotate(heads(x, layer.key)).repeat_interleave(3, dim=1)
            v = heads(x, layer.value).repeat_interleave(3, dim=1)
            y = F.scaled_dot_product_attention(q, k, v, is_causal=True)
            hidden = hidden + F.linear(y.transpose(1, 2).reshape_as(hidden), layer.out)
            x = norm(hidden, layer.post_norm)
            gated = F.silu(F.linear(x, layer.gate)) * F.linear(x, layer.up)
            hidden = hidden + F.linear(gated, layer.down)
        return norm(hidden, self.norm)


class LLM4Rec(nn.Module):
    """Train continuous behavior tokens and a retrieval head against a frozen LM."""

    def __init__(self, arch, sizes):
        super().__init__()
        from models import _embedding

        self.lm = FrozenSmolLM()
        self.length = arch.length
        self.items = _embedding(sizes["items"], arch.dim)
        self.context = nn.Linear(arch.features, arch.dim)
        self.project = nn.Sequential(
            nn.Dropout(arch.dropout),
            nn.Linear(arch.dim, self.lm.width),
            nn.LayerNorm(self.lm.width),
        )
        self.head = nn.Linear(self.lm.width, arch.dim)

    def query(self, batch):
        from models import _at, _tokens

        tokens, lengths = _tokens(batch["history"])
        # Canonical width keeps a change to padding alone from changing the
        # attention kernel or the score. Keep the newest events on overflow.
        pos = torch.arange(self.length, device=tokens.device)
        start = (lengths - self.length).clamp_min(0)
        tokens = F.pad(tokens, (0, max(0, self.length - tokens.size(1))))
        tokens = tokens.gather(1, start[:, None] + pos)
        lengths = lengths.clamp_max(self.length)
        prompt = torch.cat(
            (self.context(batch["x"])[:, None], self.items(tokens)), dim=1
        )
        # Use the pretrained BOS token and soft prompts at the embedding scale.
        inputs = torch.cat(
            (self.lm.bos.expand(len(tokens), 1, -1), 0.02 * self.project(prompt)), dim=1
        )
        summary = _at(self.lm(inputs), lengths + 1)
        return F.normalize(self.head(summary).float()) * 10

    def catalog(self, batch):
        return F.normalize(self.items(batch["item"]).float())

    def forward(self, batch):
        return {
            "logits": (self.query(batch) * self.catalog(batch)).sum(1, keepdim=True)
        }

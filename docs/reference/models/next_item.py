"""可替换的单步模型。输入 LongTensor[B]，返回未归一化分数 FloatTensor[B,N]。"""
from torch import nn


def mlp(n_items, *, dim, hidden, activation, dropout):
    layers = [nn.Embedding(n_items, dim)]
    nonlinear = {"relu": nn.ReLU, "gelu": nn.GELU}[activation]
    for width in hidden:
        layers.extend([nn.Linear(dim, width), nonlinear()])
        if dropout:
            layers.append(nn.Dropout(dropout))
        dim = width
    return nn.Sequential(*layers, nn.Linear(dim, n_items))


class DotProduct(nn.Module):
    """源与目标采用独立嵌入，保留 A→B 和 B→A 的方向差异。"""

    def __init__(self, n_items, *, dim):
        super().__init__()
        self.source = nn.Embedding(n_items, dim)
        self.target = nn.Embedding(n_items, dim)

    def forward(self, seeds):
        return self.source(seeds) @ self.target.weight.T

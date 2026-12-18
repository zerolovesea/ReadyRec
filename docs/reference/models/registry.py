"""随包登记构造器和参数。对外仅导出可序列化的清单。"""
import json
from copy import deepcopy
from jsonschema import Draft202012Validator

from .next_item import DotProduct, mlp

DEFAULT = {"name": "next_mlp", "version": 1, "params": {}}
DIM = {"type": "integer", "minimum": 4, "maximum": 128, "default": 32}
# 同一输入、输出和训练目标组成一个槽位，每个实现只注册一次。
NEXT_MODELS = {
    ("next_mlp", 1): ("上一条内容预测", mlp, {
        "dim": DIM,
        "hidden": {"type": "array", "minItems": 1, "maxItems": 4,
                   "items": {"type": "integer", "minimum": 4, "maximum": 256},
                   "default": [64]},
        "activation": {"type": "string", "enum": ["relu", "gelu"], "default": "relu"},
        "dropout": {"type": "number", "minimum": 0, "maximum": 0.5, "default": 0},
    }),
    ("next_dot", 1): ("源与目标向量匹配", DotProduct, {"dim": DIM}),
}


def params_schema(fields):
    return {"type": "object", "properties": fields, "additionalProperties": False}


def catalog():
    return [{"name": name, "version": version, "label": label,
             "slot": "next_item_v1", "params_schema": deepcopy(params_schema(fields))}
            for (name, version), (label, _, fields) in NEXT_MODELS.items()]


def resolve(spec):
    """仅省略 next_model 时由调用方传 DEFAULT，显式 null 和未知项均拒绝。"""
    if (not isinstance(spec, dict) or set(spec) != {"name", "version", "params"}
            or not isinstance(spec["name"], str) or type(spec["version"]) is not int):
        raise ValueError("INVALID_MODEL_SPEC")
    key = spec["name"], spec["version"]
    if key not in NEXT_MODELS:
        raise ValueError("MODEL_UNAVAILABLE")
    _, _, fields = NEXT_MODELS[key]
    params = spec["params"]
    json.dumps(params, allow_nan=False)
    error = next(Draft202012Validator(params_schema(fields)).iter_errors(params), None)
    if error:
        raise ValueError(f"INVALID_MODEL_PARAMS {error.json_path} ({error.validator})")
    normalized = {}
    for name, field in fields.items():
        value = params.get(name, field["default"])
        # JSON Schema 接受 32.0 这类数学上的整数，构造 PyTorch 层前统一类型。
        if field["type"] == "integer":
            value = int(value)
        elif field["type"] == "number":
            value = float(value)
        elif field["type"] == "array" and field["items"]["type"] == "integer":
            value = list(map(int, value))
        normalized[name] = deepcopy(value)
    return {**spec, "params": normalized}


def build(spec, n_items):
    resolved = resolve(spec)
    factory = NEXT_MODELS[resolved["name"], resolved["version"]][1]
    return factory(n_items, **resolved["params"])


if __name__ == "__main__":
    print(json.dumps(catalog(), ensure_ascii=False, indent=2))

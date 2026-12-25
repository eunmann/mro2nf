import json


def read(value):
    if isinstance(value, dict):
        return {k: read(v) for k, v in value.items()}
    if isinstance(value, list):
        return [read(v) for v in value]
    if isinstance(value, str):
        with open(value) as handle:
            return handle.read()
    return value


def main(args, outs):
    names = ["n", "file", "ns", "rec", "recs", "kept"]
    outs.s = json.dumps([read(getattr(args, n)) for n in names], sort_keys=True)

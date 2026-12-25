import json


def read(value):
    if isinstance(value, dict):
        return {k: read(v) for k, v in value.items()}
    if isinstance(value, str):
        with open(value) as handle:
            return handle.read()
    return value


def main(args, outs):
    outs.s = json.dumps([read(args.a), read(args.b), read(args.own)], sort_keys=True)

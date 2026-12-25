import json


def main(args, outs):
    outs.s = json.dumps(args.totals, sort_keys=True)

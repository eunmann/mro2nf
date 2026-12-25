import json


def main(args, outs):
    outs.s = json.dumps(args.ss, sort_keys=True)

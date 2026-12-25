import os


def main(args, outs):
    outs.size = os.path.getsize(args.part) + args.own["id"] + args.other["id"]

import os


def main(args, outs):
    outs.size = sum(os.path.getsize(p) for p in args.own["parts"] + args.other["parts"])

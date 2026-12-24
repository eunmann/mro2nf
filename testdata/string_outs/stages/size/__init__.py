import os


def main(args, outs):
    outs.sizes = [os.path.getsize(path) for path in [args.name] + args.names]

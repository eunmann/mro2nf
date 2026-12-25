import os
import time


def main(args, outs):
    # mrp removes the join's tmp dir while it starts its readers.
    time.sleep(1)
    outs.seen = args.f is not None and os.path.exists(args.f)

def main(args, outs):
    outs.m = None if args.n is None else args.n * 10 + (args.k or 0)
    outs.ns = [args.n, 1, 2]

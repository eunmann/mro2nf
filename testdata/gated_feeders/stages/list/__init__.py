def main(args, outs):
    outs.xs = None if args.n < 0 else list(range(args.n))
    outs.xss = [outs.xs, [args.n]]

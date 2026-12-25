def main(args, outs):
    outs.sum = sum(v or 0 for v in args.values or [])

def main(args, outs):
    with open(args.f) as f:
        outs.n = args.i * 10 + len(f.read())

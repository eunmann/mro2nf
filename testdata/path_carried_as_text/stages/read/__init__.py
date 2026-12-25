def main(args, outs):
    with open(args.f) as f:
        outs.seen = f.read()

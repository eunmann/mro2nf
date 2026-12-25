def main(args, outs):
    with open(args.f) as first, open(args.g) as second:
        outs.s = first.read() + "+" + second.read()
    with open(outs.both, "w") as handle:
        handle.write(outs.s)

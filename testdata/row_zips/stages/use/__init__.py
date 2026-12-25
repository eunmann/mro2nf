def main(args, outs):
    with open(args.f) as handle:
        outs.s = handle.read()
    with open(outs.copy, "w") as handle:
        handle.write(outs.s)

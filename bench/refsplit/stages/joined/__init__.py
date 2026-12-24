def main(args, outs):
    outs.n = 0
    for path in (args.f, args.g):
        with open(path) as handle:
            outs.n += len(handle.read())

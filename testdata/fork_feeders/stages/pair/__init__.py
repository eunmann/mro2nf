def main(args, outs):
    with open(args.f) as handle:
        outs.n = len(handle.read())
    if args.g:
        with open(args.g) as handle:
            outs.n += 100 * len(handle.read())

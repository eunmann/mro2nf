def main(args, outs):
    outs.seen = []
    for path in (args.reads, args.index, args.sorted):
        with open(path) as handle:
            outs.seen.append(handle.read())

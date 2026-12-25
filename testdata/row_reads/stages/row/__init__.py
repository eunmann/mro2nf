def read(path):
    with open(path) as handle:
        return handle.read()


def main(args, outs):
    row = "null" if args.row is None else ",".join(read(f) for f in args.row)
    outs.s = ("" if args.f is None else read(args.f)) + ":" + row

def read(path):
    if path is None:
        return "-"
    with open(path) as handle:
        return handle.read()


def main(args, outs):
    outs.s = read(args.f) + "+" + read(args.g)

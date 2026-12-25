import martian


def read(path):
    with open(path) as h:
        return h.read()


def split(args):
    return {"chunks": [{"chunk": p} for p in args.many], "join": {}}


def main(args, outs):
    outs.piece = "%s with %s" % (read(args.chunk), read(args.small))


def join(args, outs, chunk_defs, chunk_outs):
    outs.seen = "; ".join(c.piece for c in chunk_outs)
    outs.copy = martian.make_path("copy.txt")
    with open(outs.copy, "w") as h:
        h.write(read(args.small))

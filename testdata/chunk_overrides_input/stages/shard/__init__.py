import os


def split(args):
    chunks = [{"i": 0}]
    for i in (1, 2):
        path = os.path.join(os.getcwd(), "shard_%d.txt" % i)
        with open(path, "w") as handle:
            handle.write("shard %d" % i)
        chunks.append({"i": i, "f": path})
    return {"chunks": chunks}


def main(args, outs):
    with open(args.f) as handle:
        outs.seen = "%d: %s" % (args.i, handle.read())


def join(args, outs, chunk_defs, chunk_outs):
    outs.mains = [out.seen for out in chunk_outs]
    with open(args.f) as handle:
        outs.joined = handle.read()

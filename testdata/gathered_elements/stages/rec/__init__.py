import martian


def write(name, text):
    path = martian.make_path(name)
    if isinstance(path, bytes):
        path = path.decode("utf-8")
    with open(path, "w") as handle:
        handle.write(text)
    return path


def main(args, outs):
    def rec(i):
        name = "rec_%d_%d.txt" % (args.id, i)
        return {"file": write(name, name), "n": i}

    outs.n = args.id * 10
    outs.file = write("file_%d.txt" % args.id, "file %d" % args.id)
    outs.ns = [args.id * 10 + i for i in range(args.id)]
    outs.rec = rec(9)
    outs.recs = [rec(i) for i in range(args.id)]
    outs.three = [rec(i) for i in range(3, 6)]

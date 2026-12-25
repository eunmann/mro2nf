import martian


def main(args, outs):
    outs.fs = []
    for i in range(args.n):
        path = martian.make_path("%d_%d.txt" % (args.n, i))
        if isinstance(path, bytes):
            path = path.decode("utf-8")
        with open(path, "w") as handle:
            handle.write("%d of %d" % (i, args.n))
        outs.fs.append(path)

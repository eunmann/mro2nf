import martian


def row(name, n):
    paths = []
    for i in range(n):
        path = martian.make_path("%s_%d.txt" % (name, i))
        if isinstance(path, bytes):
            path = path.decode("utf-8")
        with open(path, "w") as handle:
            handle.write("%s_%d" % (name, i))
        paths.append(path)
    return paths


def main(args, outs):
    n = args.name
    outs.fs = row(n + "_fs", 2)
    outs.fss = [row(n + "_fss0", 2), row(n + "_fss1", 2)]
    outs.deep = [[row(n + "_d00", 2), []], [row(n + "_d10", 1), None]]

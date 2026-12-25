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
    # Rows no outer fork takes, and an empty and a null row of the output
    # that fixes none of the outer forks.
    if args.extra == 2:
        outs.fss = [row(n + "_f0", 3), []] + [row(n + "_x", 1), None]
        outs.keyed = {"b": None, "a c": row(n + "_ka", 2), "z": row(n + "_kz", 1)}
        outs.deep = [[row(n + "_d00", 1), None, row(n + "_d02", 1)], [row(n + "_d10", 2)], None]
    else:
        outs.fss = [row(n + "_f0", 2), row(n + "_f1", 1)] + [row(n + "_x", 1) for _ in range(args.extra)]
        outs.keyed = {"b": row(n + "_kb", 2), "a c": row(n + "_ka", 1)}
        outs.deep = [[row(n + "_d00", 2), row(n + "_d01", 1)], [row(n + "_d10", 1)]]
    outs.done = n

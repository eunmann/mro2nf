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
    outs.fss = [row("f0", 2), row("f1", 1), row("f2", 3)]
    outs.keyed = {"b": row("kb", 2), "a c": row("ka", 1)}

import martian


def main(args, outs):
    outs.fs = []
    for i in range(args.n):
        path = martian.make_path("f%d.txt" % i)
        if isinstance(path, bytes):
            path = path.decode("utf-8")
        with open(path, "w") as handle:
            handle.write("x" * (args.n * 10 + i))
        outs.fs.append(path)

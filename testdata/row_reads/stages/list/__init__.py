import martian


def main(args, outs):
    outs.fs = []
    for i in range(int(args.n)):
        path = martian.make_path("l%d_%d.txt" % (args.n, i))
        if isinstance(path, bytes):
            path = path.decode("utf-8")
        with open(path, "w") as handle:
            handle.write("l%d_%d" % (args.n, i))
        outs.fs.append(path)

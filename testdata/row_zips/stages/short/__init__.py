import martian


def main(args, outs):
    outs.fss = []
    for i in range(args.rows):
        path = martian.make_path("%s_%d.txt" % (args.name, i))
        if isinstance(path, bytes):
            path = path.decode("utf-8")
        with open(path, "w") as handle:
            handle.write(args.name)
        outs.fss.append([path])

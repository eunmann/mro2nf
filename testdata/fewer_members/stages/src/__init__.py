import martian


def write(name):
    path = martian.make_path(name)
    if isinstance(path, bytes):
        path = path.decode("utf-8")
    with open(path, "w") as handle:
        handle.write(name)
    return path


def main(args, outs):
    outs.recs = [
        {
            "id": i,
            "a": write("%s_a%d.txt" % (args.name, i)),
            "b": write("%s_b%d.txt" % (args.name, i)),
        }
        for i in range(2)
    ]

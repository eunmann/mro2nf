import martian


def write(name):
    path = martian.make_path(name + ".txt")
    if isinstance(path, bytes):
        path = path.decode("utf-8")
    with open(path, "w") as handle:
        handle.write(name)
    return path


def main(args, outs):
    outs.rows = []
    for i in range(2):
        tag = "%s%d" % (args.tag, i)
        outs.rows.append({
            "id": i,
            "head": write(tag + "_head"),
            "name": write(tag + "_name"),
            "parts": [write("%s_part%d" % (tag, j)) for j in range(2)],
            "keyed": {"k": write(tag + "_keyed")},
        })

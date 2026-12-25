def read(path):
    with open(path) as handle:
        return handle.read()


def main(args, outs):
    out = []
    for row in (args.row, args.other):
        out.append("%d" % row["id"])
        out += [read(p) for p in [row["head"]] + row["parts"] + [row["keyed"]["k"]]]
    outs.s = " ".join(out)

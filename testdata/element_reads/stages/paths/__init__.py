import martian


def main(args, outs):
    outs.ps = []
    for i in range(args.n):
        path = martian.make_path("p%d.txt" % i)
        with open(path, "w") as h:
            h.write("path %d" % i)
        outs.ps.append(path)
    outs.named = {"n%d" % i: p for i, p in enumerate(outs.ps)}
    outs.rows = [outs.ps, outs.ps[:1]]
    outs.places = [{"p": p} for p in outs.ps]

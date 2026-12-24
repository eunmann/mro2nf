import martian


def main(args, outs):
    outs.ms = []
    for i in range(args.n):
        made = {"a": i}
        for k in "fg":
            made[k] = martian.make_path("%s%d.txt" % (k, i))
            with open(made[k], "w") as h:
                h.write("%s %d" % (k, i))
        outs.ms.append(made)

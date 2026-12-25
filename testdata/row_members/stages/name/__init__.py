def main(args, outs):
    with open(args.row["name"]) as handle:
        outs.s = "%s %d" % (handle.read(), args.other["id"])

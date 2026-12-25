def main(args, outs):
    with open(args.part) as part, open(args.other["head"]) as head:
        outs.s = "%d %s %s" % (args.row["id"], part.read(), head.read())

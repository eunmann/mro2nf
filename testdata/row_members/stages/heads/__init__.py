def main(args, outs):
    with open(args.other["head"]) as handle:
        head = handle.read()
    outs.s = "%s %d %s" % (",".join(args.other), args.other["id"], head)
    with open(outs.copy, "w") as handle:
        handle.write(head)

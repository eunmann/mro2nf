def main(args, outs):
    with open(args.one) as h:
        outs.seen = "%s of %s and %s" % (h.read(), args.names, args.recs)

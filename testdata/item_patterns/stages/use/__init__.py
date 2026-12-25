def main(args, outs):
    one = "none"
    if args.one is not None:
        with open(args.one) as h:
            one = h.read()
    outs.seen = "%s of %s and %s" % (one, args.names, args.recs)

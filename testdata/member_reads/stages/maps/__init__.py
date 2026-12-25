def main(args, outs):
    outs.seen = "; ".join("%s=%s" % (k, open(m[k]).read()) for m in args.maps for k in sorted(m))

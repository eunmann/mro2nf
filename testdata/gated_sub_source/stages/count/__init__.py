def main(args, outs):
    outs.none = args.ys is None
    outs.n = len(args.ys or [])

def main(args, outs):
    outs.z = -1 if args.ys is None else 10 * args.w + len(args.ys)

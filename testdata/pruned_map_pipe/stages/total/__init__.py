# 10 per element beside their sum, and -1 for null, tell null, no elements and
# zeros apart.
def main(args, outs):
    outs.s = -1 if args.ys is None else 10 * len(args.ys) + sum(args.ys)

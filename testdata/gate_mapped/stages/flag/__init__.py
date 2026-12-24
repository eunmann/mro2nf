def main(args, outs):
    outs.off = args.x % 2 == 0
    outs.st = {"off": args.x % 3 == 0}

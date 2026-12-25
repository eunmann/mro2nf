def main(args, outs):
    outs.n = (args.a or 0) + (args.b or 0) + (args.c or 0)

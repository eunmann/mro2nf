def main(args, outs):
    outs.values = list(range(args.id))
    outs.skip = args.id == 2

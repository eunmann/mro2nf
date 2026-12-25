def main(args, outs):
    outs.y = args.x * args.x
    with open(outs.f, "w") as f:
        f.write("%d\n" % outs.y)

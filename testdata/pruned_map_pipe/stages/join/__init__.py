def main(args, outs):
    with open(outs.f, "w") as f:
        f.write("null" if args.fs is None else "%d files" % len(args.fs))

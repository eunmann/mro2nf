def main(args, outs):
    texts = []
    for name in args.fs:
        with open(name) as handle:
            texts.append(handle.read())
    outs.s = "%s %s" % (", ".join(texts), args.ss)

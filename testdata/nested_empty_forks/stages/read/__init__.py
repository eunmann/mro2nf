def main(args, outs):
    outs.texts = []
    for path in args.fs:
        with open(path) as f:
            outs.texts.append(f.read())

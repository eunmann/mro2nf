def main(args, outs):
    with open(args.note) as f:
        outs.y = int(f.read())

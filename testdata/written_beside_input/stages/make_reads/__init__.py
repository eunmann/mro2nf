def main(args, outs):
    with open(outs.reads, "w") as handle:
        handle.write(args.body)

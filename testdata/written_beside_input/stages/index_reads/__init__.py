def main(args, outs):
    index = args.reads + ".bai"
    with open(index, "w") as handle:
        handle.write("INDEX")
    outs.index = index
    outs.reads = args.reads

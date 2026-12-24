def main(args, outs):
    with open(args.reads) as handle:
        body = "".join(sorted(handle.read()))
    with open(args.reads, "w") as handle:
        handle.write(body)
    outs.sorted = args.reads

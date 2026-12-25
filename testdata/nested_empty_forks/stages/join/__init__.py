def main(args, outs):
    with open(outs.f, "w") as f:
        f.write("lane %d: %d files" % (args.id, len(args.fs)))

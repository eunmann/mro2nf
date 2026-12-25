def main(args, outs):
    outs.text = "%s of %d" % (args.label, len(args.names))

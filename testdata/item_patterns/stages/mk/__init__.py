import martian


def write(name, text):
    path = martian.make_path(name)
    with open(path, "w") as h:
        h.write(text)
    return path


def main(args, outs):
    outs.big = write("big.txt", "big %d" % args.x)
    outs.name = "n%d" % args.x
    outs.rec = {"big": write("rec.txt", "rec %d" % args.x), "name": "r%d" % args.x}

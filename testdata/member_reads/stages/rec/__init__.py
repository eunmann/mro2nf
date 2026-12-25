import martian


def main(args, outs):
    def at(leaf):
        path = martian.make_path("%s.txt" % leaf)
        with open(path, "w") as h:
            h.write("fork %d %s" % (args.x, leaf))
        return path

    outs.rec = {
        "big": at("big"),
        "small": at("small"),
        "name": "x%d" % args.x,
        "skip": False,
        "token": at("token"),
        "inner": {"deep": at("deep"), "deep_big": at("deep_big"), "n": args.x},
        "list": [],
        "by": None,
    }

import os

import martian


def write(name, text):
    path = martian.make_path(name)
    if not os.path.isdir(os.path.dirname(path)):
        os.makedirs(os.path.dirname(path))
    with open(path, "w") as h:
        h.write(text)
    return path


def rec(name):
    def at(leaf):
        return write("%s/%s.txt" % (name, leaf), "%s %s" % (name, leaf))

    return {
        "big": at("big"),
        "small": at("small"),
        "name": name,
        "skip": True,
        "token": at("token"),
        "inner": {"deep": at("deep"), "deep_big": at("deep_big"), "n": len(name)},
        "list": [at("l0"), at("l1")],
        "by": {"a": at("a"), "b": None},
    }


def main(args, outs):
    outs.rec = rec("one")
    outs.recs = [rec("r%d" % i) for i in range(args.n)]
    outs.keyed = {"k%d" % i: rec("k%d" % i) for i in range(args.n)}
    outs.plain = write("plain.txt", "plain")
    outs.pairs = [{"typed": write("typed%d.txt" % i, "typed %d" % i), "token": write("tok%d.txt" % i, "token %d" % i)} for i in range(2)]

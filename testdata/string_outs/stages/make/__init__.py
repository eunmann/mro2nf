import os

import martian


def _write(name, text):
    path = martian.make_path(name)
    if isinstance(path, bytes):
        path = path.decode("utf-8")
    with open(path, "w") as handle:
        handle.write(text)
    return path


def main(args, outs):
    outs.made = _write("made.txt", "made %d" % args.n)
    outs.hidden = _write("hidden.txt", "hidden %d" % args.n)
    outs.row = [_write("row%d.txt" % i, "row %d %d" % (args.n, i)) for i in range(2)]
    outs.keyed = {"k": _write("keyed.txt", "keyed %d" % args.n)}
    os.makedirs(outs.dir)
    with open(os.path.join(outs.dir, "inner.txt"), "w") as handle:
        handle.write("inner %d" % args.n)

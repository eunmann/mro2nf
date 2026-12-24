import os

import martian


def main(args, outs):
    path = martian.make_path("d")
    if isinstance(path, bytes):
        path = path.decode("utf-8")
    os.makedirs(path)
    with open(os.path.join(path, "x.txt"), "w") as handle:
        handle.write("x")
    os.symlink("self", os.path.join(path, "self"))
    os.symlink("x.txt/z", os.path.join(path, "thru"))
    os.symlink(".", os.path.join(path, "latest"))
    outs.d = path

import os


def main(args, outs):
    with open(outs.f, "w") as handle:
        handle.write("made")
    os.mkdir(outs.d)
    with open(os.path.join(outs.d, "inner.txt"), "w") as handle:
        handle.write("inner")

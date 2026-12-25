import martian


def main(args, outs):
    outs.fs = [martian.make_path("f%d.bin" % i) for i in range(2)]
    for i, path in enumerate(outs.fs):
        with open(path, "w") as f:
            f.write("d" * (i + 1))

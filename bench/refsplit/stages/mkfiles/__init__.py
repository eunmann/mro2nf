import martian


# The marker stages/mkfile writes too.
BENCH_PROBE = "MRE_BENCH_REFSPLIT_PROBE"


def main(args, outs):
    outs.fs = []
    for i in range(args.n):
        path = martian.make_path("f%05d.txt" % i)
        if isinstance(path, bytes):
            path = path.decode("utf-8")
        with open(path, "w") as handle:
            handle.write("%s i=%05d\n" % (BENCH_PROBE, i))
        outs.fs.append(path)

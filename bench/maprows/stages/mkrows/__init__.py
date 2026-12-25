import martian


# BENCH_PROBE is a recognizable marker the benchmark harness greps for to locate
# every on-disk materialization / staging of these files across the run's work dir.
BENCH_PROBE = "MRE_BENCH_MAPROWS_PROBE"


def main(args, outs):
    n = int(args.n)
    outs.fss = []
    for i in range(n):
        row = []
        for j in range(n):
            path = martian.make_path("part_%d_%d.txt" % (i, j))
            if isinstance(path, bytes):
                path = path.decode("utf-8")
            with open(path, "w") as handle:
                handle.write(BENCH_PROBE + "\n")
                handle.write("z" * 65536)
            row.append(path)
        outs.fss.append(row)

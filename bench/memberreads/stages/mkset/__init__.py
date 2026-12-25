import martian


# BENCH_PROBE is a recognizable marker the benchmark harness greps for to locate
# every on-disk materialization / staging of these files across the run's work dir.
BENCH_PROBE = "MRE_BENCH_MEMBERREADS_PROBE"


def write(name):
    path = martian.make_path(name)
    if isinstance(path, bytes):
        path = path.decode("utf-8")
    with open(path, "w") as handle:
        handle.write(BENCH_PROBE + "\n")
        handle.write("z" * 65536)
    return path


def main(args, outs):
    n = int(args.n)
    outs.set = {
        "summary": write("summary.txt"),
        "parts": [write("part_%d.txt" % i) for i in range(n)],
        "lanes": [
            {
                "reads": write("reads_%d.txt" % i),
                "index": write("index_%d.txt" % i),
                "name": "lane %d" % i,
            }
            for i in range(n)
        ],
        "label": "set",
    }

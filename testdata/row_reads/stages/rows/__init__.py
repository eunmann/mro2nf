import martian


def mk(name):
    path = martian.make_path(name + ".txt")
    if isinstance(path, bytes):
        path = path.decode("utf-8")
    with open(path, "w") as handle:
        handle.write(name)
    return path


def row(name, n):
    return [mk("%s_%d" % (name, i)) for i in range(n)]


def main(args, outs):
    outs.fss = [row("f0", 2), [], None, row("f3", 3)]
    outs.gss = [row("g0", 1), row("g1", 1), None]
    outs.keyed = {"b": row("kb", 2), "a c": row("ka", 1), "none": None, "empty": []}
    outs.other = {"b": row("ob", 1), "empty": row("oe", 1)}
    outs.maps = [{"y": mk("m0_y"), "x": mk("m0_x")}, {}, None, {"z.1": mk("m3_z")}]
    outs.recs = [[{"f": mk("r0_0"), "n": 1}, {"f": mk("r0_1"), "n": 2}], [], [{"f": mk("r2_0"), "n": 3}]]
    outs.named = [{"name": "p", "fs": row("p", 2)}, {"name": "q", "fs": None}, {"name": "r", "fs": row("r", 1)}]
    outs.deep = [[row("d00", 1), row("d01", 2)], [], None, [[], None, row("d32", 1)]]
    outs.under = [[row("u00", 2), None], [row("u10", 1)], None, [[]]]
    outs.off = [False, True, False, True]

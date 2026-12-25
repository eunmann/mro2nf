import os

PARAMS = ("ref", "again", "list", "pair", "named", "dir", "own", "passed", "inner", "passed_dir", "passed_reads")
ARGS = ("f", "d", "reads")
OUTS = ("ref_out", "passed_out", "reads_out", "wrote")


def write(name, text):
    path = os.path.join(os.getcwd(), name)
    with open(path, "w") as handle:
        handle.write(text)
    return path


def split(args):
    shared = write("shared.txt", "shared")
    pair = write("pair.txt", "pair")
    shared_dir = os.path.join(os.getcwd(), "shared_dir")
    os.mkdir(shared_dir)
    write(os.path.join("shared_dir", "x.txt"), "x")

    chunks = []
    for i in range(5):
        # Every chunk's own file has the one basename.
        own_dir = os.path.join(os.getcwd(), "own_%d" % i)
        os.mkdir(own_dir)
        chunk = {
            "i": i,
            "ref": None,
            "again": None,
            "list": None,
            "pair": None,
            "named": None,
            "dir": None,
            "own": write(os.path.join("own_%d" % i, "own.txt"), "own %d" % i),
            "passed": args.f,
            "inner": os.path.join(args.d, "inner.txt"),
            "passed_dir": args.d,
            "passed_reads": args.reads,
        }
        # Chunk 0 names no file another chunk names but the split's inputs.
        if i == 1:
            chunk.update(ref=shared, again=shared, dir=shared_dir)
        elif i == 2:
            chunk.update(list=[shared, pair, shared])
        elif i == 3:
            chunk.update(pair={"a": shared, "b": pair}, dir=shared_dir)
        elif i == 4:
            chunk.update(ref=pair, named={"p": pair, "s": shared})
        chunks.append(chunk)
    return {"chunks": chunks, "join": {"__mem_gb": 1}}


def paths(record, names):
    """The (name, path) of each file record holds in names, in a fixed order."""
    found = []
    for name in names:
        value = getattr(record, name)
        if value is None:
            continue
        if isinstance(value, dict):
            found.extend((name + "." + key, value[key]) for key in sorted(value))
        elif isinstance(value, list):
            found.extend(("%s[%d]" % (name, i), item) for i, item in enumerate(value))
        elif hasattr(value, "a"):
            found.extend((name + "." + key, getattr(value, key)) for key in ("a", "b"))
        else:
            found.append((name, value))
    return found


def aliases(found):
    """Each file's name, the first name its path was found under, and what it holds."""
    first = {}
    seen = []
    for name, path in found:
        inner = path
        if os.path.isdir(path):
            inner = os.path.join(path, sorted(os.listdir(path))[0])
        with open(inner) as handle:
            text = handle.read()
        seen.append("%s=%s:%s" % (name, first.setdefault(path, name), text))
    return ", ".join(seen)


def main(args, outs):
    outs.seen = aliases(paths(args, ARGS + PARAMS))
    outs.ref_out = args.ref
    outs.passed_out = args.f
    outs.reads_out = args.passed_reads
    with open(outs.wrote, "w") as handle:
        handle.write("wrote %d" % args.i)


def join(args, outs, chunk_defs, chunk_outs):
    found = paths(args, ARGS)
    for i, chunk in enumerate(chunk_defs):
        found.extend(("def%d.%s" % (i, name), path) for name, path in paths(chunk, PARAMS))
    for i, chunk in enumerate(chunk_outs):
        found.extend(("out%d.%s" % (i, name), path) for name, path in paths(chunk, OUTS))
    outs.joined = aliases(found)
    outs.mains = [chunk.seen for chunk in chunk_outs]
    outs.merged = sum(os.path.getsize(path) for path in set(path for _, path in found) if os.path.isfile(path))
    outs.kept = chunk_defs[3].pair.a if hasattr(chunk_defs[3].pair, "a") else chunk_defs[3].pair["a"]
    outs.returned = [chunk.ref_out for chunk in chunk_outs] + [chunk.wrote for chunk in chunk_outs]

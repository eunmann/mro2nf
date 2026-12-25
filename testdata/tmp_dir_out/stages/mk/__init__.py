import os
import time


def _scratch(name):
    path = os.path.join(os.environ["TMPDIR"], name)
    with open(path, "w") as f:
        f.write(name)
    return path


def split(args):
    return {"chunks": [{"i": i} for i in range(2)], "join": {}}


def main(args, outs):
    outs.f = _scratch("chunk.txt")
    outs.chunk_seen = False


def join(args, outs, chunk_defs, chunk_outs):
    # mrp removes the chunks' tmp dirs while it starts the join.
    time.sleep(1)
    outs.f = _scratch("join.txt")
    outs.chunk_seen = any(os.path.exists(c.f) for c in chunk_outs)

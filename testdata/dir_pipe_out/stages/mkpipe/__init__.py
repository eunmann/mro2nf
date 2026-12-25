import os

import martian

__MRO__ = """
stage MKPIPE(
    out path d,
)
"""


def main(args, outs):
    path = martian.make_path("d")
    if isinstance(path, bytes):
        path = path.decode("utf-8")
    os.makedirs(path)
    os.mkfifo(os.path.join(path, "pipe"))
    outs.d = path

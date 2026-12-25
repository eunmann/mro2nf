import os
import tempfile


def main(args, outs):
    # Martian's TMPDIR is in the job's own dir, where a missing file is null.
    fd, outs.gone = tempfile.mkstemp(dir="/tmp")
    os.close(fd)
    os.unlink(outs.gone)

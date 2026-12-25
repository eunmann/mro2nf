import os


def read(v):
    if isinstance(v, dict):
        # A string that names a file is no file to a reader that takes it as
        # a string.
        return "{%s}" % ", ".join("%s=%s" % (k, os.path.basename(v[k]) if k == "token" else read(v[k])) for k in sorted(v))
    if isinstance(v, list):
        return "[%s]" % ", ".join(read(e) for e in v)
    if v is not None and os.path.isabs(str(v)):
        with open(v) as h:
            return h.read()
    return str(v)


def main(args, outs):
    names = ("n", "names", "one", "many", "named", "label", "rec", "narrow")
    outs.seen = "; ".join("%s: %s" % (k, read(getattr(args, k))) for k in names if hasattr(args, k))

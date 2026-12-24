def read(v):
    if isinstance(v, str):
        with open(v) as h:
            return h.read()
    if isinstance(v, list):
        return "[%s]" % ", ".join(read(e) for e in v)
    if isinstance(v, dict):
        return "{%s}" % ", ".join("%s=%s" % (k, read(v[k])) for k in sorted(v))
    return str(v)


def main(args, outs):
    read_as = {k: getattr(args, k, None) for k in ("x", "y", "z")}
    outs.s = ", ".join("%s=%s" % (k, read(v)) for k, v in sorted(read_as.items()) if v is not None)

def main(args, outs):
    read = []
    for name in ("x", "y", "z"):
        el = getattr(args, name, None) or {}
        for k in sorted(el):
            v = el[k]
            if k != "a":
                with open(v) as h:
                    v = h.read()
            read.append("%s.%s=%s" % (name, k, v))
    outs.s = ", ".join(read)

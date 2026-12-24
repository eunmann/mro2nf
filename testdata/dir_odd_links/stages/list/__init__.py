import os


def main(args, outs):
    found = []
    for top, dirs, files in os.walk(args.d):
        for name in dirs + files:
            path = os.path.join(top, name)
            rel = os.path.relpath(path, args.d)
            if os.path.islink(path):
                rel += " -> " + os.readlink(path)
            found.append(rel)
    outs.entries = ", ".join(sorted(found))

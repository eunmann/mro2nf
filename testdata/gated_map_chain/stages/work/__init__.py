import martian


def main(args, outs):
    outs.y = None if args.x is None else args.x * 10
    outs.note = martian.make_path("note.txt")
    with open(outs.note, "w") as f:
        f.write(str(args.x))

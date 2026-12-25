import martian


def main(args, outs):
    outs.y = args.x * 10
    outs.note = martian.make_path("note.txt")
    with open(outs.note, "w") as f:
        f.write(str(args.x))

import martian


def main(args, outs):
    outs.at = martian.make_path("made.txt")
    with open(outs.at, "w") as f:
        f.write("made")

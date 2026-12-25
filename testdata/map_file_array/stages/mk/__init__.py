import martian


def main(args, outs):
    lanes = {}
    for k in ["laneA", "laneB"]:
        paths = []
        for i in range(2):
            # Nextflow's file() refuses a path that ends in a blank.
            p = martian.make_path(k + str(i) + ".txt" + " " * i)
            if isinstance(p, bytes):
                p = p.decode("utf-8")
            with open(p, "w") as h:
                h.write(k + "-" + str(i))
            paths.append(p)
        lanes[k] = paths
    outs.lanes = lanes

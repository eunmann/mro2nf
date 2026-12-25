import os
import time

import martian


def main(args, outs):
    if args.fails and not os.environ.get("QC_PASS"):
        # Long enough for a run that waits only for MAKE to publish.
        time.sleep(8)
        martian.exit("QC failed")

    outs.size = os.path.getsize(args.b)

"""st0's stub, run with this directory's spec.json."""

import os

_STUB = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "st0", "__init__.py")

with open(_STUB) as _f:
    exec(compile(_f.read(), _STUB, "exec"))

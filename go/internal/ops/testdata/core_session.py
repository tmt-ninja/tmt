"""Run the neighboring fake Core once per API frame in one interpreter."""

import io
import json
import sys
from contextlib import redirect_stdout
from pathlib import Path

script = Path(__file__).with_name("core.py")
program = compile(script.read_bytes(), str(script), "exec")
sys.argv = [str(script), "api"]


def respond(line):
    # Only the fixed fixture is code. The request stays on stdin. Fresh globals
    # make every call reload and lock its model and repeat the SQLite probe.
    scope = {"__file__": str(script), "__name__": "__main__"}
    output = io.StringIO()
    try:
        sys.stdin = io.StringIO(line)
        with redirect_stdout(output):
            exec(program, scope)
    except SystemExit as failure:
        # A one-shot failure prints the structured Core error before exiting.
        if failure.code and "error" not in json.loads(output.getvalue()):
            raise
    finally:
        sys.stdin = sys.__stdin__
        if "guard" in scope:
            scope["guard"].close()
        scope.clear()
    response = output.getvalue()
    if response.count("\n") != 1 or not response.endswith("\n"):
        raise ValueError("expected exactly one Core response line")
    sys.stdout.write(response)
    sys.stdout.flush()


for request in sys.stdin:
    respond(request)

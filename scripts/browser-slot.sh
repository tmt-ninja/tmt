#!/bin/sh
# Runs one command in the host's browser slot (#8136), or with --heavy or --quick in a job place (#8666).
# Usage and exit codes: scripts/browser-slot.py.
exec python3 -I "$(dirname "$0")/browser-slot.py" "$@"

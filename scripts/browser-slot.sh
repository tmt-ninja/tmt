#!/bin/sh
# Runs one Playwright/Chromium command in the host's single browser slot (#8136).
# Usage and exit codes: scripts/browser-slot.py.
exec python3 -I "$(dirname "$0")/browser-slot.py" "$@"

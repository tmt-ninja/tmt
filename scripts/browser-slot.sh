#!/bin/sh
# Runs one Playwright/Chromium command in the host's single browser slot (#8136).
# Usage, rules and exit codes: scripts/browser-slot.py and
# .agents/skills/tmt-dev/references/browser-slot.md.
exec python3 -I "$(dirname "$0")/browser-slot.py" "$@"

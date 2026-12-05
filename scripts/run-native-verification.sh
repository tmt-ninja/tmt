#!/bin/sh
# Run the verifier for the selected native target. The caller supplies Bash on stdin.
set -eu
if [ "$#" -ne 1 ] || [ -z "$1" ]; then
  echo 'Usage: run-native-verification.sh <target> < verification.bash' >&2
  exit 2
fi
exec /bin/bash --noprofile --norc -euo pipefail

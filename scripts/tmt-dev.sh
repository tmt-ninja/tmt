#!/bin/sh
set -eu

repository=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd -P)
executable="$repository/go/bin/tmt"

if [ ! -f "$executable" ] || [ ! -x "$executable" ]; then
  printf '%s\n' \
    "Workspace TMT binary is missing or not executable: $executable" \
    'Build from this checkout first: sh go/scripts/build-cli.sh go/bin/tmt' \
    'The globally installed tmt will not be used.' >&2
  exit 127
fi

exec "$executable" "$@"

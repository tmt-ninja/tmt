#!/bin/sh
# Fails when a TypeScript selection row in the workflow is listed more often
# than declared. The declaration file holds "<count><TAB><row>" lines for the
# titles that really name several cases; every other row must appear once.
# Called by go.yml (test job, check step).
set -eu
workflow=$1
declared=$2
# Both sides are sorted as whole "<count><TAB><row>" lines in the C locale,
# so two declared repeats with different counts compare equal.
actual=$(grep -E '^ +\("test/' "$workflow" | sed 's/^ *//; s/,$//' | LC_ALL=C sort | uniq -c |
  awk '$1 > 1 { count = $1; sub(/^ *[0-9]+ /, ""); printf "%s\t%s\n", count, $0 }' | LC_ALL=C sort)
expected=$(grep -v -E '^[[:space:]]*(#|$)' "$declared" | LC_ALL=C sort || true)
if [ "$actual" != "$expected" ]; then
  echo "TypeScript selection rows listed more than once differ from $declared"
  echo "found:"; printf '%s\n' "$actual"
  echo "declared:"; printf '%s\n' "$expected"
  exit 1
fi

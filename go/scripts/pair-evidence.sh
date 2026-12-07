#!/bin/sh
# Runs the pairs named in a list once more with -v, so the rows they log are
# in the job log of a green run. List format: "<package> <TestName>" per line;
# blank lines and lines starting with # are ignored. Every name must match
# exactly one top-level test of its package, and that test must run and pass:
# a skipped pair logs nothing and fails this script. Called by go.yml
# (native-pairs) with TMT_GO_PARITY_NATIVE and GOFLAGS already exported.
set -eu
list=$1
rows=$(grep -v -E '^[[:space:]]*(#|$)' "$list" || true)
test -n "$rows" || { echo "pair evidence: $list names no test"; exit 1; }
dup=$(printf '%s\n' "$rows" | sort | uniq -d)
test -z "$dup" || { echo "pair evidence: listed twice:"; echo "$dup"; exit 1; }
out=$(mktemp)
trap 'rm -f "$out"' EXIT
for package in $(printf '%s\n' "$rows" | awk '{print $1}' | sort -u); do
  names=$(printf '%s\n' "$rows" | awk -v p="$package" '$1 == p {print $2}')
  want=$(printf '%s\n' "$names" | grep -c .)
  pattern="^($(printf '%s\n' "$names" | paste -sd '|' -))\$"
  listed=$(go test -tags nativecompat -list "$pattern" "$package" | grep -c '^Test' || true)
  [ "$listed" = "$want" ] || { echo "pair evidence: $package matches $listed of $want listed tests"; exit 1; }
  status=0
  env -u TMUX -u TMUX_PANE go test -tags nativecompat -p 1 -count=1 -timeout 10m -v -run "$pattern" "$package" > "$out" 2>&1 || status=$?
  cat "$out"
  [ "$status" = 0 ] || exit "$status"
  for name in $names; do
    grep -q "^--- PASS: $name " "$out" || { echo "pair evidence: $name did not run and pass in $package"; exit 1; }
  done
done

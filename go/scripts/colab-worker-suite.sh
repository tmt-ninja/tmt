#!/bin/sh
# Runs the owner-line suite and its cut test (#9453) against the hosted service
# on the local Worker runtime. A case that was skipped or is missing fails it.
# Usage: WORKERD=/path/to/workerd go/scripts/colab-worker-suite.sh
set -eu
cd "$(dirname -- "$0")/.."
[ -x "${WORKERD:-}" ] || {
  echo 'colab-worker-suite: WORKERD must name the workerd program.' >&2
  exit 1
}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
sh ../extensions/tmt-colab/worker/build.sh "$work/bundle"
status=0
TMT_COLAB_WORKER="$work/bundle" env -u TMUX -u TMUX_PANE \
  go test -count=1 -v -timeout 8m -tags nativecompat,colabshare \
  -run '^(TestOwnerLine|TestAPageGoesAndComesHomeThroughACutAtEachStep)$/Hosted' \
  ./internal/adapters/colab/serve > "$work/log" 2>&1 || status=$?
cat "$work/log"
[ "$status" = 0 ] || exit "$status"
if grep -q -- '--- SKIP' "$work/log"; then
  echo 'colab-worker-suite: a case was skipped.' >&2
  exit 1
fi
for name in TestOwnerLine/Hosted/Freeze \
  TestAPageGoesAndComesHomeThroughACutAtEachStep/Hosted/the-answer-does-not-arrive; do
  grep -q -- "--- PASS: $name " "$work/log" || {
    echo "colab-worker-suite: $name did not run." >&2
    exit 1
  }
done

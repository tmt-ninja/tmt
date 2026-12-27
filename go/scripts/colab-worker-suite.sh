#!/bin/sh
# Runs the owner-line suite and its cut tests (#9453) against the hosted service
# on the local Worker runtime, then the Worker's own checks: smoke.mjs,
# comments.mjs and sign-in.mjs. A case that was skipped or is missing fails it.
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
# No edit may read more the more earlier versions a page has.
node ../extensions/tmt-colab/qa/worker/rows.mjs "$work/bundle"
status=0
TMT_COLAB_WORKER="$work/bundle" env -u TMUX -u TMUX_PANE \
  go test -count=1 -v -timeout 8m -tags nativecompat,colabshare \
  -run '^(TestOwnerLine|TestAPageGoesAndComesHomeThroughACutAtEachStep|TestAPageOfAnotherComputerComesHomeAsANewOne|TestOnlyPagesOfAnotherComputerComeHomeAsNewOnes|TestAStartThatFailsAgainKeepsThePageOnTheList|TestAPageThatWasStillBeingSharedComesHomeWithItsChanges|TestAPageThatArrivesLateIsNotDeletedUnread|TestAPageGoesAndComesHomeThoughTheComputerGoesDown|TestAPageComesHomeAfterTheDayWasUsedUp)$/Hosted' \
  ./internal/adapters/colab/serve > "$work/log" 2>&1 || status=$?
cat "$work/log"
[ "$status" = 0 ] || exit "$status"
if grep -q -- '--- SKIP' "$work/log"; then
  echo 'colab-worker-suite: a case was skipped.' >&2
  exit 1
fi
for name in TestOwnerLine/Hosted/Freeze \
  TestAPageGoesAndComesHomeThroughACutAtEachStep/Hosted/the-answer-does-not-arrive \
  TestAPageOfAnotherComputerComesHomeAsANewOne/Hosted/the-answer-does-not-arrive \
  TestOnlyPagesOfAnotherComputerComeHomeAsNewOnes/Hosted \
  TestAStartThatFailsAgainKeepsThePageOnTheList/Hosted/cancelled \
  TestAPageThatWasStillBeingSharedComesHomeWithItsChanges/Hosted/retry \
  TestAPageThatWasStillBeingSharedComesHomeWithItsChanges/Hosted/stop \
  TestAPageThatArrivesLateIsNotDeletedUnread/Hosted/frozen=true \
  TestAPageGoesAndComesHomeThoughTheComputerGoesDown/Hosted/after-a-commit-before-the-list-of-shares-is-written \
  TestAPageComesHomeAfterTheDayWasUsedUp/Hosted; do
  grep -q -- "--- PASS: $name " "$work/log" || {
    echo "colab-worker-suite: $name did not run." >&2
    exit 1
  }
done

# A check that ends well without its last case did not run.
own() {
  status=0
  node "../extensions/tmt-colab/qa/worker/$1" "$work/bundle" > "$work/log" 2>&1 || status=$?
  cat "$work/log"
  [ "$status" = 0 ] || exit "$status"
}
says() {
  grep -q -- "$1" "$work/log" || {
    echo "colab-worker-suite: missing: $1" >&2
    exit 1
  }
}
own smoke.mjs
says '^Hosted sharing smoke passed$'
own comments.mjs
says '^comments of what the page shows: ok$'
own sign-in.mjs
for name in 'all who come at a cold start wait for the same keys' \
  'closing stays closed, however late an earlier opening comes' \
  'a person closes everything without the Mac, and only the Mac opens it'; do
  says "$name"
done
if grep -Eq '^(ℹ|#) (skipped|cancelled|todo) [1-9]' "$work/log"; then
  echo 'colab-worker-suite: a check of sign-in.mjs was skipped.' >&2
  exit 1
fi

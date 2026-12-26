#!/bin/sh
# Runs the current pushed head's affected tests on hosted runners and prints one
# short result (#8724). It never replaces PR CI or the merge group.
# It waits for the run, up to 45 minutes: a seat starts it as a background task.
#
# usage: hosted-test.sh [./go/package... | test/tooling/file.test.ts...]
# Exit codes: 0 passed; 1 tests failed; 2 usage or invalid input; 3 refused
# (dirty, detached or unpushed head); 4 cancelled or replaced by a newer call;
# 5 no verdict (infrastructure, head mismatch, or a package past go test's limit); 6 nothing to run;
# 75 runners are busy, not dispatched. Only 0 and 1 are test results.
exec node "$(dirname "$0")/../typescript/scripts/hosted-test.mjs" dispatch "$@"

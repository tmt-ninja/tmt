package core

import "testing"

func TestPollingMatcher(t *testing.T) {
	r := DigestRule{Trigger: DigestRuleTrigger{Kind: "hook", Tool: "shell", Matcher: "polling"}}
	if !r.Normalize() || *r.Enabled {
		t.Fatal("polling must default off")
	}
	for _, mutate := range []func(*DigestRule){
		func(v *DigestRule) { v.Mode = "enforce" },
		func(v *DigestRule) { v.Output.Action = "block" },
		func(v *DigestRule) { v.Trigger.Pattern = ".*" },
		func(v *DigestRule) { v.Trigger.Matcher = "unknown" },
		func(v *DigestRule) { v.Check = DigestRuleCheck{Kind: "script", Body: "true"} },
	} {
		v := r
		mutate(&v)
		if v.Normalize() {
			t.Fatal("accepted invalid polling configuration")
		}
	}
	for cmd, want := range map[string]bool{
		// Direct watches, alone or inside a chain.
		"gh run watch 123 --exit-status":       true,
		"gh pr checks 82 --watch --interval 5": true,
		"gh run watch 123\nexit":               true,
		"gh run watch 1 && echo done":          true,
		"cd /work/repo && gh run watch 1":      true,
		"cd /work/repo; gh run watch 1 >/dev/null 2>&1; gh api repos/o/r/actions/runs/1/jobs": true,
		"gh pr checks 7 --watch 2>&1 | tail -5":                                               true,
		"R=12\ngh run watch \"$R\" &> watch.log":                                              true,
		"GH_PAGER= gh run watch 1":                                                            true,
		"echo start && \\\n gh run watch 1":                                                   true,
		"for r in 1 2; do gh run watch $r; done":                                              true,
		// Loops that wait on a status.
		"while true; do gh run view 42 --json status; sleep 10; done":                              true,
		"while :; do\n gh pr checks 23\n sleep 5\ndone":                                            true,
		"while true; do s=$(gh run view 1 --json status); [ \"$s\" = x ] && break; sleep 30; done": true,
		"until [ \"$(gh pr view 1 --json state -q .state)\" = MERGED ]; do sleep 60; done":         true,
		"until gh pr checks 1 | grep -q pass; do sleep 30; done":                                   true,
		"cd repo && while ! gh run view 1 --exit-status; do sleep 20; done":                        true,
		// Sleep, then read.
		"sleep 900 && gh run list --limit 1":             true,
		"cd repo; sleep 15m; gh pr checks 3 | cut -f1,2": true,
		"sleep 60\nH=$(gh pr view 1 --json headRefOid)":  true,
		"gh pr checks 123; sleep 5; gh pr checks 123":    true,
		"gh run view 42; sleep 2; gh run view 42":        true,
		// One-shot reads and short pauses before a single check.
		"gh pr checks":                                false,
		"gh run view 42":                              false,
		"cd repo && gh pr view 1 --json state":        false,
		"gh pr checks 1; gh pr view 1":                false,
		"gh pr merge 1 --auto; sleep 5; gh pr view 1": false,
		"git push -q; sleep 20; gh run list -L 3":     false,
		"gh run view 42; sleep 2; gh run view 43":     false,
		"sleep $DELAY; gh pr view 1":                  false,
		"gh pr checks --watch=false":                  false,
		"gh pr checks -- --watch":                     false,
		"gh run watch --help":                         false,
		// A sleep that does other work.
		"sleep 900; ./report.sh":                        false,
		"npm start & sleep 90; curl -sf localhost:3000": false,
		"sleep 90 || gh pr view 1":                      false,
		"sleep 90; echo ready; gh pr view 1":            false,
		"sleep 90 & gh pr view 1":                       false,
		"sleep 600; gh run download 1":                  false,
		// Loops a person writes that do not wait on a status.
		"for pr in 1 2 3; do gh pr view $pr; sleep 1; done":         false,
		"for i in 1 2; do sleep 90; gh pr view $i; done":            false,
		"while read pr; do gh pr view \"$pr\"; sleep 1; done < prs": false,
		"until curl -sf localhost:3000; do sleep 1; done":           false,
		"until gh pr merge 1; do sleep 60; done":                    false,
		"while [ $i -lt 3 ]; do gh run view $i; i=$((i+1)); done":   false,
		"while true; do ./server; sleep 1; done":                    false,
		"while true; do gh pr checks; break; done":                  false,
		"while true; do echo gh run watch; done":                    false,
		// Background work holds nothing.
		"gh run watch &": false,
		"gh run watch 1 | tail -1 & echo started":        false,
		"cd repo && gh run watch 1 &":                    false,
		"nohup gh run watch 1 > log 2>&1 &":              false,
		"while true; do gh run view 1; sleep 60; done &": false,
		"{ gh run watch 1; } > log &":                    false,
		"sh scripts/ci-wake.sh 82":                       false,
		// Text that only describes a wait.
		"echo gh run watch":                                      false,
		"echo \"cd repo; gh run watch 1\"":                       false,
		"git commit -m 'sleep 90; gh pr view 1'":                 false,
		"cat <<EOF\ngh run watch\nEOF":                           false,
		"cat > run.sh <<-'EOF'\n\tsleep 90; gh pr view 1\n\tEOF": false,
		"ls # ; gh run watch 1":                                  false,
		"go test ./...":                                          false,
		// Shapes the tokenizer does not read are misses.
		"(gh run watch 1)":                   false,
		"f() { gh run watch 1; }":            false,
		"case x in y) gh run watch 1;; esac": false,
		"gh run watch 1; echo 'open":         false,
		"gh run watch 1; cat <<EOF\nno end":  false,
	} {
		if got := r.Matches(DigestRuleEvent{Kind: "hook", Tool: "shell", Command: cmd}); got != want {
			t.Errorf("%q got %t", cmd, got)
		}
	}
}

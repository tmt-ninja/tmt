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
		"gh pr checks 123; sleep 5; gh pr checks 123": true,
		"gh run view 42; sleep 2; gh run view 43":     false,
		"gh run view 42; sleep 2; gh run view 42":     true,
		"gh run watch 123 --exit-status":              true, "gh pr checks 82 --watch --interval 5": true,
		"while true; do gh run view 42 --json status; sleep 10; done": true,
		"while :; do\n gh pr checks 23\n sleep 5\ndone":               true,
		"gh pr checks": false, "gh run view 42": false, "gh pr checks --watch=false": false,
		"gh pr checks -- --watch": false, "echo gh run watch": false,
		"cat <<EOF\ngh run watch\nEOF": false, "gh run watch &": false, "gh run watch 123\nexit": false,
		"sh scripts/ci-wake.sh 82": false, "go test ./...": false, "while true; do echo gh run watch; done": false,
		"while true; do gh pr checks; break; done": false, "gh run watch 1 && echo done": false,
	} {
		if got := r.Matches(DigestRuleEvent{Kind: "hook", Tool: "shell", Command: cmd}); got != want {
			t.Errorf("%q got %t", cmd, got)
		}
	}
}

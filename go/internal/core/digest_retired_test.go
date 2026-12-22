package core

import "testing"

func TestRetiredShellMatcherNeverMatches(t *testing.T) {
	enabled := true
	r := DigestRule{Enabled: &enabled, Mode: "observe", Trigger: DigestRuleTrigger{Kind: "hook", Tool: "shell", Matcher: "polling"}}
	for _, command := range []string{"", "gh run watch 1", "ls"} {
		if r.Matches(DigestRuleEvent{Kind: "hook", Tool: "shell", Command: command}) {
			t.Fatalf("retired rule matched %q", command)
		}
	}
	if !r.Retired() || r.Normalize() {
		t.Fatal("retired matcher was accepted as a definition")
	}
}

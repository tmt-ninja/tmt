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

func TestRulesNoLongerRunChecks(t *testing.T) {
	timer := DigestRuleTrigger{Kind: "timer", Cron: "* * * * *"}
	for want, r := range map[string]DigestRule{
		"":         {Mode: "enforce", Trigger: timer, Check: DigestRuleCheck{Kind: "none"}},
		"observe":  {Mode: "observe", Trigger: timer, Check: DigestRuleCheck{Kind: "none"}},
		"inactive": {Mode: "enforce", Trigger: timer, Check: DigestRuleCheck{Kind: "script", Body: "check"}},
	} {
		if got := r.Withheld(); got != want {
			t.Errorf("withheld = %q, want %q", got, want)
		}
	}
	for _, check := range []DigestRuleCheck{{Kind: "script", Body: "check"}, {Kind: "nl", Body: "Changed?", Model: "m"}, {Kind: "natural-language", Body: "Changed?", Model: "m"}} {
		r := DigestRule{Mode: "enforce", Trigger: timer, Check: check, Output: DigestRuleOutput{Prompt: "Go."}}
		if !r.Retired() || r.Matches(DigestRuleEvent{Kind: "timer"}) || r.Normalize() {
			t.Errorf("%s: a removed check kind was accepted or matched", check.Kind)
		}
	}
	plain := DigestRule{Trigger: timer, Output: DigestRuleOutput{Prompt: "Go."}}
	if !plain.Normalize() || plain.Check.Kind != "none" || !*plain.Enabled || plain.Retired() {
		t.Errorf("a rule without a check = %+v", plain)
	}
}

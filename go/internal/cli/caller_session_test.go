package cli

import (
	"strings"
	"testing"
	"time"
)

// TestCallerSessionSchedulingMatchesNative pins native main.rs:185-197
// learn_session eligibility, CallerEnvironment::pane_locators for tmux and
// caller_session_command.rs at_deadline.
func TestCallerSessionSchedulingMatchesNative(t *testing.T) {
	for args, want := range map[string]bool{
		"config show --json": true,
		"talk Peer hi":       true,
		"whoami":             true,
		"__hook claude":      false,
		"__flush 1":          false,
		"mcp --identity A":   false,
		"providers show":     false,
		"discover":           false,
		"workspace ls":       false,
		"add %1 Peer":        true,
	} {
		inv, failure := parse(strings.Fields(args))
		if failure != nil {
			t.Fatalf("parse %q: %+v", args, failure)
		}
		if got := callerSessionEligible(inv); got != want {
			t.Errorf("callerSessionEligible(%q) = %v, want %v", args, got, want)
		}
	}
	env := func(values map[string]string) func(string) (string, bool) {
		return func(key string) (string, bool) { value, ok := values[key]; return value, ok }
	}
	locators := callerSessionLocators(env(map[string]string{"TMUX": "/tmp/s,1,0", "TMUX_PANE": "%3"}))
	if len(locators) != 1 || locators[0].Host != "tmux" || locators[0].Pane != "%3" || locators[0].Socket == nil || *locators[0].Socket != "/tmp/s" {
		t.Fatalf("tmux locators = %+v", locators)
	}
	if locators := callerSessionLocators(env(map[string]string{"TMUX_PANE": "%3"})); len(locators) != 1 || locators[0].Socket != nil {
		t.Fatalf("no TMUX = %+v", locators)
	}
	for _, values := range []map[string]string{{"TMUX": "bad", "TMUX_PANE": "%3"}, {"TMUX_PANE": "3"}, {}} {
		if locators := callerSessionLocators(env(values)); len(locators) != 0 {
			t.Errorf("%v = %+v", values, locators)
		}
	}
	past := time.Now().Add(-time.Millisecond)
	future := time.Now().Add(time.Hour)
	for layer, want := range map[string]string{"native-admission": "budget", "main-provider": "budget", "storage": "budget",
		"stale-commit": "budget", "binding": "binding", "replacement": "replacement"} {
		if got := callerSessionAtDeadline(layer, past); got != want {
			t.Errorf("at deadline %q = %q, want %q", layer, got, want)
		}
		if got := callerSessionAtDeadline(layer, future); got != layer {
			t.Errorf("before deadline %q = %q", layer, got)
		}
	}
}

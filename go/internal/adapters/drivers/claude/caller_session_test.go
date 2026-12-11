package claude

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Native drivers/claude/caller_session.rs
// recorded_claude_env_shape_and_changes_are_fail_closed.
func TestClaudeCallerSessionMarkerIsFailClosed(t *testing.T) {
	const session = "50fec1a2-581c-4adc-924d-15c31cef4da4"
	env := func(values map[string]string) func(string) (string, bool) {
		return func(name string) (string, bool) { value, ok := values[name]; return value, ok }
	}
	marker := CallerSessionMarker(env(map[string]string{"CLAUDE_CODE_SESSION_ID": session, "CLAUDE_PID": "12345"}))
	if marker.State != core.CallerSessionValid || marker.Session.Session != session ||
		marker.Session.RuntimePID == nil || *marker.Session.RuntimePID != 12345 {
		t.Fatalf("recorded shape = %+v", marker)
	}
	for _, pid := range []string{"0", "-1", "abc", "4294967296", ""} {
		if marker := CallerSessionMarker(env(map[string]string{"CLAUDE_CODE_SESSION_ID": session, "CLAUDE_PID": pid})); marker.State != core.CallerSessionInvalid {
			t.Fatalf("pid %q = %+v", pid, marker)
		}
	}
	for _, changed := range []string{"agent-123", "50FEC1A2-581C-4ADC-924D-15C31CEF4DA4", ""} {
		if marker := CallerSessionMarker(env(map[string]string{"CLAUDE_CODE_SESSION_ID": changed, "CLAUDE_PID": "12345"})); marker.State != core.CallerSessionInvalid {
			t.Fatalf("session %q = %+v", changed, marker)
		}
	}
	if marker := CallerSessionMarker(env(map[string]string{"CLAUDE_CODE_SESSION_ID": session})); marker.State != core.CallerSessionInvalid {
		t.Fatalf("missing pid = %+v", marker)
	}
	if marker := CallerSessionMarker(env(nil)); marker.State != core.CallerSessionAbsent {
		t.Fatalf("no marker = %+v", marker)
	}
}

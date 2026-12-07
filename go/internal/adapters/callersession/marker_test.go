package callersession

import "testing"

// TestSelectMarkerMatchesNativeCoordinates pins native caller markers
// (claude/caller_session.rs recorded_claude_env_shape_and_changes_are_fail_closed,
// pi coordinates_reject_empty_dot_and_path_separators) and select_markers:
// a valid marker is a candidate, a present but invalid one or two valid ones
// refuse with the environment layer, and none is no candidate.
func TestSelectMarkerMatchesNativeCoordinates(t *testing.T) {
	const session = "50fec1a2-581c-4adc-924d-15c31cef4da4"
	env := func(pairs ...string) func(string) (string, bool) {
		values := map[string]string{}
		for i := 0; i < len(pairs); i += 2 {
			values[pairs[i]] = pairs[i+1]
		}
		return func(key string) (string, bool) { value, ok := values[key]; return value, ok }
	}
	marker, refusal := SelectMarker(env("CLAUDE_CODE_SESSION_ID", session, "CLAUDE_PID", "12345"))
	if refusal != "" || marker == nil || marker.Harness != "claude" || marker.Coordinates.Session != session ||
		marker.Coordinates.RuntimePID == nil || *marker.Coordinates.RuntimePID != 12345 {
		t.Fatalf("claude marker = %+v %q", marker, refusal)
	}
	for _, pid := range []string{"0", "-1", "abc", "4294967296", "++1"} {
		if _, refusal := SelectMarker(env("CLAUDE_CODE_SESSION_ID", session, "CLAUDE_PID", pid)); refusal != "environment (invalid claude marker)" {
			t.Errorf("CLAUDE_PID %q: refusal %q", pid, refusal)
		}
	}
	for _, bad := range []string{"agent-123", "50FEC1A2-581C-4ADC-924D-15C31CEF4DA4"} {
		if _, refusal := SelectMarker(env("CLAUDE_CODE_SESSION_ID", bad, "CLAUDE_PID", "1")); refusal == "" {
			t.Errorf("claude session %q accepted", bad)
		}
	}
	for _, pid := range []string{"012", "+7"} {
		if marker, refusal := SelectMarker(env("CLAUDE_CODE_SESSION_ID", session, "CLAUDE_PID", pid)); refusal != "" || marker == nil {
			t.Errorf("CLAUDE_PID %q (a Rust u32): %q", pid, refusal)
		}
	}
	if _, refusal := SelectMarker(env("CLAUDE_PID", "1")); refusal != "environment (invalid claude marker)" {
		t.Errorf("CLAUDE_PID alone: %q", refusal)
	}
	if marker, refusal := SelectMarker(env("CODEX_THREAD_ID", session)); refusal != "" || marker.Harness != "codex" || marker.Coordinates.RuntimePID != nil {
		t.Errorf("codex marker = %+v %q", marker, refusal)
	}
	for _, bad := range []string{"", "   ", ".", "..", "a/b", `a\b`} {
		if _, refusal := SelectMarker(env("PI_SESSION_ID", bad)); refusal != "environment (invalid pi marker)" {
			t.Errorf("pi %q: %q", bad, refusal)
		}
	}
	if _, refusal := SelectMarker(env("CODEX_THREAD_ID", session, "PI_SESSION_ID", "p")); refusal != "environment (conflicting caller sessions)" {
		t.Errorf("conflict: %q", refusal)
	}
	if marker, refusal := SelectMarker(env()); marker != nil || refusal != "" {
		t.Errorf("empty environment = %+v %q", marker, refusal)
	}
}

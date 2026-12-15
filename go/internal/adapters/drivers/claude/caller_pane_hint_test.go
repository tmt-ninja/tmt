package claude

import "testing"

// Frozen from tmt-adapters/src/drivers/claude.rs at 7bb31fbfa9.
func TestMissingCallerPaneHintIsNativeSentenceSelectedByPresence(t *testing.T) {
	const native = "This command may run inside a Claude background session that cannot be tied to a pane. Stop it (`claude agents --json` lists its id and sessionId; then `claude stop <id>`) and resume it in that pane: `tmt run <name> claude --resume <sessionId>`."
	if native != missingCallerPaneHint {
		t.Fatalf("caller hint %q, want %q", missingCallerPaneHint, native)
	}
	for name, tc := range map[string]struct {
		value   string
		present bool
		want    bool
	}{
		"unset":         {"", false, false},
		"set and empty": {"", true, true},
		"set":           {"/tmp/job", true, true},
	} {
		asked := ""
		hint, ok := MissingCallerPaneHint(func(key string) (string, bool) {
			asked = key
			return tc.value, tc.present
		})
		if ok != tc.want || asked != "CLAUDE_JOB_DIR" || ok && hint != missingCallerPaneHint || !ok && hint != "" {
			t.Errorf("%s: hint %q, %v after asking for %q", name, hint, ok, asked)
		}
	}
	if hint, ok := MissingCallerPaneHint(nil); ok || hint != "" {
		t.Errorf("no lookup: %q, %v", hint, ok)
	}
}

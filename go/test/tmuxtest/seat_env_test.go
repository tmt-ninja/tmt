package tmuxtest

import (
	"slices"
	"testing"
)

func TestEnvDropsOnlyHostInheritedSeatVariables(t *testing.T) {
	saved := hostSeat
	t.Cleanup(func() { hostSeat = saved })
	hostSeat = map[string]string{"TMT_LAUNCH_OBSERVATION": "/host/seat", "CLAUDE_PID": "42", "TMT_HOME": "/host/root"}
	t.Setenv("TMT_LAUNCH_OBSERVATION", "/host/seat")
	t.Setenv("CLAUDE_PID", "42")
	t.Setenv("TMT_HOME", "/private/root")
	t.Setenv("CODEX_HOME", "/private/codex")
	t.Setenv("TMT_GO_PARITY_NATIVE", "/native/tmt")

	env := Env()
	for _, dropped := range []string{"TMT_LAUNCH_OBSERVATION=/host/seat", "CLAUDE_PID=42"} {
		if slices.Contains(env, dropped) {
			t.Fatalf("Env kept host seat variable %s", dropped)
		}
	}
	for _, kept := range []string{"TMT_HOME=/private/root", "CODEX_HOME=/private/codex", "TMT_GO_PARITY_NATIVE=/native/tmt"} {
		if !slices.Contains(env, kept) {
			t.Fatalf("Env dropped test-set variable %s", kept)
		}
	}
}

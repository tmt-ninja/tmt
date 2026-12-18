//go:build darwin || linux

package codex

import (
	"path/filepath"
	"testing"
)

// A caller's -c hooks table keeps its event and key order, and Core's
// observers follow it in native's insertion order. The expected bytes are the
// native binary's override for the same launch (TestFreshManagedCodexArgvMatchesNative
// pairs the whole argv against native).
func TestCallerHookTablesKeepSourceOrder(t *testing.T) {
	dir := t.TempDir()
	const caller = `hooks={Stop=[{hooks=[{type="command",timeout=7,command="/caller/stop"}]}],` +
		`PreToolUse=[{matcher="Bash",hooks=[{type="command",command="/caller/pre"}]}]}`
	got, err := launchHookOverride([]string{"--no-daemon", "-c", caller, "/script"}, "/l/tmt",
		providerPaths{home: filepath.Join(dir, "codex"), cwd: dir, system: filepath.Join(dir, "etc")}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	observer := func(args string) string {
		return `{"hooks"=[{"type"="command","command"="'/l/tmt' ` + args + `","timeout"=3}]}`
	}
	want := `hooks={"Stop"=[{"hooks"=[{"type"="command","timeout"=7,"command"="/caller/stop"}]},` +
		observer("__hook codex --activity-only") + `,` + observer("__digest-hook codex --discover-launch") +
		`],"PreToolUse"=[{"matcher"="Bash","hooks"=[{"type"="command","command"="/caller/pre"}]}],"SessionStart"=[` +
		observer("__hook codex") + `],"SessionEnd"=[` + observer("__hook codex") + `],"UserPromptSubmit"=[` +
		observer("__hook codex") + `],"Interrupt"=[` + observer("__hook codex") + `]}`
	if got != want {
		t.Fatalf("override:\n%s\nwant native:\n%s", got, want)
	}
}

package codex

import (
	"testing"
	"time"
)

// Native launch_process.rs ProbeEvidence::refuse: the opt-in diagnostic
// names the step and the classified evidence, never raw arguments.
func TestNpmForegroundRefusalNamesStepAndEvidenceOnly(t *testing.T) {
	refusal := &NpmForegroundRefusal{Step: "interpreter_argv_mismatch", Comm: "env", Exe: "env", Argv: "other", Remaining: 1500 * time.Millisecond}
	const want = "Codex npm foreground refused: step=interpreter_argv_mismatch, comm=env, exe=env, argv=other, remaining_ms=1500"
	if got := refusal.Error(); got != want {
		t.Fatalf("refusal = %q", got)
	}
	if got := (&NpmForegroundRefusal{Step: "deadline", Comm: "unread", Exe: "unread", Argv: "unread", Remaining: -time.Second}).Error(); got !=
		"Codex npm foreground refused: step=deadline, comm=unread, exe=unread, argv=unread, remaining_ms=0" {
		t.Fatalf("expired refusal = %q", got)
	}
	if isNode("codex.js") || !isNode("/usr/local/bin/node") || !isNode("node-MainThread") {
		t.Fatal("node comm classification")
	}
}

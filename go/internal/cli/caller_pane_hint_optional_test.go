package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Native identity_context::optional (identity_context.rs :102-142) prints
// the Claude background hint whenever an optional caller has no pane, at
// every command that selects one: room dispatch (room_command/dispatch.rs
// :111) and an orchestration job's send (orch_command/jobs.rs :188-192),
// which share one sender selection here, and resume (resume_command.rs :98).
func TestOptionalCallersHintForClaudeBackgroundWithoutPane(t *testing.T) {
	for _, tc := range []struct {
		name    string
		present bool
	}{{"no background session", false}, {"a background session", true}} {
		t.Run(tc.name, func(t *testing.T) {
			build := func(stderr *bytes.Buffer) application {
				return application{requestDiagnostics: stderr, caller: callerSelector{lookup: func(name string) (string, bool) {
					return "", name == "CLAUDE_JOB_DIR" && tc.present
				}}}
			}
			var room, resume bytes.Buffer
			if originator, failure := build(&room).roomDispatchSender(t.Context(), nil, invocation{}); failure != nil ||
				originator.Kind != core.OriginatorUnknown {
				t.Fatalf("room sender = %+v, %+v", originator, failure)
			}
			if selection, failure := build(&resume).selectResumeIdentity(t.Context(), invocation{}); failure != nil ||
				selection.explicit != nil {
				t.Fatalf("resume selection = %+v, %+v", selection, failure)
			}
			for route, stderr := range map[string]string{"room dispatch": room.String(), "resume": resume.String()} {
				if hinted := strings.HasPrefix(stderr, "hint: This command may run inside a Claude background session"); hinted != tc.present ||
					!tc.present && stderr != "" {
					t.Fatalf("%s stderr = %q, want hinted=%t", route, stderr, tc.present)
				}
			}
		})
	}
}

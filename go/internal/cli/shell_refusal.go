package cli

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// behindShell says why nothing was typed into the terminal of a member, or of a
// pane without one, and what a person can do there.
func behindShell(ctx context.Context, name string, binding *core.Binding) (code, reason, step string) {
	reason = "a shell is in front in the terminal of " + name + " and would run the text as commands"
	if binding != nil {
		session := binding.Session
		ended := session.RuntimeState == "ended"
		if session.Runtime != nil {
			expected := runtime.Incarnation{PID: int(session.Runtime.PID), Start: session.Runtime.StartIdentity}
			seen, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, expected.PID)
			ended = err == nil && seen.Match(expected) == runtime.Gone
		}
		if ended {
			return "MEMBER_ENDED", "The agent has ended: " + reason, "Run " + flavor.Binary + " resume " + core.CommandWord(name) + " in that terminal."
		}
	}
	return "RECIPIENT_NOT_AGENT", "No agent takes the message: " + reason, "Start an agent in that terminal, or leave the shell that covers it."
}

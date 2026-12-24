//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// resumeSuspended answers a plain resume of a member whose agent a person
// suspended with Ctrl-Z. In a built-in terminal it goes on, where it is. In any
// other pane a shell owns the terminal, and only `fg` typed there helps; TMT
// types nothing, because it cannot know that the shell's input line is empty.
// handled is false for any other member, which the resume then starts as usual.
func (app application) resumeSuspended(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) (status int, handled bool) {
	for _, option := range []string{"new", "move", "driver", "model", "effort"} {
		if inv.has(option) {
			return 0, false
		}
	}
	entry := app.suspendedEntry(ctx, root, inv)
	if entry == nil {
		return 0, false
	}
	name, binding := entry.identity.Name, *entry.binding
	reach := newBindingCLI(app.store, app.caller.lookup).reachCommand(name, binding)
	if binding.Server.Host != "pty" {
		if caller, ok := focusCaller(app.caller.lookup); ok && caller.Socket == binding.Server.Socket && caller.PaneID == binding.PaneID {
			return app.refuseLaunch(stdout, stderr, bindingFailure("RUNTIME_CONFLICT",
				fmt.Sprintf("%s is paused in this pane. No new agent was launched. To let it go on, type here: fg", name), 5)), true
		}
		return 0, false
	}
	if err := pty.ResumeTerminal(ctx, root, *entry.identity, binding); err != nil {
		return app.refuseLaunch(stdout, stderr, suspendedFailure(string(name), binding)), true
	}
	if err := errors.Join(success(stdout, fmt.Sprintf("%s was paused; it goes on", name)),
		clistyle.WriteHint(stdout, outputTerminal(stdout), "go to it with: "+reach)); err != nil {
		return 1, true
	}
	return 0, true
}

// suspendedEntry is the member that this resume names, or whose pane it runs
// in, when its recorded agent is proven suspended.
func (app application) suspendedEntry(ctx context.Context, root home.Root, inv invocation) *bindingEntry {
	selection, failure := app.selectResumeIdentity(ctx, inv)
	if failure != nil || selection.explicit == nil && selection.claim == (callerClaim{}) {
		return nil
	}
	store := app.store
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return nil
		}
		defer opened.Close()
		store = opened
	}
	entry := bindingEntry{}
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if entry.identity, err = resolveResumeIdentity(tx, selection); err != nil || entry.identity == nil {
			return err
		}
		entry.binding, err = tx.Bindings().FindByIdentity(entry.identity.ID)
		return err
	}); err != nil || entry.identity == nil || entry.binding == nil {
		return nil
	}
	b := newBindingCLI(store, app.caller.lookup)
	failure = preflightResume(ctx, b.process, core.ResumeSnapshot{Identity: *entry.identity, PriorBinding: entry.binding})
	if failure == nil || failure.Reason != agentSuspended {
		return nil
	}
	return &entry
}

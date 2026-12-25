package host

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ErrPaneInUse says that a pane is gone, or holds more than an unused shell.
var ErrPaneInUse = errors.New("the pane is no longer an unused shell")

// RunInUnusedShell types one command line into a pane that this server had
// before, when nothing but a shell that nobody used is in it. The caller's own
// evidence is read by ready after that and right before the text. An outcome
// other than DeliveryNotStarted may have run the command.
func (r ExternalLayoutReader) RunInUnusedShell(ctx context.Context, socket, serverID, pane, command string, ready func(context.Context) bool) (ports.DeliveryOutcome, error) {
	if !r.driver.supports(driverprotocol.OpInput) || !r.driver.grammar.IsPaneID(pane) || serverID == "" {
		return ports.DeliveryNotStarted, ErrPaneInUse
	}
	shell, err := r.unusedShell(ctx, socket, serverID, pane)
	// Right after a restart of the server the shells still run their start files.
	// All of them are watched until then, as the members of the others come later
	// and what their shells read by themselves must have its time by then.
	if shell.PID != 0 && sys.ShellStarting(ctx, shell.PID) {
		terminals := r.panePIDs(ctx, socket)
		for sys.ShellStarting(ctx, shell.PID) {
			sys.NoteTerminalReads(ctx, terminals)
			select {
			case <-ctx.Done():
				return ports.DeliveryNotStarted, ctx.Err()
			case <-time.After(startingShellPoll):
			}
		}
		shell, err = r.unusedShell(ctx, socket, serverID, pane)
	}
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	if !ready(ctx) || !sys.TerminalUnused(ctx, shell.PID) {
		return ports.DeliveryNotStarted, ErrPaneInUse
	}
	// This command is meant for the shell. So the check before the text and before
	// its Enter is the reverse of a message's: this very shell has to be in front.
	return r.driver.inputStaged(ctx, socket, pane, command, inPlaceSubmitDelay, func() error {
		observed, err := (runtime.Observer{Process: r.driver.runner}).Observe(ctx, shell.PID)
		if err != nil || !observed.Incarnation.Same(shell) || !errors.Is(runtime.RefuseShell(ctx, uint64(shell.PID)), runtime.ErrShellInFront) {
			return ErrPaneInUse
		}
		return nil
	}, nil)
}

// inPlaceSubmitDelay lets a shell take the pasted line before its Enter.
const inPlaceSubmitDelay = 100 * time.Millisecond

const startingShellPoll = 100 * time.Millisecond

func (r ExternalLayoutReader) panePIDs(ctx context.Context, socket string) (pids []int) {
	if found, err := r.Read(ctx, socket); err == nil && found != nil {
		for _, pane := range found.Panes {
			pids = append(pids, int(pane.PID))
		}
	}
	return pids
}

// unusedShell answers the shell also with ErrPaneInUse, when there is a process.
func (r ExternalLayoutReader) unusedShell(ctx context.Context, socket, serverID, pane string) (runtime.Incarnation, error) {
	none := runtime.Incarnation{}
	found, err := r.Read(ctx, socket)
	if err != nil {
		return none, err
	}
	if found == nil || found.ID == nil || *found.ID != serverID {
		return none, ErrPaneInUse
	}
	row, exists := found.Panes[pane]
	if !exists || row.Incarnation == nil {
		return none, ErrPaneInUse
	}
	shell := runtime.Incarnation{PID: int(row.PID), Start: *row.Incarnation}
	if !core.ShellCommand(row.Command) {
		return shell, ErrPaneInUse
	}
	if sys.TerminalUnused(ctx, shell.PID) {
		return shell, nil
	}
	// Rex starts the shell of a pane that a person opened through login.
	observer := runtime.Observer{Process: r.driver.runner}
	below, err := observer.LoginShell(ctx, shell.PID)
	if err != nil {
		return none, err
	}
	if below != 0 {
		observed, err := observer.Observe(ctx, below)
		if err != nil || !observed.Incarnation.Valid() {
			return none, ErrPaneInUse
		}
		shell = observed.Incarnation
	}
	if !sys.TerminalUnused(ctx, shell.PID) {
		return shell, ErrPaneInUse
	}
	return shell, nil
}

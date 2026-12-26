//go:build darwin || linux

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

type endedChoice uint8

const (
	endedLook endedChoice = iota
	endedLeave
	endedResume
	endedFresh
)

// startWait bounds the wait for a start that something else began.
const startWait = time.Minute

func exitText(exit ptyprotocol.Exit) string {
	if exit.Kind == ptyprotocol.ExitSignal {
		return fmt.Sprintf("signal %d", exit.Value)
	}
	return fmt.Sprintf("exit code %d", exit.Value)
}

// askEnded offers the next step on an ended member's own terminal. A start or
// a close from elsewhere ends the question.
func (app application) askEnded(ctx context.Context, connection *pty.TerminalConnection, stderr io.Writer) endedChoice {
	for {
		if _, err := io.WriteString(stderr, "Type r to resume its conversation, n to start a new one, or press Enter to leave: "); err != nil {
			return endedLeave
		}
		answer, changed, err := connection.AwaitAnswer(ctx, app.stdin)
		if err != nil || changed {
			_, _ = io.WriteString(stderr, "\n")
			if err != nil {
				return endedLeave
			}
			return endedLook
		}
		switch answer {
		case "":
			return endedLeave
		case "r", "R":
			return endedResume
		case "n", "N":
			return endedFresh
		}
	}
}

// startEnded starts the member again where it ran.
func (app application) startEnded(ctx context.Context, root home.Root, entry bindingEntry, resume bool, stderr io.Writer) error {
	executable, err := os.Executable()
	if err != nil {
		return &pty.LaunchNotStarted{Cause: err}
	}
	// Only a terminal that closed meanwhile needs the folder.
	dir, err := workspace.BuiltinMemberFolder(root, entry.identity.ID)
	if err != nil || dir == nil {
		cwd, err := os.Getwd()
		if err != nil {
			return &pty.LaunchNotStarted{Cause: err}
		}
		dir = &cwd
	}
	headless, err := storage.MemberHeadless(ctx, root, entry.identity.ID)
	if err != nil {
		return &pty.LaunchNotStarted{Cause: err}
	}
	args := pty.RelaunchArguments(entry.identity.ID, !resume, headless)
	if resume {
		// The person asks for it here: the agent itself says when it has no such
		// conversation, and the question comes back.
		args = slices.Insert(args, 1, "--retry")
	}
	_, err = app.launchBuiltIn(ctx, root, executable, args, string(entry.identity.ID), string(entry.identity.Name), *dir, resume, stderr)
	return err
}

// openAttachment opens the member's current terminal. A start that is under
// way there is waited for, within a bound and with a message.
func (app application) openAttachment(ctx context.Context, root home.Root, entry bindingEntry, stderr io.Writer,
) (*pty.TerminalConnection, pty.TerminalState, bindingEntry, *output.Failure) {
	name := string(entry.identity.Name)
	quiet := announceWait(stderr, "Waiting for "+name+" to finish starting in its terminal (at most 1 minute)")
	defer quiet()
	wait, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	for {
		connection, state, err := pty.OpenTerminalState(wait, root, *entry.identity, *entry.binding)
		if err == nil {
			return connection, state, entry, nil
		}
		// A start gives the member a new binding on the same terminal.
		current, failure := app.attachTarget(wait, root, string(entry.identity.ID), nil)
		if failure != nil {
			return nil, state, entry, failure
		}
		changed := current.binding.ID != entry.binding.ID
		entry = current
		if !changed && !pty.TerminalStarting(err) || wait.Err() != nil {
			return nil, state, entry, openFailure(ctx, root, entry, err)
		}
		select {
		case <-wait.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// openFailure says what the terminal did not do and the exact next command.
func openFailure(ctx context.Context, root home.Root, entry bindingEntry, err error) *output.Failure {
	name := core.CommandWord(string(entry.identity.Name))
	failure := bindingFailure("RECONCILIATION_FAILED", "Could not verify the member for attachment. No pane input occurred.", 1)
	switch {
	case pty.TerminalSilent(err):
		failure.Message = silentText(string(entry.identity.Name), *entry.binding) + " No pane input occurred."
		failure.Suggestion = "Try again. If it stays like this, this asks to end it and starts the member again: " + flavor.Binary + " restart -- " + name
	case pty.TerminalStarting(err):
		failure.Message = fmt.Sprintf("%s did not finish starting in its terminal within 1 minute. No pane input occurred.", entry.identity.Name)
		failure.Suggestion = "Look at its screen with: " + flavor.Binary + " check -- " + name
	default:
		if probe, _, probeErr := pty.ProbeMember(ctx, root, *entry.binding); probeErr == nil && probe.State == core.EndpointProbeDead {
			failure.Message = fmt.Sprintf("The terminal of %s is gone, for example after a reboot, and its agent with it. No pane input occurred.", entry.identity.Name)
			failure.Suggestion = "Start it here with: " + flavor.Binary + " resume -- " + name
		}
	}
	return failure
}

func silentText(name string, binding core.Binding) string {
	return fmt.Sprintf("The terminal of %s did not answer within 3 seconds; its supervisor, process %d, is busy or stopped.", name, binding.Server.PID)
}

func suspendedFailure(name string, binding core.Binding) *output.Failure {
	failure := bindingFailure("MEMBER_SUSPENDED", name+" is suspended and its terminal could not continue it. No pane input occurred.", 1)
	failure.Suggestion = fmt.Sprintf("Continue it with: kill -CONT -- -%d", binding.PanePID)
	return failure
}

// waitNotice is how long a wait may last before the person is told about it.
const waitNotice = 2 * time.Second

// announceWait says what is being waited for once the wait gets noticeable.
// The returned function ends it and returns after any writing is done.
func announceWait(stderr io.Writer, text string) func() {
	var writing sync.Mutex
	done := false
	timer := time.AfterFunc(waitNotice, func() {
		writing.Lock()
		defer writing.Unlock()
		if !done {
			_ = warn(stderr, flavor.Binary+": "+text)
		}
	})
	return func() {
		timer.Stop()
		writing.Lock()
		defer writing.Unlock()
		done = true
	}
}

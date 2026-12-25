//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func (app application) runAttach(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	out, _ := stdout.(*os.File)
	if failure := app.attachInteraction(inv.json, stdout, stderr); failure != nil {
		return publish(stdout, stderr, failure, inv.json)
	}
	entry, failure := app.attachTarget(ctx, root, inv.operands[0], nil)
	if failure == nil && entry.binding.Server.Host == "tmux" {
		if inv.has("detach-others") {
			return publish(stdout, stderr, bindingFailure("HOST_UNSUPPORTED",
				"--detach-others works only on a built-in terminal. Nothing changed; attach to a tmux member without it.", 1), false)
		}
		return app.focusOrView(ctx, root, inv, true, stdout, stderr)
	}
	if failure != nil {
		return publish(stdout, stderr, failure, false)
	}
	return app.attachEntry(ctx, root, entry, inv.has("detach-others"), out, stdout, stderr)
}

func (app application) interactiveTerminal(stdout, stderr io.Writer) bool {
	out, _ := stdout.(*os.File)
	diagnostics, _ := stderr.(*os.File)
	return clistyle.DetectInteraction(false, app.stdin, out, diagnostics).View() == clistyle.Interactive
}

func (app application) attachInteraction(json bool, stdout, stderr io.Writer) *output.Failure {
	if json {
		return bindingFailure("JSON_UNSUPPORTED", "Attachment is interactive and does not support --json. No pane input occurred.", 1)
	}
	if !app.interactiveTerminal(stdout, stderr) {
		message := "Attachment needs interactive terminal input and output. Run " + flavor.Binary +
			" attach <name> in a terminal. No pane input occurred."
		return bindingFailure("INTERACTION_REQUIRED", message, 1)
	}
	return nil
}

// attachEntry shows the member until the person leaves it. The supervisor's
// answer decides each round: a running program or shell is shown, a suspended
// one is continued first, and an ended one is offered again in place.
func (app application) attachEntry(ctx context.Context, root home.Root, entry bindingEntry, detachOthers bool,
	out *os.File, stdout, stderr io.Writer,
) int {
	diagnostics, _ := stderr.(*os.File)
	diagnosticStyle := clistyle.DiagnosticTerminal(diagnostics, nil)
	name := string(entry.identity.Name)
	var ended *pty.AttachEnd
	said := false
	leave := func() int {
		if err := clistyle.WriteWarning(stdout, outputTerminal(stdout), attachEndMessage(name, *ended), ""); err != nil {
			return 1
		}
		return ended.ExitStatus()
	}
	// moved gives the prompt back when the member has left this terminal.
	moved := func() (status int, left bool) {
		place := app.movedTo(ctx, root, entry)
		if place == "" {
			return 0, false
		}
		if err := clistyle.WriteWarning(stdout, outputTerminal(stdout), place, ""); err != nil {
			return 1, true
		}
		return ended.ExitStatus(), true
	}
	for {
		connection, state, current, failure := app.openAttachment(ctx, root, entry, stderr)
		if ended != nil {
			// A move records the new place before it closes the old terminal. So
			// only a look after the opening can tell a move from an end (#9361).
			if status, left := moved(); left {
				if failure == nil {
					_ = connection.Close()
				}
				return status
			}
		}
		if failure != nil {
			if ended != nil {
				// The terminal closed with its program, as stop --close asks.
				return leave()
			}
			return publish(stdout, stderr, failure, false)
		}
		entry = current
		if state.Ended != nil {
			ended = &pty.AttachEnd{Kind: pty.AttachExited, Exit: *state.Ended}
			if !said {
				_ = warn(stderr, fmt.Sprintf("%s ended (%s)", name, exitText(*state.Ended)))
			}
			choice := app.askEnded(ctx, connection, stderr)
			_ = connection.Close()
			said = true
			if status, left := moved(); left {
				return status
			}
			switch choice {
			case endedLeave:
				return leave()
			case endedResume, endedFresh:
				if err := app.startEnded(ctx, root, entry, choice == endedResume, stderr); err != nil {
					_ = reportPTYLaunchError(stdout, stderr, err, name, keepLaunchFailure)
				} else {
					said = false
				}
			}
			continue
		}
		ended, said = nil, false
		if state.Paused {
			_ = connection.Close()
			if err := pty.ResumeTerminal(ctx, root, *entry.identity, *entry.binding); err != nil {
				return publish(stdout, stderr, suspendedFailure(name, *entry.binding), false)
			}
			_ = warn(stderr, name+" was suspended; it was continued")
			if connection, _, entry, failure = app.openAttachment(ctx, root, entry, stderr); failure != nil {
				return publish(stdout, stderr, failure, false)
			}
		}
		end, err := connection.AttachWithResizeNotice(ctx, app.stdin, out, detachOthers, func(notice pty.AttachResizeNotice) error {
			return writeAttachResizeNotice(stderr, diagnosticStyle, notice)
		})
		if err != nil {
			return publish(stdout, stderr, attachFailure(name, err), false)
		}
		detachOthers = false
		switch end.Kind {
		case pty.AttachPaused:
			continue
		case pty.AttachExited:
			ended = &end
			continue
		}
		status, message := end.ExitStatus(), attachEndMessage(name, end)
		if end.Kind == pty.AttachDetached && state.Shell {
			message = fmt.Sprintf("Detached from %s; the shell in its terminal keeps running", name)
		}
		if status == 0 {
			err = success(stdout, message)
		} else {
			err = clistyle.WriteWarning(stdout, outputTerminal(stdout), message, "")
		}
		if err != nil {
			return 1
		}
		return status
	}
}

func attachFailure(name string, err error) *output.Failure {
	if errors.Is(err, pty.ErrTerminalRestore) {
		return bindingFailure("TERMINAL_RESTORE_FAILED", "Attachment ended, but terminal restoration failed. The member was not stopped; restore this terminal with: stty sane", 1)
	}
	message := "Attachment lost its terminal connection. This does not prove the agent ended; inspect it before retrying: " +
		flavor.Binary + " attach -- " + core.CommandWord(name)
	return bindingFailure("ATTACH_FAILED", message, 1)
}

func writeAttachResizeNotice(w io.Writer, style clistyle.Terminal, notice pty.AttachResizeNotice) error {
	if notice.Raw {
		if _, err := io.WriteString(w, "\r\n"); err != nil {
			return err
		}
	}
	text := fmt.Sprintf("Attachment uses %d columns and %d rows (terminal size clamped)", notice.Size.Cols, notice.Size.Rows)
	if err := clistyle.WriteWarning(w, style, text, ""); err != nil {
		return err
	}
	if notice.Raw {
		_, err := io.WriteString(w, "\r")
		return err
	}
	return nil
}

// movedTo says where the member is when that is no longer this terminal.
func (app application) movedTo(ctx context.Context, root home.Root, entry bindingEntry) string {
	current, failure := app.attachRecord(ctx, root, string(entry.identity.ID), nil)
	if failure != nil || current.binding == nil ||
		current.binding.Server.Socket == entry.binding.Server.Socket && current.binding.PaneID == entry.binding.PaneID {
		return ""
	}
	name, now := current.identity.Name, *current.binding
	return fmt.Sprintf("%s is now in %s pane %s. Go to it with: %s", name, now.Server.Host, now.PaneID,
		newBindingCLI(app.store, app.caller.lookup).reachCommand(name, now))
}

// attachRecord reads the member and the binding it has now, if any.
func (app application) attachRecord(ctx context.Context, root home.Root, target string, started *pty.StartedMember) (bindingEntry, *output.Failure) {
	store := app.store
	closeStore := func() error { return nil }
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			effect := "No pane input occurred; retrying the identical command is safe."
			if started != nil {
				effect = "The member started. No pane input occurred; inspect it before attaching again, and do not repeat the launch."
			}
			return bindingEntry{}, storageAccessFailure(root, err, effect, bindingFailure("IDENTITY_ERROR", "Could not open identity storage.", 1))
		}
		store, closeStore = opened, opened.Close
	}
	var entry bindingEntry
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if core.IsCanonicalIdentityID(target) {
			entry.identity, err = tx.Identities().FindByID(core.IdentityID(target))
		} else {
			entry.identity, err = core.FindIdentityByName(tx.Identities(), target)
		}
		if err != nil || entry.identity == nil {
			return err
		}
		entry.binding, err = tx.Bindings().FindByIdentity(entry.identity.ID)
		return err
	})
	closeErr := closeStore()
	if err != nil {
		return bindingEntry{}, bindingFailure("IDENTITY_ERROR", "Could not read identity storage.", 1)
	}
	if closeErr != nil {
		return bindingEntry{}, bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
	}
	if entry.identity == nil {
		return bindingEntry{}, bindingFailure("NAME_NOT_FOUND", fmt.Sprintf("Identity '%s' was not found.", target), 3)
	}
	return entry, nil
}

func (app application) attachTarget(ctx context.Context, root home.Root, target string, started *pty.StartedMember) (bindingEntry, *output.Failure) {
	entry, failure := app.attachRecord(ctx, root, target, started)
	if failure != nil {
		return bindingEntry{}, failure
	}
	if started != nil && (entry.binding == nil || entry.binding.ID != started.BindingID ||
		entry.binding.PaneID != started.Pane || entry.binding.Server.Socket != started.Socket) {
		return bindingEntry{}, bindingFailure("IDENTITY_CHANGED", "The launched member changed bindings before attachment. No pane input occurred; inspect it before attaching again.", 5)
	}
	if entry.binding == nil {
		failure := bindingFailure("NAME_NOT_FOUND", fmt.Sprintf("Identity '%s' is not active.", target), 3)
		failure.Suggestion = "It has no terminal now. Start it here with: " + flavor.Binary + " resume -- " +
			core.CommandWord(string(entry.identity.Name))
		return bindingEntry{}, failure
	}
	if entry.binding.Server.Host != "pty" && (started != nil || entry.binding.Server.Host != "tmux") {
		message := "This host does not provide a built-in terminal stream. Use " + flavor.Binary +
			" focus <name> in its host. No pane input occurred."
		return bindingEntry{}, bindingFailure("HOST_UNSUPPORTED", message, 1)
	}
	return entry, nil
}

func attachEndMessage(name string, end pty.AttachEnd) string {
	switch end.Kind {
	case pty.AttachExited:
		return fmt.Sprintf("%s ended (%s); resume with: %s resume -- %s",
			name, exitText(end.Exit), flavor.Binary, core.CommandWord(name))
	case pty.AttachEvicted:
		if end.Eviction == ptyprotocol.EvictionTooSlow {
			return "This attachment stopped reading output and was disconnected; the member was not stopped"
		}
		return "Another viewer took sole use; this attachment ended and the member keeps running"
	case pty.AttachSignal:
		return fmt.Sprintf("Attachment interrupted by signal %d; the member was not stopped", end.Signal)
	default:
		return fmt.Sprintf("Detached from %s; the member keeps running", name)
	}
}

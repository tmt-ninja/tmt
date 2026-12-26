//go:build darwin || linux

package api

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"math"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const (
	opsTerminalSavedOpenShell = "terminal.saved.openShell"
	opsTerminalSavedRemove    = "terminal.saved.remove"
)

type opsSavedRevision struct {
	TerminalID string `json:"terminalId"`
	Expected   uint64 `json:"expectedRevision"`
}

func (s *requestSession) respondOpsSavedShell(ctx context.Context, request Request) (any, *Fault) {
	var input opsSavedRevision
	var force bool
	if request.Operation == opsTerminalSavedRemove {
		var remove struct {
			opsSavedRevision
			Force jsontext.Value `json:"force"`
		}
		if !decodeObject(request.Input, &remove) ||
			remove.Force != nil && remove.Force.Kind() != 't' && remove.Force.Kind() != 'f' {
			return nil, invalid()
		}
		input, force = remove.opsSavedRevision, remove.Force.Kind() == 't'
	} else if !decodeObject(request.Input, &input) {
		return nil, invalid()
	}
	if !validOpsReferenceID(input.TerminalID) || input.Expected == 0 || input.Expected > core.MaxJSSafeInteger {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if request.Operation == opsTerminalSavedRemove {
		return s.removeOpsSavedTerminal(ctx, input, force)
	}
	return s.openOpsSavedShell(ctx, input)
}

func (s *requestSession) openOpsSavedShell(ctx context.Context, input opsSavedRevision) (any, *Fault) {
	lock, err := pty.LockSavedShellOperation(ctx, s.root)
	if err != nil {
		return nil, savedShellFault(err)
	}
	defer lock.Close()
	state, err := s.store.ReadSavedTerminalState(ctx, input.TerminalID, input.Expected)
	if err != nil {
		return nil, opsSavedCommandFault(err)
	}
	if state.Shell != nil {
		expected, fault := savedShellIncarnation(*state.Shell)
		if fault != nil {
			return nil, fault
		}
		view, err := pty.ObserveSavedShell(ctx, s.root, state.ID, state.Shell.ID, expected)
		if err != nil {
			return nil, savedShellFault(err)
		}
		if view != nil {
			if expected == nil {
				state, err = s.store.FinishSavedShell(ctx, state.ID, *state.Shell, savedShellProcess(view))
				if err != nil {
					return nil, opsSavedCommandFault(err)
				}
			}
			return savedShellAttachment(state, view), nil
		}
		state, err = s.store.FinishSavedShell(ctx, state.ID, *state.Shell, nil)
		if err != nil {
			return nil, opsSavedCommandFault(err)
		}
	}

	notStarted := &Fault{Code: "TERMINAL_SAVED_SHELL_NOT_STARTED", Message: "The persistent shell could not start in its saved directory."}
	info, err := os.Stat(state.Cwd)
	if err != nil || !info.IsDir() {
		return nil, notStarted
	}
	executable, err := opsTerminalExecutable()
	if err != nil {
		return nil, notStarted
	}
	shell, _ := opsRelaunchProgram(core.IdentityID(state.ID), ptyprotocol.RelaunchShell, false)
	shellID := pty.NewSavedShellID()
	state, err = s.store.ReserveSavedShell(ctx, state.ID, state.Revision, shellID)
	if err != nil {
		return nil, opsSavedCommandFault(err)
	}
	view, err := pty.StartSavedShell(ctx, s.root, executable, state.ID, shellID, state.Cwd, shell)
	if err != nil {
		var beforeStart *pty.LaunchNotStarted
		if errors.As(err, &beforeStart) {
			if _, err := s.store.FinishSavedShell(ctx, state.ID, *state.Shell, nil); err != nil {
				return nil, opsSavedCommandFault(err)
			}
			return nil, notStarted
		}
		return nil, savedShellFault(err)
	}
	state, err = s.store.FinishSavedShell(ctx, state.ID, *state.Shell, savedShellProcess(view))
	if err != nil {
		return nil, opsSavedCommandFault(err)
	}
	return savedShellAttachment(state, view), nil
}

func (s *requestSession) removeOpsSavedTerminal(ctx context.Context, input opsSavedRevision, force bool) (any, *Fault) {
	state, err := s.store.ReadSavedTerminalState(ctx, input.TerminalID, input.Expected)
	if err != nil {
		return nil, opsSavedCommandFault(err)
	}
	if state.Shell != nil {
		lock, err := pty.LockSavedShellOperation(ctx, s.root)
		if err != nil {
			return nil, savedShellFault(err)
		}
		defer lock.Close()
		state, err = s.store.ReadSavedTerminalState(ctx, input.TerminalID, input.Expected)
		if err != nil {
			return nil, opsSavedCommandFault(err)
		}
		if state.Shell != nil {
			expected, fault := savedShellIncarnation(*state.Shell)
			if fault != nil {
				return nil, fault
			}
			if err := pty.CloseSavedShell(ctx, s.root, state.ID, state.Shell.ID, expected, force); err != nil {
				return nil, savedShellFault(err)
			}
		}
	}
	if err := s.store.RemoveSavedTerminal(ctx, state.ID, input.Expected, state.Shell); err != nil {
		return nil, opsSavedCommandFault(err)
	}
	return map[string]bool{"removed": true}, nil
}

func savedShellIncarnation(shell storage.SavedShellLease) (*runtime.Incarnation, *Fault) {
	if shell.PID == 0 {
		return nil, nil
	}
	process := runtime.Incarnation{PID: int(shell.PID), Start: shell.Start}
	if shell.PID > math.MaxInt32 || !process.Valid() {
		return nil, &Fault{Code: "TERMINAL_SAVED_SHELL_UNCONFIRMED",
			Message: "The saved shell incarnation is invalid. The result was kept."}
	}
	return &process, nil
}

func savedShellProcess(view *pty.SavedShellView) *core.ProcessIncarnation {
	return &core.ProcessIncarnation{PID: uint64(view.Process.PID), StartIdentity: view.Process.Start}
}

func savedShellAttachment(state *storage.SavedTerminalState, view *pty.SavedShellView) any {
	// Native api/terminal.rs saved_attachment json! order (preserve_order).
	return struct {
		TerminalID string `json:"terminalId"`
		Revision   uint64 `json:"revision"`
		ShellID    string `json:"shellId"`
		Socket     string `json:"socket"`
		Cwd        string `json:"cwd"`
	}{state.ID, uint64(state.Revision), view.ID, view.Socket, state.Cwd}
}

func savedShellFault(err error) *Fault {
	if errors.Is(err, pty.ErrAuxiliaryBusy) {
		return &Fault{Code: "TERMINAL_SAVED_SHELL_BUSY",
			Message: "A program is running in the saved shell. Confirm to stop it and remove the result."}
	}
	return &Fault{Code: "TERMINAL_SAVED_SHELL_UNCONFIRMED",
		Message: "The saved shell's state could not be confirmed. The result was kept."}
}

//go:build darwin || linux

package api

import (
	"context"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

const opsTerminalReset = "terminal.reset"

// opsTerminalResetResult: running is what an end would end, or ended.
type opsTerminalResetResult struct {
	IdentityID core.IdentityID `json:"identityId"`
	Reset      bool            `json:"reset"`
	Silent     bool            `json:"silent"`
	Shell      bool            `json:"shell"`
	Running    []string        `json:"running"`
	// Seen goes back with the end: it is what the person was asked about.
	Seen []string `json:"seen,omitempty"`
}

// opsTerminalChanged: more runs there than the person agreed to end.
const opsTerminalChanged = "TERMINAL_CHANGED"

// respondOpsTerminalReset ends what runs in a member's built-in terminal and
// keeps the terminal, the member and everything recorded for it. check only
// tells what that would end. silent also ends a supervisor that does not
// answer, and the terminal with it.
func (s *requestSession) respondOpsTerminalReset(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
		Check      bool            `json:"check,omitempty"`
		Silent     bool            `json:"silent,omitempty"`
		Seen       []string        `json:"seen,omitempty"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) || input.Check && input.Silent {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	identity, binding, err := readOpsIdentityBinding(ctx, s.store, input.IdentityID)
	if err != nil {
		return nil, unavailable()
	}
	if identity == nil {
		return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
	}
	if binding == nil || binding.Server.Host != "pty" {
		return nil, opsTerminalUnavailable()
	}
	programs, err := pty.ReadTerminalPrograms(ctx, s.root, *identity, *binding)
	if err != nil {
		return nil, opsResetFault(string(identity.Name), err)
	}
	result := opsTerminalResetResult{IdentityID: identity.ID, Silent: programs.Silent, Shell: programs.Kept || agentEndedInShell(*binding),
		Running: append([]string{}, programs.Jobs...)}
	if input.Check || programs.Ended {
		result.Reset, result.Seen = programs.Ended, programs.Seen
		return result, nil
	}
	if s.isPerson == nil || !s.isPerson(ctx) {
		// The board has asked the person who sits at it. Nobody else says yes.
		return nil, &Fault{Code: core.HumanRequired, Message: fmt.Sprintf("Only a person may reset the terminal of %s; nothing was ended. The user can do it on their own terminal with: %s restart -- %s",
			identity.Name, flavor.Binary, core.CommandWord(string(identity.Name)))}
	}
	if len(input.Seen) == 0 {
		return nil, invalid()
	}
	switch {
	case programs.Silent && !input.Silent:
		err = context.DeadlineExceeded
	case programs.Silent:
		err = pty.EndSilentTerminal(ctx, s.root, *identity, *binding, input.Seen)
	default:
		err = pty.EndTerminalProgram(ctx, s.root, *identity, *binding, input.Seen)
	}
	if err != nil {
		return nil, opsResetFault(string(identity.Name), err)
	}
	result.Reset = true
	return result, nil
}

func opsResetFault(name string, err error) *Fault {
	var changed *pty.ProgramsChanged
	switch {
	case errors.As(err, &changed):
		return &Fault{Code: opsTerminalChanged, Message: fmt.Sprintf("The terminal of %s changed: %s. Nothing was ended.", name, changed)}
	case errors.Is(err, pty.ErrHostBusy):
		return &Fault{Code: "TERMINAL_RESET_UNCONFIRMED", Message: fmt.Sprintf("This computer is too busy to tell what runs in the terminal of %s; nothing was ended. Try again.", name)}
	case pty.TerminalSilent(err):
		return &Fault{Code: opsTerminalSilent, Message: fmt.Sprintf("The terminal of %s does not answer; nothing was ended.", name)}
	case pty.TerminalStarting(err):
		return &Fault{Code: "TERMINAL_RESET_REFUSED", Message: fmt.Sprintf("Another command is starting %s in its terminal; nothing was ended.", name)}
	case errors.Is(err, pty.ErrCallerInside):
		return &Fault{Code: "TERMINAL_RESET_REFUSED", Message: fmt.Sprintf("This command runs in the terminal of %s, so it cannot reset it.", name)}
	case errors.Is(err, pty.ErrTerminalEndpointLost):
		return opsTerminalUnavailable()
	}
	return &Fault{Code: "TERMINAL_RESET_UNCONFIRMED",
		Message: fmt.Sprintf("The reset of %s's terminal was not confirmed; something may still run there: %s", name, err)}
}

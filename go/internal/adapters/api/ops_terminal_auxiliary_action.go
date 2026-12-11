//go:build darwin || linux

package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const (
	opsTerminalClose  = "terminal.close"
	opsTerminalRun    = "terminal.run"
	opsTerminalRename = "terminal.rename"
)

// respondOpsAuxiliaryRename is native api/terminal.rs decode_rename and
// rename: a string name is cleaned for display (blank refuses), null clears.
func respondOpsAuxiliaryRename(ctx context.Context, root home.Root, request Request) (any, *Fault) {
	var input struct {
		ID   string         `json:"terminalId"`
		Name jsontext.Value `json:"name"`
	}
	if !decodeObject(request.Input, &input) || !pty.IsAuxiliaryID(input.ID) || input.Name == nil {
		return nil, invalid()
	}
	var name *string
	switch input.Name.Kind() {
	case 'n':
	case '"':
		var raw string
		if json.Unmarshal(input.Name, &raw) != nil {
			return nil, invalid()
		}
		clean, ok := ptyprotocol.DisplayName(raw)
		if !ok {
			return nil, &Fault{Code: "TERMINAL_NAME_INVALID", Message: "Enter a terminal name."}
		}
		name = &clean
	default:
		return nil, invalid()
	}
	err := pty.RenameAuxiliary(ctx, root, input.ID, name)
	switch {
	case errors.Is(err, pty.ErrAuxiliaryNotFound):
		return nil, &Fault{Code: "TERMINAL_NOT_FOUND", Message: "No running terminal has this id."}
	case errors.Is(err, pty.ErrAuxiliaryRenameUnsupported):
		return nil, &Fault{Code: "TERMINAL_RENAME_UNSUPPORTED", Message: "This terminal does not support renaming."}
	case err != nil:
		return nil, &Fault{Code: "API_UNAVAILABLE", Message: fmt.Sprintf("The terminal name could not be confirmed: %v.", err)}
	}
	// Native json! order (preserve_order): terminalId, then name.
	return struct {
		TerminalID string  `json:"terminalId"`
		Name       *string `json:"name"`
	}{input.ID, name}, nil
}

func respondOpsAuxiliaryClose(ctx context.Context, root home.Root, request Request) (any, *Fault) {
	var input struct {
		ID    string         `json:"terminalId"`
		Force jsontext.Value `json:"force"`
	}
	if !decodeObject(request.Input, &input) || !pty.IsAuxiliaryID(input.ID) ||
		input.Force != nil && input.Force.Kind() != 't' && input.Force.Kind() != 'f' {
		return nil, invalid()
	}
	err := pty.CloseAuxiliary(ctx, root, input.ID, input.Force.Kind() == 't')
	switch {
	case errors.Is(err, pty.ErrAuxiliaryNotFound):
		return nil, &Fault{Code: "TERMINAL_NOT_FOUND", Message: "No running terminal has this id."}
	case errors.Is(err, pty.ErrAuxiliaryBusy):
		return nil, &Fault{Code: "TERMINAL_BUSY",
			Message: "A program is still running in this terminal; close with force to end it."}
	case err != nil:
		return nil, &Fault{Code: "API_UNAVAILABLE", Message: fmt.Sprintf("The terminal may still be running: %v.", err)}
	default:
		// Native json! order (preserve_order): terminalId, then closed.
		return struct {
			TerminalID string `json:"terminalId"`
			Closed     bool   `json:"closed"`
		}{input.ID, true}, nil
	}
}

func (s *requestSession) respondOpsAuxiliaryRun(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
		TerminalID string          `json:"terminalId"`
		Command    string          `json:"command"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) ||
		!pty.IsAuxiliaryID(input.TerminalID) {
		return nil, invalid()
	}
	script, ok := ptyprotocol.Script(input.Command)
	if !ok {
		return nil, invalid()
	}
	return s.runOpsAuxiliary(ctx, input.IdentityID, input.TerminalID, script)
}

// runOpsAuxiliary is native api/terminal.rs run after decoding: the one
// admission that types into a member's extra terminal (terminal.run and an
// allowed terminal send).
func (s *requestSession) runOpsAuxiliary(ctx context.Context, identity core.IdentityID, terminal, command string) (any, *Fault) {
	binding, fault := s.opsAuxiliaryMember(ctx, identity)
	if fault != nil {
		return nil, fault
	}
	member, fault := opsAuxiliaryOwner(ctx, *binding)
	if fault != nil {
		return nil, noOpsAuxiliaryMember()
	}
	result, err := pty.RunAuxiliary(ctx, s.root, terminal, pty.AuxiliaryOwner{
		Identity: identity, Member: member,
	}, command)
	if err != nil {
		return nil, opsAuxiliaryRunFault(err)
	}
	switch result {
	case ptyprotocol.TerminalRunSubmitted:
		// Native json! order (preserve_order): identityId, terminalId, submitted.
		return struct {
			IdentityID core.IdentityID `json:"identityId"`
			TerminalID string          `json:"terminalId"`
			Submitted  bool            `json:"submitted"`
		}{identity, terminal, true}, nil
	case ptyprotocol.TerminalRunBusy:
		return nil, &Fault{Code: "TERMINAL_BUSY", Message: "The terminal's shell is not idle; nothing was submitted."}
	case ptyprotocol.TerminalRunEnded:
		return nil, &Fault{Code: "TERMINAL_ENDED", Message: "The terminal has ended; nothing was submitted."}
	default:
		return nil, &Fault{Code: "TERMINAL_STALE", Message: "The terminal belongs to a different member launch; nothing was submitted."}
	}
}

func opsAuxiliaryRunFault(err error) *Fault {
	var unconfirmed *pty.AuxiliaryRunUnconfirmed
	switch {
	case errors.Is(err, pty.ErrAuxiliaryNotFound):
		return &Fault{Code: "TERMINAL_NOT_FOUND", Message: "No running terminal has this id; nothing was submitted."}
	case errors.Is(err, pty.ErrAuxiliaryRunUnsupported):
		return &Fault{Code: "TERMINAL_RUN_UNSUPPORTED", Message: "This terminal cannot confirm command submission or run a multi-line script; nothing was submitted."}
	case errors.As(err, &unconfirmed):
		return &Fault{Code: "TERMINAL_RUN_UNCONFIRMED",
			Message: "The command may have been submitted; do not retry automatically: " + unconfirmed.Cause.Error()}
	default:
		return &Fault{Code: "TERMINAL_STREAM_UNAVAILABLE",
			Message: "Nothing was submitted: the terminal could not be confirmed: " + err.Error()}
	}
}

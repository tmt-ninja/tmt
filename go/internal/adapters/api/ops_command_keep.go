//go:build darwin || linux

package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const opsTerminalCommandKeep = "terminal.command.keep"

type opsKeepCommand struct {
	RunID    string  `json:"runId"`
	ReplyTag *uint64 `json:"replyTag"`
}

func decodeOpsKeepCommand(raw jsontext.Value) (opsKeepCommand, bool) {
	var input opsKeepCommand
	ok := decodeObject(raw, &input) && validOpsReferenceID(input.RunID)
	return input, ok
}

func (s *requestSession) respondOpsCommandKeep(ctx context.Context, input opsKeepCommand) (any, *Fault) {
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	session := &s.commandRun
	if session.input == nil || session.pending == nil || session.pending.RunID != input.RunID {
		return nil, &Fault{Code: "TERMINAL_COMMAND_RESULT_UNAVAILABLE", Message: "This session has no matching command result to keep."}
	}
	if session.kept != nil {
		return *session.kept, nil
	}
	row, err := s.store.KeepSavedCommand(ctx, *session.pending)
	if err != nil {
		return nil, opsSavedCommandFault(err)
	}
	projected := projectOpsSavedTerminal(*row)
	session.kept = &projected
	// The exact replay needs only the run ID and projected metadata.
	session.pending.Output = core.SavedTerminalOutput{}
	return projected, nil
}

func opsSavedCommandFault(err error) *Fault {
	if errors.Is(err, storage.ErrSavedTerminalShellOccupied) {
		return &Fault{Code: "TERMINAL_SAVED_SHELL_OCCUPIED", Message: "The saved terminal has a live or unconfirmed shell. Its result was kept."}
	}
	var failure *core.SavedTerminalFailure
	if errors.As(err, &failure) {
		switch failure.Code {
		case core.SavedTerminalNotFound:
			return opsSavedTerminalMissing()
		case core.SavedTerminalRevisionConflict:
			return &Fault{Code: string(failure.Code), Message: "The saved terminal changed. Refresh before retrying."}
		case core.SavedTerminalLimit:
			return &Fault{Code: string(failure.Code), Message: "There are already 64 saved terminals. Remove one before keeping this result."}
		}
	}
	return unavailable()
}

// Native api_command.rs wraps valid framed requests, including their faults.
func withOpsKeepReply(response SessionResponse, err error, tag *uint64) (SessionResponse, error) {
	if err != nil || tag == nil {
		return response, err
	}
	type reply struct {
		ReplyTag uint64         `json:"replyTag"`
		Resource jsontext.Value `json:"resource"`
	}
	response.Body, err = json.Marshal(struct {
		KeepReply reply `json:"keepReply"`
	}{reply{*tag, response.Body}})
	return response, err
}

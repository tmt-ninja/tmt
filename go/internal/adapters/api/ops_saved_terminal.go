//go:build darwin || linux

package api

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const (
	opsTerminalSavedList = "terminal.saved.list"
	opsTerminalSavedGet  = "terminal.saved.get"
)

type opsSavedTerminalDocument struct {
	TerminalID string `json:"terminalId"`
	Revision   uint64 `json:"revision"`
	Command    string `json:"command"`
	Cwd        string `json:"cwd"`
	StartedMs  uint64 `json:"startedMs"`
	EndedMs    uint64 `json:"endedMs"`
	ExitCode   *int32 `json:"exitCode"`
	Signal     *int32 `json:"signal"`
	TimedOut   bool   `json:"timedOut"`
	Truncated  bool   `json:"truncated"`
	Placement  any    `json:"placement"`
}

func projectOpsSavedTerminal(row core.SavedTerminal) opsSavedTerminalDocument {
	var placement any
	switch {
	case row.IdentityID != nil:
		placement = map[string]any{"kind": "member", "identityId": row.IdentityID, "roomId": row.RoomID}
	case row.RoomID != nil:
		placement = map[string]any{"kind": "room", "roomId": row.RoomID}
	default:
		placement = map[string]any{"kind": "local"}
	}
	return opsSavedTerminalDocument{TerminalID: row.ID, Revision: row.Revision, Command: row.Command, Cwd: row.Cwd,
		StartedMs: row.StartedMs, EndedMs: row.EndedMs, ExitCode: row.ExitCode, Signal: row.Signal,
		TimedOut: row.TimedOut, Truncated: row.Truncated, Placement: placement}
}

func (s *requestSession) respondOpsSavedTerminals(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		TerminalID string `json:"terminalId"`
	}
	list := request.Operation == opsTerminalSavedList
	if list {
		if !emptyObject(request.Input) {
			return nil, invalid()
		}
	} else if !decodeObject(request.Input, &input) || !validOpsReferenceID(input.TerminalID) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if list {
		rows, err := s.store.ListSavedTerminals(ctx)
		if err != nil {
			return nil, unavailable()
		}
		terminals := make([]opsSavedTerminalDocument, len(rows))
		for i, row := range rows {
			terminals[i] = projectOpsSavedTerminal(row)
		}
		return struct {
			Terminals []opsSavedTerminalDocument `json:"terminals"`
		}{terminals}, nil
	}
	output, err := s.store.ReadSavedTerminalOutput(ctx, input.TerminalID)
	if err != nil {
		return nil, unavailable()
	}
	if output == nil {
		return nil, opsSavedTerminalMissing()
	}
	return struct {
		opsSavedTerminalDocument
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	}{projectOpsSavedTerminal(output.SavedTerminal), invoke.LossyUTF8(string(output.Stdout)), invoke.LossyUTF8(string(output.Stderr))}, nil
}

func opsSavedTerminalMissing() *Fault {
	return &Fault{Code: "TERMINAL_SAVED_NOT_FOUND", Message: "That saved terminal no longer exists."}
}

//go:build darwin || linux

package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const (
	opsTerminalSavedList = "terminal.saved.list"
	opsTerminalSavedGet  = "terminal.saved.get"
	opsTerminalSavedMove = "terminal.saved.move"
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
	// Native storage/saved_terminal.rs SavedPlacement is internally tagged:
	// the "kind" tag, then each variant's fields in declaration order.
	var placement any
	switch {
	case row.IdentityID != nil:
		placement = struct {
			Kind       string           `json:"kind"`
			IdentityID *core.IdentityID `json:"identityId"`
			RoomID     *core.RoomID     `json:"roomId"`
		}{"member", row.IdentityID, row.RoomID}
	case row.RoomID != nil:
		placement = struct {
			Kind   string       `json:"kind"`
			RoomID *core.RoomID `json:"roomId"`
		}{"room", row.RoomID}
	default:
		placement = struct {
			Kind string `json:"kind"`
		}{"local"}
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

func (s *requestSession) respondOpsSavedMove(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		TerminalID string         `json:"terminalId"`
		Expected   uint64         `json:"expectedRevision"`
		Placement  jsontext.Value `json:"placement"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(input.TerminalID) ||
		input.Expected == 0 || input.Expected > core.MaxJSSafeInteger {
		return nil, invalid()
	}
	placement, ok := decodeOpsSavedPlacement(input.Placement)
	if !ok {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	row, err := s.store.MoveSavedTerminal(ctx, input.TerminalID, input.Expected, placement)
	if errors.Is(err, storage.ErrSavedTerminalParentUnavailable) {
		return nil, &Fault{Code: "TERMINAL_SAVED_PARENT_UNAVAILABLE", Message: "That display parent is no longer available."}
	}
	if err != nil {
		return nil, opsSavedCommandFault(err)
	}
	return projectOpsSavedTerminal(*row), nil
}

func decodeOpsSavedPlacement(raw jsontext.Value) (core.SavedTerminalPlacement, bool) {
	var tag struct {
		Kind string `json:"kind"`
	}
	if raw.Kind() != '{' || json.Unmarshal(raw, &tag) != nil {
		return core.SavedTerminalPlacement{}, false
	}
	switch tag.Kind {
	case "local":
		// Native's tagged unit variant ignores additional placement fields.
		return core.SavedTerminalPlacement{}, true
	case "room":
		var input struct {
			Kind string      `json:"kind"`
			Room core.RoomID `json:"roomId"`
		}
		ok := decodeObject(raw, &input) && validOpsReferenceID(string(input.Room))
		return core.SavedTerminalPlacement{RoomID: &input.Room}, ok
	case "member":
		var input struct {
			Kind     string          `json:"kind"`
			Identity core.IdentityID `json:"identityId"`
			Room     *core.RoomID    `json:"roomId"`
		}
		ok := decodeObject(raw, &input) && validOpsReferenceID(string(input.Identity)) &&
			(input.Room == nil || validOpsReferenceID(string(*input.Room)))
		return core.SavedTerminalPlacement{IdentityID: &input.Identity, RoomID: input.Room}, ok
	default:
		return core.SavedTerminalPlacement{}, false
	}
}

func opsSavedTerminalMissing() *Fault {
	return &Fault{Code: "TERMINAL_SAVED_NOT_FOUND", Message: "That saved terminal no longer exists."}
}

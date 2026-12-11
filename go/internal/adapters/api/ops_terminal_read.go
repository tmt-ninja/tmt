//go:build darwin || linux

package api

import (
	"context"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
)

const opsTerminalRead = "terminal.read"

type opsTerminalScreen struct {
	TerminalID string `json:"terminalId"`
	Cols       uint16 `json:"cols"`
	Rows       uint16 `json:"rows"`
	Cursor     struct {
		Row uint16 `json:"row"`
		Col uint16 `json:"col"`
	} `json:"cursor"`
	Text string `json:"text"`
}

// respondOpsTerminalRead is native api/terminal.rs read: read-only, the
// terminal's visible screen as plain text. It needs no identity and never
// resizes, types into or takes the terminal.
func (s *requestSession) respondOpsTerminalRead(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		TerminalID string `json:"terminalId"`
	}
	if !decodeObject(request.Input, &input) || !pty.IsAuxiliaryID(input.TerminalID) {
		return nil, invalid()
	}
	screen, err := pty.ReadTerminalScreen(ctx, s.root, input.TerminalID)
	switch {
	case errors.Is(err, pty.ErrTerminalReadNotFound):
		return nil, &Fault{Code: "TERMINAL_NOT_FOUND", Message: "No running terminal has this id."}
	case errors.Is(err, pty.ErrTerminalReadTooLarge):
		return nil, &Fault{Code: "API_UNAVAILABLE", Message: "The terminal screen is larger than the read limit."}
	case err != nil:
		return nil, &Fault{Code: "API_UNAVAILABLE", Message: "The terminal screen could not be read: " + err.Error() + "."}
	}
	document := opsTerminalScreen{TerminalID: input.TerminalID, Cols: screen.Cols, Rows: screen.Rows,
		Text: strings.Join(screen.Lines, "\n")}
	document.Cursor.Row, document.Cursor.Col = screen.CursorRow, screen.CursorCol
	return document, nil
}

package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// TerminalSendStore owns the request and its terminal-send row. Allow
// commits before the caller types, and Finish records its outcome.
type TerminalSendStore interface {
	CreateTerminalSend(ctx context.Context, input core.DispatchInput, send core.NewTerminalSend, retentionDays uint64) (core.DispatchReceipt, core.TerminalSend, error)
	ExpireTerminalSends(ctx context.Context) error
	ListTerminalSends(ctx context.Context) ([]core.TerminalSend, error)
	TerminalSend(ctx context.Context, id core.RequestID) (*core.TerminalSend, error)
	AnswerTerminalSend(ctx context.Context, id core.RequestID, allow bool, via *string) (core.TerminalSend, error)
	FinishTerminalSend(ctx context.Context, id core.RequestID, typing core.TerminalSendTyping) error
}

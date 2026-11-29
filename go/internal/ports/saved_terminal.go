package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// SavedTerminalReader exposes metadata and retained command output without
// acquiring authority over a saved shell.
type SavedTerminalReader interface {
	ListSavedTerminals(context.Context) ([]core.SavedTerminal, error)
	ReadSavedTerminalOutput(context.Context, string) (*core.SavedTerminalOutput, error)
}

// SavedTerminalKeeper fences saved reruns and keeps an adapter-owned result.
type SavedTerminalKeeper interface {
	// ReadSavedTerminal returns exact metadata for preflight, or nil if absent.
	ReadSavedTerminal(context.Context, string) (*core.SavedTerminal, error)
	KeepSavedCommand(context.Context, core.KeepSavedCommand) (*core.SavedTerminal, error)
}

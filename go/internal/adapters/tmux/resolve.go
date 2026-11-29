package tmux

import (
	"context"
	"errors"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ErrPaneNotFound means the lookup completed without a valid pane on the
// selected socket. Execution errors remain distinct.
var ErrPaneNotFound = errors.New("tmux pane target did not resolve")

// ResolvePane converts a native tmux target to the stable pane ID reported by
// the selected socket. An empty socket requests the native default for this
// read; a supplied socket is never replaced after failure.
func (c Client) ResolvePane(ctx context.Context, socket, target string) (ports.PaneRef, error) {
	target = core.TargetText(target)
	if !core.IsPaneTarget(target) || (!validPane(target) && !strings.ContainsRune(target, '.')) ||
		strings.IndexFunc(target, unicode.IsControl) >= 0 {
		return ports.PaneRef{}, ErrPaneNotFound
	}
	output, err := c.runPaneRead(ctx, socket, 1024, "display-message", "-p", "-t", target,
		fields("socket_path", "pane_id"))
	if err != nil {
		return ports.PaneRef{}, err
	}
	row, ok := decodeRow(strings.TrimSuffix(output, "\n"), 2)
	if !ok || !validSocket(row[0]) || !utf8.ValidString(row[0]) || socket != "" && row[0] != socket || !validPane(row[1]) || (validPane(target) && target != row[1]) {
		return ports.PaneRef{}, ErrPaneNotFound
	}
	if socket == "" {
		if err := invoke.CheckTmuxTestObservedSocket(row[0], os.Environ()); err != nil {
			return ports.PaneRef{}, err
		}
	}
	return ports.PaneRef{Server: row[0], PaneID: row[1]}, nil
}

package tmux

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const VisibleScreenMaxBytes = 1 << 20

// VisibleScreen reads only the visible screen, with its SGR attributes.
// The caller verifies ownership before requesting the read.
func (c Client) VisibleScreen(ctx context.Context, pane ports.PaneRef) (string, error) {
	if !validPane(pane.PaneID) {
		return "", errors.New("invalid tmux pane ID")
	}
	text, err := c.run(ctx, pane.Server, VisibleScreenMaxBytes, nil, "capture-pane", "-t", pane.PaneID, "-p", "-e")
	if err != nil {
		return "", err
	}
	text = invoke.LossyUTF8(text)
	if len(text) > VisibleScreenMaxBytes {
		return "", errors.New("tmux visible screen exceeded its byte limit")
	}
	return text, nil
}

package tmux

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const formKeyGap = 50 * time.Millisecond

// SendFormKeys sends the provider's versioned key plan once to an exact pane.
// The caller must mark the answer sent before using this transport.
func (c Client) SendFormKeys(ctx context.Context, pane ports.PaneRef, keys []ports.KeyStep) error {
	if !validSocket(pane.Server) || !validPane(pane.PaneID) {
		return errors.New("invalid tmux form target")
	}
	for _, key := range keys {
		switch key.Key {
		case "":
			if key.Literal == "" || strings.ContainsFunc(key.Literal, unicode.IsControl) {
				return errors.New("invalid tmux form text")
			}
		case "Up", "Down", "Tab", "Enter", "Escape":
			if key.Literal != "" {
				return errors.New("invalid tmux form key")
			}
		default:
			return errors.New("invalid tmux form key")
		}
	}
	for i, key := range keys {
		if i > 0 {
			if err := waitForSubmit(ctx, formKeyGap); err != nil {
				return err
			}
		}
		args := []string{"send-keys", "-t", pane.PaneID}
		if key.Key != "" {
			args = append(args, key.Key)
		} else {
			args = append(args, "-l", "--", tmuxArg(key.Literal))
		}
		if _, err := c.run(ctx, pane.Server, sendMaxBytes, nil, args...); err != nil {
			return err
		}
	}
	return nil
}

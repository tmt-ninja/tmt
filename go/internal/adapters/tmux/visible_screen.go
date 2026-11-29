package tmux

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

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
	text = lossyScreenUTF8(text)
	if len(text) > VisibleScreenMaxBytes {
		return "", errors.New("tmux visible screen exceeded its byte limit")
	}
	return text, nil
}

// lossyScreenUTF8 matches Rust's from_utf8_lossy: one replacement for each
// malformed sequence, including a valid incomplete prefix of a rune.
func lossyScreenUTF8(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	var decoded strings.Builder
	decoded.Grow(len(text))
	for len(text) != 0 {
		r, size := utf8.DecodeRuneInString(text)
		if r == utf8.RuneError && size == 1 {
			for size < len(text) && !utf8.FullRuneInString(text[:size+1]) {
				size++
			}
			decoded.WriteRune(utf8.RuneError)
		} else {
			decoded.WriteString(text[:size])
		}
		text = text[size:]
	}
	return decoded.String()
}

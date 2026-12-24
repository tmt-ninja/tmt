package tmux

import (
	"context"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ErrPaneInMode says that nothing was typed, because somebody reads the pane
// in a mode of tmux: copy mode (scrolled back), a chooser or the clock.
var ErrPaneInMode = errors.New("somebody is scrolling in that tmux pane")

const paneInMode = "tmt-pane-in-mode"

// typedWord keeps a word whole in quotes: tmux drops the spaces that follow a
// line break inside them.
var typedWord = strings.NewReplacer("'", `'\''`, "\n", `'"\n"'`)

// PaneInMode reads whether somebody scrolls in the pane now. typeInto checks
// again; this answer only lets a caller hold a message before it is claimed.
func (c Client) PaneInMode(ctx context.Context, pane ports.PaneRef) (bool, error) {
	if !validPane(pane.PaneID) {
		return false, errors.New("invalid tmux pane")
	}
	mode, err := c.run(ctx, pane.Server, evidenceMaxBytes, nil, "display-message", "-p", "-t", pane.PaneID, "#{?pane_in_mode,1,0}")
	return strings.TrimSpace(mode) == "1", err
}

// typeInto runs one command that types into the pane, unless the pane is in a
// mode. There tmux gives keys to the mode and only a paste to the program, so
// a message would lose its Enter. The tmux server checks and types in one
// step: no mode can begin in between. TMT never ends the mode for the person.
func (c Client) typeInto(ctx context.Context, pane ports.PaneRef, command ...string) error {
	words := make([]string, len(command))
	for i, word := range command {
		words[i] = "'" + typedWord.Replace(word) + "'"
	}
	answer, err := c.run(ctx, pane.Server, sendMaxBytes, nil, "if-shell", "-F", "-t", pane.PaneID, "#{pane_in_mode}",
		"display-message -p -t "+pane.PaneID+" "+paneInMode, strings.Join(words, " "))
	if err != nil {
		return err
	}
	if strings.TrimSpace(answer) == paneInMode {
		return ErrPaneInMode
	}
	return nil
}

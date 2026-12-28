package tmux

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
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

// typist types into one pane.
type typist struct {
	Client
	pane ports.PaneRef
	pid  uint64
	// asWritten: a person named this terminal and may mean the shell there.
	asWritten bool
}

func (c Client) typist(ctx context.Context, pane ports.PaneRef, asWritten bool) (typist, error) {
	if asWritten {
		return typist{c, pane, 0, true}, nil
	}
	answer, err := c.run(ctx, pane.Server, evidenceMaxBytes, nil, "display-message", "-p", "-t", pane.PaneID, "#{pane_pid}")
	if err != nil {
		return typist{}, err
	}
	pid, err := strconv.ParseUint(strings.TrimSpace(answer), 10, 64)
	return typist{c, pane, pid, false}, err
}

// NotTyped reports an error that means that this command typed nothing.
func NotTyped(err error) bool {
	return errors.Is(err, delivery.ErrMemberQuestion) || errors.Is(err, ErrPaneInMode) || errors.Is(err, runtime.ErrShellInFront) || errors.Is(err, runtime.ErrFrontUnknown)
}

// typeInto runs one command that types into the pane, unless a shell is in
// front there, which would run the text, or the pane is in a mode. In a mode tmux gives keys to the mode and only a paste to the program, so
// a message would lose its Enter. The tmux server checks and types in one
// step: no mode can begin in between. TMT never ends the mode for the person.
func (c typist) typeInto(ctx context.Context, command ...string) error {
	words := make([]string, len(command))
	for i, word := range command {
		words[i] = "'" + typedWord.Replace(word) + "'"
	}
	if err := channel.CheckMember(ctx, func() (string, error) { return c.VisibleScreen(ctx, c.pane) }); err != nil {
		return err
	}
	if !c.asWritten {
		if err := runtime.RefuseShell(ctx, c.pid); err != nil {
			return err
		}
	}
	answer, err := c.run(ctx, c.pane.Server, sendMaxBytes, nil, "if-shell", "-F", "-t", c.pane.PaneID, "#{pane_in_mode}",
		"display-message -p -t "+c.pane.PaneID+" "+paneInMode, strings.Join(words, " "))
	if err != nil {
		return err
	}
	if strings.TrimSpace(answer) == paneInMode {
		return ErrPaneInMode
	}
	return nil
}

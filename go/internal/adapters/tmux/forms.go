package tmux

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const formKeyGap = 50 * time.Millisecond

// SendFormKeys sends the provider's versioned key plan once to an exact pane.
// The caller must mark the answer sent before using this transport.
// ErrPaneInMode and runtime.ErrShellInFront mean that no key was typed.
func (c Client) SendFormKeys(ctx context.Context, pane ports.PaneRef, keys []ports.KeyStep) error {
	commands := make([][]string, len(keys))
	for i, key := range keys {
		var err error
		if commands[i], err = keyCommand(pane, key); err != nil {
			return err
		}
	}
	typist, err := c.typist(ctx, pane, false)
	if err != nil {
		return err
	}
	for i, command := range commands {
		if i > 0 {
			if err := waitForSubmit(ctx, formKeyGap); err != nil {
				return err
			}
		}
		if err := typist.typeInto(ctx, command...); i > 0 && NotTyped(err) {
			return fmt.Errorf("only %d of %d keys were typed: %v", i, len(keys), err)
		} else if err != nil {
			return err
		}
	}
	return nil
}

// SendQuitKey sends one key of a quit command. Its Escape goes to a scrolled
// pane too: with emacs keys it ends copy mode, and the agent then quits. With
// vi keys the mode stays, and the next key returns ErrPaneInMode: tmux would
// take it as a command of its own.
func (c Client) SendQuitKey(ctx context.Context, pane ports.PaneRef, key ports.KeyStep) error {
	command, err := keyCommand(pane, key)
	if err != nil {
		return err
	}
	if key.Key != "Escape" {
		typist, err := c.typist(ctx, pane, false)
		if err != nil {
			return err
		}
		return typist.typeInto(ctx, command...)
	}
	_, err = c.run(ctx, pane.Server, sendMaxBytes, nil, command...)
	return err
}

func keyCommand(pane ports.PaneRef, key ports.KeyStep) ([]string, error) {
	if !validSocket(pane.Server) || !validPane(pane.PaneID) {
		return nil, errors.New("invalid tmux form target")
	}
	switch key.Key {
	case "":
		if key.Literal == "" || strings.ContainsFunc(key.Literal, unicode.IsControl) {
			return nil, errors.New("invalid tmux form text")
		}
		return []string{"send-keys", "-t", pane.PaneID, "-l", "--", key.Literal}, nil
	case "Up", "Down", "Tab", "Enter", "Escape":
		if key.Literal != "" {
			return nil, errors.New("invalid tmux form key")
		}
		return []string{"send-keys", "-t", pane.PaneID, key.Key}, nil
	default:
		return nil, errors.New("invalid tmux form key")
	}
}

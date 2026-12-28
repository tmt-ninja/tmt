//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const memberKeyGap = 50 * time.Millisecond

var memberKeys = map[string]string{"Up": "\x1b[A", "Down": "\x1b[B", "Tab": "\t", "Enter": "\r", "Escape": "\x1b"}

// SendMemberKeys types keys on the exact live built-in terminal, as a person
// attached to it would. It never resizes the terminal. runtime.ErrShellInFront
// means that no key was typed.
func SendMemberKeys(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, keys []ports.KeyStep) error {
	client, err := openMemberInput(ctx, root, identity, binding)
	if err != nil {
		return err
	}
	defer client.Close()
	if err := runtime.RefuseShell(ctx, binding.PanePID); err != nil {
		return err
	}
	if headless, err := client.headless(ctx); err != nil {
		return err
	} else if headless {
		return ErrHeadlessKeys
	}
	return typeMemberKeys(ctx, client, keys, func() error { return runtime.RefuseShell(ctx, binding.PanePID) })
}

// typeMemberKeys looks what is in front directly before each key, as the
// program can end between two of them.
func typeMemberKeys(ctx context.Context, client *TerminalConnection, keys []ports.KeyStep, refuse func() error) error {
	for i, key := range keys {
		data := key.Literal
		if key.Key != "" {
			if data = memberKeys[key.Key]; data == "" {
				return errors.New("invalid terminal key")
			}
		}
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(memberKeyGap):
			}
		}
		if err := refuse(); i > 0 && err != nil {
			return fmt.Errorf("only %d of %d keys were typed: %v", i, len(keys), err)
		} else if err != nil {
			return err
		}
		if err := client.withDeadline(ctx, func() error {
			if err := client.send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte(data)}); err != nil {
				return err
			}
			// The answer to a later request proves that the input was taken.
			_, err := client.control(ptyprotocol.Control{Tag: ptyprotocol.ControlFeatures})
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

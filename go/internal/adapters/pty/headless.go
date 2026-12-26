//go:build darwin || linux

package pty

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// HeadlessHost is what a person types after --host for a member without a
// terminal program. Inside it is the built-in host: the supervisor keeps the
// member as ever, and TMT's runner has the place of the agent's own screen.
const HeadlessHost = "headless"

const headlessInputRefused = "this agent is headless: it takes messages, not keys or pasted text"

// ErrHeadlessKeys refuses keys for a member that has nothing to read them.
var ErrHeadlessKeys = errors.New(headlessInputRefused)

// HeadlessProgram reports whether a member's launch arguments start it
// headless. The supervisor asks this of the program that it starts itself, so
// no client can say otherwise. Words after "--" belong to the member.
func HeadlessProgram(args []string) bool {
	if end := slices.Index(args, "--"); end >= 0 {
		args = args[:end]
	}
	at := slices.Index(args, "--host")
	return at >= 0 && at+1 < len(args) && args[at+1] == HeadlessHost
}

// Headless reports whether a member's supervisor keeps a headless agent now.
func Headless(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (bool, error) {
	client, err := OpenTerminal(ctx, root, identity, binding)
	if err != nil {
		return false, err
	}
	defer client.Close()
	return client.headless(ctx)
}

// headless asks the supervisor itself. One that is too old to know the
// question keeps no headless agent.
func (c *TerminalConnection) headless(ctx context.Context) (answer bool, err error) {
	err = c.withDeadline(ctx, func() error {
		reply, err := c.control(ptyprotocol.Control{Tag: ptyprotocol.ControlFeatures})
		answer = err == nil && reply.Tag == ptyprotocol.ReplyFeatures && reply.Features&ptyprotocol.FeatureHeadless != 0
		return err
	})
	return answer, err
}

// messageHeadless hands a delivery to the member's runner in the place of a
// paste. The agent takes it into its running turn, or starts one with it.
func messageHeadless(ctx context.Context, root home.Root, pane, text string) (ports.DeliveryOutcome, error) {
	outcome, err := headless.Send(ctx, root, pane, headless.Message{ID: rand.Text(), Text: text})
	switch outcome {
	case headless.OutcomeAccepted:
		return ports.DeliveryDelivered, nil
	case headless.OutcomeRefused:
		return ports.DeliveryNotStarted, err
	default:
		return ports.DeliveryUncertain, err
	}
}

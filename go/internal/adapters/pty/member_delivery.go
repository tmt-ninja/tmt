//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

var errMemberInputRefused = errors.New("the supervisor refused terminal input")

// DeliverMember submits one literal message on the exact live built-in
// terminal. The channel fence runs before any possible terminal input.
func DeliverMember(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding,
	text string, beforeSubmit time.Duration, asWritten bool,
) (ports.DeliveryOutcome, error) {
	if len(text) > ptyprotocol.MaxPayload {
		return ports.DeliveryNotStarted, errors.New("the message exceeds the paste byte bound")
	}
	pasted, err := pasteMember(ctx, root, identity, binding, text, asWritten)
	if err != nil || pasted == ports.DeliveryDelivered {
		return pasted, err
	}
	if err := delivery.WaitBeforeSubmit(ctx, beforeSubmit); err != nil {
		return pasted, err
	}
	// Match native: no output subscriber stays open during the delay. Recheck
	// the binding on the connection that will carry the one Enter.
	submit, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	client, err := openMemberInput(submit, root, identity, binding)
	if err != nil {
		return pasted, err
	}
	defer client.Close()
	if err := submit.Err(); err != nil {
		return pasted, err
	}
	if err := client.checkInput(submit, binding, asWritten, false); err != nil {
		return pasted, err
	}
	if err := sendMemberInput(submit, client, ptyprotocol.Control{Tag: ptyprotocol.ControlEnter}); err != nil {
		return ports.DeliveryUncertain, err
	}
	return ports.DeliveryDelivered, nil
}

// pasteMember gives the text to the member. A headless one has the whole
// message then, which is delivered; any other still needs its Enter.
func pasteMember(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, text string, asWritten bool) (ports.DeliveryOutcome, error) {
	if text == "" {
		return ports.DeliveryNotStarted, nil
	}
	whole := ctx
	ctx, cancel := context.WithTimeout(ctx, terminalBudget)
	defer cancel()
	client, err := openMemberInput(ctx, root, identity, binding)
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	defer client.Close()
	if err := ctx.Err(); err != nil {
		return ports.DeliveryNotStarted, err
	}
	headless, err := client.headless(ctx)
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	if err := client.checkInput(ctx, binding, asWritten, headless); err != nil {
		return ports.DeliveryNotStarted, err
	}
	if headless {
		return messageHeadless(whole, root, binding.PaneID, text)
	}
	return sendPaste(ctx, client, ptyprotocol.Control{Tag: ptyprotocol.ControlPaste, Data: []byte(text)})
}

// Only the explicit, whole-paste refusal proves that no byte reached the
// agent. Losing the reply or failing after paste still leaves uncertainty.
func sendPaste(ctx context.Context, client *TerminalConnection, paste ptyprotocol.Control) (ports.DeliveryOutcome, error) {
	err := sendMemberInput(ctx, client, paste)
	if errors.Is(err, ErrHeadlessKeys) {
		return ports.DeliveryNotStarted, err
	}
	return ports.DeliveryUncertain, err
}

func openMemberInput(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) (*TerminalConnection, error) {
	client, err := openTerminal(ctx, root, identity, binding, true)
	if err != nil {
		return nil, err
	}
	if _, err := delivery.CheckChannelEvidence(ctx, process.Runner{}, root, channel.PaneAddress{
		Server: binding.Server, PaneID: binding.PaneID, PanePID: binding.PanePID,
	}, binding.ID); err != nil {
		_ = client.Close()
		return nil, err
	}
	return client, nil
}

func sendMemberInput(ctx context.Context, client *TerminalConnection, control ptyprotocol.Control) error {
	return client.withDeadline(ctx, func() error {
		reply, err := client.control(control)
		if err != nil {
			return err
		}
		if control.Tag == ptyprotocol.ControlPaste && reply.Tag == ptyprotocol.ReplyError && reply.Text == headlessInputRefused {
			return ErrHeadlessKeys
		}
		if reply.Tag != ptyprotocol.ReplyApplied || !reply.Applied {
			return errMemberInputRefused
		}
		return nil
	})
}

func (client *TerminalConnection) checkInput(ctx context.Context, binding core.Binding, asWritten, headless bool) error {
	if err := channel.CheckMember(ctx, func() (string, error) {
		if headless {
			return "", nil
		}
		return client.captureScreen(ctx)
	}); err != nil {
		return err
	}
	if !asWritten {
		return runtime.RefuseShell(ctx, binding.PanePID)
	}
	return nil
}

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
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

var errMemberInputRefused = errors.New("the supervisor refused terminal input")

// ErrAgentStarting refuses a message for an agent that has not taken over the
// keyboard yet. Text that arrives before that is thrown away by the terminal,
// or its Enter becomes a line feed that sends nothing (#9747).
var ErrAgentStarting = errors.New("the agent is still starting and does not read its terminal yet")

const (
	// agentStartingLimit is how long after its start an agent can count as
	// still loading. After that it gets its messages typed, whatever it reads.
	agentStartingLimit = 30 * time.Second
	// agentStartingBudget is how long one message waits for such an agent.
	agentStartingBudget = 5 * time.Second
	agentStartingPoll   = 50 * time.Millisecond
	// agentReportPoll is how often it reads the store, which costs more.
	agentReportPoll = 500 * time.Millisecond
)

// DeliverMember submits one literal message on the exact live built-in
// terminal. The channel fence runs before any possible terminal input.
func DeliverMember(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding,
	text string, beforeSubmit time.Duration, asWritten bool,
) (ports.DeliveryOutcome, error) {
	if len(text) > ptyprotocol.MaxPayload {
		return ports.DeliveryNotStarted, errors.New("the message exceeds the paste byte bound")
	}
	pasted, err := pasteStarted(ctx, root, identity, binding, text, asWritten)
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

// pasteStarted pastes as soon as the agent reads its terminal, has reported
// itself, or no longer counts as starting. Every look is a connection of its
// own, which checks the binding again.
func pasteStarted(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, text string, asWritten bool) (ports.DeliveryOutcome, error) {
	begun := time.Now()
	limit, nextReport := begun.Add(agentStartingBudget), begun
	for started := asWritten; ; {
		pasted, err := pasteMember(ctx, root, identity, binding, text, asWritten, started)
		if !errors.Is(err, ErrAgentStarting) || time.Now().After(limit) || delivery.WaitBeforeSubmit(ctx, agentStartingPoll) != nil {
			return pasted, err
		}
		if now := time.Now(); !now.Before(nextReport) {
			started = agentReported(ctx, root, binding)
			nextReport = now.Add(agentReportPoll)
		}
	}
}

// agentReported asks the store whether this agent's hooks have told its
// conversation since its start. Without an answer it has not.
func agentReported(ctx context.Context, root home.Root, binding core.Binding) bool {
	if root.Database == "" {
		return false
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		return false
	}
	defer store.Close()
	var now *core.ResumeSnapshot
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		now, err = tx.Bindings().ReadResume(binding.IdentityID)
		return err
	})
	return err == nil && now != nil && now.ReportedIn(binding.ID)
}

// pasteMember gives the text to the member. A headless one has the whole
// message then, which is delivered; any other still needs its Enter.
func pasteMember(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding, text string, asWritten, started bool) (ports.DeliveryOutcome, error) {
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
	features, err := client.features(ctx)
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	headless := features&ptyprotocol.FeatureHeadless != 0
	// Only for an agent that TMT recorded, never for a program that a person
	// bound by hand.
	if !headless && features&ptyprotocol.FeatureStarting != 0 && binding.Session.Runtime != nil && !started {
		return ports.DeliveryNotStarted, ErrAgentStarting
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
	// A headless turn uses the message channel. It has no input line.
	var capture func() (string, error)
	if !headless {
		capture = func() (string, error) { return client.captureScreen(ctx) }
	}
	if err := channel.CheckMember(ctx, capture); err != nil {
		return err
	}
	if !asWritten {
		return runtime.RefuseShell(ctx, binding.PanePID)
	}
	return nil
}

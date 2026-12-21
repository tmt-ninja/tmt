package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func requestNoticeObserver(ctx context.Context, pid int) (runtime.Observation, error) {
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	observer := runtime.Observer{Process: process.Runner{}}
	return observer.Observe(probe, pid)
}

func ownNoticeProcess(ctx context.Context) *core.ProcessIncarnation {
	pid := os.Getpid()
	observed, err := requestNoticeObserver(ctx, pid)
	if err != nil || observed.State != runtime.Alive || observed.Incarnation.PID != pid || !observed.Incarnation.Valid() {
		return nil
	}
	return &core.ProcessIncarnation{PID: uint64(pid), StartIdentity: observed.Incarnation.Start}
}

func noticeProcessGone(ctx context.Context, owner core.ProcessIncarnation) (bool, error) {
	if owner.PID > math.MaxInt32 {
		return false, nil
	}
	pid := int(owner.PID)
	observed, err := requestNoticeObserver(ctx, pid)
	return err == nil && observed.Match(runtime.Incarnation{PID: pid, Start: owner.StartIdentity}) == runtime.Gone, err
}

func goneNoticeWaiter(ctx context.Context, notices ports.RequestNoticeService, id core.RequestID) *core.GoneWaiter {
	record, err := notices.ReadNotification(ctx, id)
	if err != nil || record == nil || record.Policy.Waiter == nil {
		return nil
	}
	gone, err := noticeProcessGone(ctx, *record.Policy.Waiter)
	if err != nil || !gone {
		return nil
	}
	return &core.GoneWaiter{RequestID: id, Policy: record.Policy}
}

func talkNoticePolicy(ctx context.Context, timeout time.Duration, wait bool) core.NotificationPolicy {
	policy := core.NotificationPolicy{TimeoutMs: uint64(timeout.Milliseconds())}
	if wait {
		policy.Waiter = ownNoticeProcess(ctx)
	}
	policy.DeadlineMs = uint64(wallClock{}.NowMs()) + policy.TimeoutMs
	return policy
}

func noticeSuffix(outcome string) string {
	if outcome == "" {
		return ""
	}
	return "; originator notification " + outcome
}

func (app application) notifyClaimedHint(ctx context.Context, root home.Root, hint *core.OriginatorHint, stderr io.Writer) string {
	if hint == nil {
		return ""
	}
	notices, _ := app.requests.(ports.RequestNoticeService)
	batches, _ := app.requests.(ports.ReplyNoticeBatchStore)
	if notices == nil || batches == nil {
		return string(core.WakeUnavailable)
	}
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()

	admitted, err := batches.DivertClaimedHint(work, *hint)
	if err != nil || admitted != core.ReplyNoticeAdmitted {
		return string(core.WakeUnavailable)
	}

	target, err := app.noticeTarget(work, hint.OriginatorID, "")
	if err != nil || target.Binding == nil {
		return settleNoticeHint(work, notices, *hint, core.WakeUnavailable)
	}
	var person bool
	if hint.Kind == core.HintReply {
		person, err = app.identityIsPerson(work, hint.RecipientID)
		if err != nil {
			return settleNoticeHint(work, notices, *hint, core.WakeUnavailable)
		}
	}
	if hint.Kind == core.HintReply && !person && !app.noticeChannelOrUnknown(work, root, target) {
		window, quiet, err := loadNotificationSettings(root)
		if err != nil {
			return settleNoticeHint(work, notices, *hint, core.WakeUnavailable)
		}
		if window != 0 || quiet != 0 {
			preview := app.noticeText(work, notices, hint.RequestID, hint.RecipientID, false).Line()
			batch, err := batches.QueueReplyNotice(work, core.ReplyNoticeQueue{
				Hint: *hint, BindingID: target.Binding.ID, Text: preview, WindowMs: window, QuietMs: quiet,
			})
			if err != nil {
				return settleNoticeHint(work, notices, *hint, core.WakeUnavailable)
			}
			if err := scheduleReplyNoticeBatch(work, root, batches, batch); err != nil && stderr != nil {
				_ = warn(stderr, fmt.Sprintf("Reply notice queued but worker unavailable: %s; inspect %s result %s.", err.Error(), flavor.Binary, hint.RequestID))
			}
			return "queued"
		}
	}
	if !person && app.holdDirectNotice(work, root, target, core.DirectNotice{RecipientID: hint.OriginatorID, RequestID: hint.RequestID, Hint: hint}, stderr) {
		return "queued"
	}
	text := app.noticeText(work, notices, hint.RequestID, hint.RecipientID, hint.Kind == core.HintReply)
	registered, fallback := text.Channel(), text.Paste()
	if hint.Kind == core.HintTimeout {
		registered = text.Timeout(hint.TimeoutMs)
		fallback = registered
	}

	// This checks only Digest after the final may have raced a timeout claim.
	// Without an exact matching admission no input is attempted.
	admitted, err = batches.DivertClaimedHint(work, *hint)
	if err != nil || admitted != core.ReplyNoticeAdmitted {
		return string(core.WakeUnavailable)
	}
	outcome := app.sendRegisteredNotice(work, root, target, registered)
	var state core.WakeState
	if outcome == channel.SendUnsupported {
		state = app.pasteNotice(work, root, target, fallback)
	} else {
		state = channelNoticeState(outcome)
	}
	return settleNoticeHint(work, notices, *hint, state)
}

// holdDirectNotice gives a seat whose prompt hook works the notice as a
// checklist item and wakes it once when idle. A busy seat reads it at its turn
// end. False means nothing was held, and the caller types the text.
func (app application) holdDirectNotice(ctx context.Context, root home.Root, target delivery.PasteTarget, notice core.DirectNotice, stderr io.Writer) bool {
	batches, _ := app.requests.(ports.ReplyNoticeBatchStore)
	if batches == nil {
		return false
	}
	held, err := app.holdAndWake(ctx, root, target, func() (bool, error) { return batches.HoldDirectNotice(ctx, notice) })
	if held && err != nil && stderr != nil {
		_ = warn(stderr, fmt.Sprintf("Could not wake %s: %s. The message waits for its next turn end.", target.Identity.ID, err))
	}
	return held
}

// holdAndWake reports whether the hold committed. An error with a hold is a
// failed wake: the items stay held, so nothing may be typed instead.
func (app application) holdAndWake(ctx context.Context, root home.Root, target delivery.PasteTarget, hold func() (bool, error)) (bool, error) {
	if target.Binding == nil {
		return false, nil
	}
	if enrolled, err := channel.EnrolledDriver(root, target.Binding.ID); err != nil || enrolled != "" {
		return false, nil
	}
	if held, err := hold(); err != nil || !held {
		return false, err
	}
	return true, app.flushIdleDigest(ctx, root, target.Identity, target.Binding, target.Pane, 500*time.Millisecond)
}

func settleNoticeHint(ctx context.Context, notices ports.RequestNoticeService, hint core.OriginatorHint, state core.WakeState) string {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if err := notices.SettleHint(finish, hint, state); err != nil {
		return string(core.WakeUncertain)
	}
	return string(state)
}

func (app application) identityIsPerson(ctx context.Context, id *core.IdentityID) (bool, error) {
	if id == nil {
		return false, nil
	}
	var person bool
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		metadata, err := tx.Identities().ReadMetadata(*id)
		if errors.Is(err, core.ErrIdentityInactive) {
			return nil
		}
		person = metadata["user"] == "true"
		return err
	})
	return person, err
}

func (app application) noticeTarget(ctx context.Context, id core.IdentityID, expected core.BindingID) (delivery.PasteTarget, error) {
	identity, binding, err := app.sendNowRecipient(ctx, id)
	if err != nil || identity == nil || binding == nil || binding.Server.Host == "" ||
		binding.Session.RuntimeState == "ended" || binding.Session.PlainProgram != nil ||
		expected != "" && expected != binding.ID {
		return delivery.PasteTarget{}, err
	}
	return delivery.PasteTarget{
		Identity: *identity, Binding: binding, Pane: ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID},
	}, nil
}

func (app application) noticeChannelOrUnknown(ctx context.Context, root home.Root, target delivery.PasteTarget) bool {
	var runner ports.Process = process.Runner{}
	if target.Binding.Server.Host == "tmux" {
		if app.tmux == nil {
			return true
		}
		client, err := app.tmux()
		if err != nil {
			return true
		}
		runner = client.Process
	}
	binding := target.Binding
	enrolled, err := channel.ReplyNoticeEnrollment(ctx, runner, root, channel.PaneAddress{
		Server: binding.Server, PaneID: binding.PaneID, PanePID: binding.PanePID,
	}, binding.ID)
	return err != nil || enrolled
}

func (app application) sendRegisteredNotice(ctx context.Context, root home.Root, target delivery.PasteTarget, text string) channel.SendOutcome {
	if !app.noticeTargetMatches(ctx, target) {
		return channel.SendDenied
	}
	if target.Binding.Server.Host != "tmux" {
		return app.sendNonTmuxRegisteredNotice(ctx, root, target, text)
	}
	for _, send := range []func(context.Context, home.Root, delivery.PasteTarget, string) channel.SendResult{
		app.live.codexSend, app.live.claudeSend,
	} {
		if send != nil {
			if result := send(ctx, root, target, text); result.Outcome != channel.SendUnsupported {
				return result.Outcome
			}
		}
	}
	return channel.SendUnsupported
}

func (app application) sendNonTmuxRegisteredNotice(ctx context.Context, root home.Root, target delivery.PasteTarget, text string) channel.SendOutcome {
	binding := *target.Binding
	enrolled, err := channel.EnrolledDriver(root, binding.ID)
	if err != nil {
		return channel.SendDenied
	}
	if enrolled != core.DriverClaude && enrolled != core.DriverCodex {
		return channel.SendUnsupported
	}
	runner := process.Runner{}
	var probe core.EndpointProbe
	if binding.Server.Host == "pty" {
		member, err := pty.ReadTerminalState(ctx, root, target.Identity, binding)
		if err != nil || member.Paused || member.Ended != nil || member.Shell {
			return channel.SendDenied
		}
		probe = member.Probe
	} else {
		probe = sendNowExternalProbe(ctx, root, runner, binding)
	}
	state, pane := core.EvaluateBinding(target.Identity, &binding, probe)
	if state != core.BindingActive || pane.Incarnation == nil || binding.PaneIncarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation {
		return channel.SendDenied
	}
	switch enrolled {
	case core.DriverClaude:
		return channel.SendClaude(ctx, runner, channel.ClaudeDelivery{
			Root: root, Identity: target.Identity, Binding: binding, Probe: probe, Content: text,
		}).Outcome
	case core.DriverCodex:
		return channel.SendCodex(ctx, runner, channel.CodexDelivery{
			Root: root, Identity: target.Identity, Binding: binding, Probe: probe, Content: text, Build: Version,
		}).Outcome
	default:
		return channel.SendUnsupported
	}
}

func channelNoticeState(outcome channel.SendOutcome) core.WakeState {
	switch outcome {
	case channel.SendQueued:
		return core.WakeSent
	case channel.SendUncertain, channel.SendUnacknowledged:
		return core.WakeUncertain
	default:
		return core.WakeUnavailable
	}
}

func (app application) pasteNotice(ctx context.Context, root home.Root, target delivery.PasteTarget, text string) core.WakeState {
	if target.Binding.Server.Host != "tmux" {
		return app.pasteNonTmuxNotice(ctx, root, target, text)
	}
	return app.pasteNoticeVia(ctx, root, target, text, app.live.deliverOutcome)
}

func (app application) pasteBatchNotice(ctx context.Context, root home.Root, target delivery.PasteTarget, text string) core.WakeState {
	if target.Binding.Server.Host != "tmux" {
		return app.pasteNonTmuxNotice(ctx, root, target, text)
	}
	return app.pasteNoticeVia(ctx, root, target, text, app.deliverBatchNotice)
}

func (app application) pasteNonTmuxNotice(ctx context.Context, root home.Root, target delivery.PasteTarget, text string) core.WakeState {
	if !app.noticeTargetMatches(ctx, target) {
		return core.WakeUnavailable
	}
	runner := process.Runner{}
	binding := *target.Binding
	enrolled, err := channel.ReplyNoticeEnrollment(ctx, runner, root, channel.PaneAddress{
		Server: binding.Server, PaneID: binding.PaneID, PanePID: binding.PanePID,
	}, binding.ID)
	if err != nil || enrolled {
		return core.WakeUnavailable
	}
	sending, cancel := context.WithTimeout(ctx, 8500*time.Millisecond)
	defer cancel()
	var outcome ports.DeliveryOutcome
	if binding.Server.Host == "pty" {
		if sendNowMemberRefusal(sending, root, target.Identity, binding) != "" || !app.noticeTargetMatches(sending, target) {
			return core.WakeUnavailable
		}
		outcome, err = pty.DeliverMember(sending, root, target.Identity, binding, delivery.PaneInputText(text), 500*time.Millisecond)
	} else {
		outcome, err = host.SendExternal(sending, root, runner, target.Identity, binding, delivery.PaneInputText(text), 500*time.Millisecond,
			func(ctx context.Context) bool {
				return app.noticeTargetMatches(ctx, target) && sendNowRuntimeReady(ctx, binding)
			})
	}
	switch {
	case outcome == ports.DeliveryDelivered && err == nil:
		return core.WakeSent
	case outcome == ports.DeliveryNotStarted:
		return core.WakeUnavailable
	default:
		return core.WakeUncertain
	}
}

func (app application) deliverBatchNotice(ctx context.Context, root home.Root, target delivery.PasteTarget, input ports.DeliveryInput) (ports.DeliveryOutcome, error) {
	if app.tmux == nil {
		return ports.DeliveryNotStarted, nil
	}
	client, err := app.tmux()
	if err != nil {
		return ports.DeliveryNotStarted, err
	}
	binding := target.Binding
	enrolled, err := channel.ReplyNoticeEnrollment(ctx, client.Process, root, channel.PaneAddress{
		Server: binding.Server, PaneID: binding.PaneID, PanePID: binding.PanePID,
	}, binding.ID)
	if err != nil || enrolled {
		return ports.DeliveryNotStarted, err
	}
	if tmux.LegacyReplyNoticeBinding(*binding) {
		active, err := client.ObserveLegacyReplyNotice(ctx, target.Identity, *binding)
		if err != nil || !active {
			return ports.DeliveryNotStarted, err
		}
	} else {
		probe, err := client.ProbeBinding(ctx, target.Pane)
		if err != nil {
			return ports.DeliveryNotStarted, err
		}
		state, pane := core.EvaluateBinding(target.Identity, binding, probe)
		if state != core.BindingActive || pane.Incarnation == nil || binding.PaneIncarnation == nil {
			return ports.DeliveryNotStarted, nil
		}
	}
	if !app.noticeTargetMatches(ctx, target) {
		return ports.DeliveryNotStarted, nil
	}
	return client.Deliver(ctx, target.Pane, input)
}

func (app application) pasteNoticeVia(ctx context.Context, root home.Root, target delivery.PasteTarget, text string,
	deliver func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (ports.DeliveryOutcome, error),
) core.WakeState {
	if !app.noticeTargetMatches(ctx, target) {
		return core.WakeUnavailable
	}
	submit, failure := app.liveSubmitPlan(ctx, target.Identity, *target.Binding, target.Pane, text, false)
	if failure != nil {
		return core.WakeUnavailable
	}
	sending, cancel := context.WithTimeout(ctx, 8500*time.Millisecond)
	defer cancel()
	outcome, err := deliver(sending, root, target, ports.DeliveryInput{
		Text: text, BeforeSubmit: 500 * time.Millisecond, Submit: submit,
	})
	switch {
	case outcome == ports.DeliveryDelivered && err == nil:
		return core.WakeSent
	case outcome == ports.DeliveryNotStarted:
		return core.WakeUnavailable
	default:
		return core.WakeUncertain
	}
}

func (app application) noticeTargetMatches(ctx context.Context, expected delivery.PasteTarget) bool {
	current, err := app.noticeTarget(ctx, expected.Identity.ID, expected.Binding.ID)
	return err == nil && current.Identity == expected.Identity && reflect.DeepEqual(current.Binding, expected.Binding)
}

// talkBindingProbe is the one scoped listing talk makes of a named tmux
// member's recorded server. It answers the loss that queues for the inbox
// (Live without the pane, or Dead), the live pane that resolution
// reconciles, and the error of a tmux command that failed, which is native
// target.rs resolve's endpoint error. A binding on another host, or a
// missing tmux client, proves nothing.
func (app application) talkBindingProbe(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
	if binding.Server.Host != "tmux" {
		return core.EndpointProbe{}, nil
	}
	if app.live.listing != nil {
		return app.live.listing(ctx, binding)
	}
	if app.tmux == nil {
		return core.EndpointProbe{}, nil
	}
	client, err := app.tmux()
	if err != nil {
		return core.EndpointProbe{}, nil
	}
	return client.ProbeBindings(ctx, binding.Server, []string{binding.PaneID})
}

func (app application) talkBindingLost(ctx context.Context, identity core.Identity, binding core.Binding) bool {
	probe, err := app.talkBindingProbe(ctx, binding)
	if err != nil {
		return false
	}
	state, _ := core.EvaluateBinding(identity, &binding, probe)
	return state == core.BindingEndpointLost
}

func (app application) scheduleRequestObserver(ctx context.Context, root home.Root, id core.RequestID) {
	if _, ok := app.requests.(ports.RequestNoticeService); !ok {
		return
	}
	log, err := requestObserverLog(id)
	if err == nil {
		err = startNoticeWorker(ctx, root, log, "__request-observer", string(id))
	}
	if err != nil && app.requestDiagnostics != nil {
		file, _ := app.requestDiagnostics.(*os.File)
		_ = clistyle.WriteWarning(app.requestDiagnostics, clistyle.DiagnosticTerminal(file, nil),
			fmt.Sprintf("Timeout notification unavailable (%s); the request is retained.", err.Error()),
			fmt.Sprintf("do not resend; inspect it with %s result %s", flavor.Binary, id))
	}
}

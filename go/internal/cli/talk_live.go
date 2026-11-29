package cli

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/gemini"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var errCodexChannelDelivery = errors.New("Codex message channel refused delivery")

type liveTalkHost struct {
	driver     func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (ports.Driver, error)
	capture    func(context.Context, ports.PaneRef, ports.CaptureOpts) (ports.Screen, error)
	deliver    func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (ports.DeliveryOutcome, error)
	codexSend  func(context.Context, home.Root, delivery.PasteTarget, string) channel.SendResult
	claudeSend func(context.Context, home.Root, delivery.PasteTarget, string) channel.SendResult
}

func systemLiveTalkHost(acquire func() (tmux.Client, error)) liveTalkHost {
	drivers := []ports.Driver{claude.Driver{}, codex.Driver{}, gemini.Driver{}}
	return liveTalkHost{
		driver: func(ctx context.Context, identity core.Identity, binding core.Binding, probe core.EndpointProbe) (ports.Driver, error) {
			client, err := acquire()
			if err != nil {
				return nil, err
			}
			observer := runtime.Observer{Process: client.Process}
			provider, err := observer.ProveBoundMain(ctx, identity, binding, probe)
			if err != nil {
				return nil, err
			}
			for _, driver := range drivers {
				if driver.Name() == provider.Name {
					return driver, nil
				}
			}
			return nil, nil
		},
		capture: func(ctx context.Context, pane ports.PaneRef, opt ports.CaptureOpts) (ports.Screen, error) {
			client, err := acquire()
			if err != nil {
				return ports.Screen{}, err
			}
			return client.Capture(ctx, pane, opt)
		},
		codexSend: func(ctx context.Context, root home.Root, target delivery.PasteTarget, text string) channel.SendResult {
			enrolled, err := channel.CodexEnrolled(root, target.Binding.ID)
			if err != nil {
				return channel.SendResult{Outcome: channel.SendDenied, Fault: channel.ChannelInvalidRecord}
			}
			if !enrolled {
				return channel.SendResult{Outcome: channel.SendUnsupported}
			}
			client, err := acquire()
			if err != nil {
				return channel.SendResult{Outcome: channel.SendDenied, Fault: channel.ChannelUnverifiable}
			}
			probe, err := client.ProbeBinding(ctx, target.Pane)
			if err != nil {
				return channel.SendResult{Outcome: channel.SendDenied, Fault: channel.ChannelUnverifiable}
			}
			return channel.SendCodex(ctx, client.Process, channel.CodexDelivery{
				Root: root, Identity: target.Identity, Binding: *target.Binding, Probe: probe, Content: text, Build: Version,
			})
		},
		claudeSend: func(ctx context.Context, root home.Root, target delivery.PasteTarget, text string) channel.SendResult {
			client, err := acquire()
			if err != nil {
				return channel.SendResult{Outcome: channel.SendDenied, Fault: channel.ChannelUnverifiable}
			}
			probe, err := client.ProbeBinding(ctx, target.Pane)
			if err != nil {
				return channel.SendResult{Outcome: channel.SendDenied, Fault: channel.ChannelUnverifiable}
			}
			return channel.SendClaude(ctx, client.Process, channel.ClaudeDelivery{
				Root: root, Identity: target.Identity, Binding: *target.Binding, Probe: probe, Content: text,
			})
		},
		deliver: func(ctx context.Context, root home.Root, target delivery.PasteTarget, input ports.DeliveryInput) (ports.DeliveryOutcome, error) {
			client, err := acquire()
			if err != nil {
				return ports.DeliveryNotStarted, err
			}
			outcome, _, err := delivery.GuardedPaste(ctx, client, client.Process, root, target, input)
			return outcome, err
		},
	}
}

// tryCodexChannel uses only fresh endpoint and enrollment evidence for a
// claimed request. Unsupported lets the caller check readiness for guarded paste.
func (host liveTalkHost) tryCodexChannel(ctx context.Context, root home.Root, target delivery.PasteTarget,
	text string,
) (outcome ports.DeliveryOutcome, handled bool, err error) {
	if target.Binding == nil || host.codexSend == nil {
		return ports.DeliveryNotStarted, false, nil
	}
	switch host.codexSend(ctx, root, target, text).Outcome {
	case channel.SendQueued:
		return ports.DeliveryDelivered, true, nil
	case channel.SendUnsupported:
		return ports.DeliveryNotStarted, false, nil
	case channel.SendUncertain, channel.SendUnacknowledged:
		return ports.DeliveryUncertain, true, nil
	default:
		return ports.DeliveryNotStarted, true, errCodexChannelDelivery
	}
}

func (host liveTalkHost) deliverLiveInput(ctx context.Context, root home.Root, target delivery.PasteTarget,
	input ports.DeliveryInput, driver ports.Driver,
) (ports.DeliveryOutcome, error) {
	if driver != nil && driver.Name() == "codex" {
		if outcome, handled, err := host.tryCodexChannel(ctx, root, target, input.Text); handled {
			return outcome, err
		}
	}
	return host.deliver(ctx, root, target, input)
}

func (app application) liveDriver(ctx context.Context, recipient core.Identity, binding core.Binding, pane ports.PaneRef) (ports.Driver, *output.Failure) {
	unready := &output.Failure{
		Code: "DELIVERY_PREPARATION_FAILED", Message: "Recipient readiness could not be verified; the request was not delivered live.", Status: 1,
	}
	if app.caller.probe == nil || app.live.driver == nil || app.live.capture == nil || app.live.deliver == nil {
		return nil, unready
	}
	probe, err := app.caller.probe(ctx, pane)
	if err != nil || probe.State != core.EndpointProbeLive {
		return nil, &output.Failure{Code: "RECONCILIATION_FAILED", Message: "Could not verify the recipient's tmux endpoint.", Status: 1}
	}
	state, observed := core.EvaluateBinding(recipient, &binding, probe)
	if state != core.BindingActive || binding.PaneIncarnation == nil || observed.Incarnation == nil {
		return nil, &output.Failure{Code: "RECONCILIATION_FAILED", Message: "The recipient's recorded binding did not match the verified pane.", Status: 1}
	}
	if binding.Session.PlainProgram != nil {
		return nil, &output.Failure{Code: "RECIPIENT_NOT_AGENT", Message: "The target is running a plain program, not an agent.", Status: 1}
	}
	driver, err := app.live.driver(ctx, recipient, binding, probe)
	if err != nil || driver == nil {
		return nil, unready
	}
	screen, err := app.live.capture(ctx, pane, ports.CaptureOpts{})
	if err != nil || screen.Pane != pane {
		return nil, unready
	}
	switch driver.Classify(screen) {
	case ports.DriverIdle:
		return driver, nil
	case ports.DriverPrompt:
		return nil, &output.Failure{Code: "DELIVERY_AWAITING_APPROVAL", Message: "The recipient is waiting on an approval prompt. No message was delivered live.", Status: 1}
	default:
		return nil, unready
	}
}

func (app application) liveTalk(ctx context.Context, plan talkPlan, recipient core.Identity, binding core.Binding,
	req core.PrepareRequest, sender string,
) output.Report {
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	return app.deliverTalk(ctx, plan, delivery.PasteTarget{Pane: pane, Binding: &binding, Identity: recipient}, req, sender)
}

func (app application) deliverTalk(ctx context.Context, plan talkPlan, target delivery.PasteTarget,
	req core.PrepareRequest, sender string,
) (result output.Report) {
	prepared, err := app.requests.Prepare(ctx, req)
	if err != nil {
		return talkFailure(err)
	}
	report := talkReport{RequestID: prepared.RequestID, Target: plan.target, Pane: target.Pane.PaneID}
	if target.Binding != nil {
		recipient := target.Identity
		report.Identity = &output.TargetIdentity{Name: string(recipient.Name), CanonicalName: recipient.CanonicalName}
		if prepared.DigestUntilMs != nil {
			return report.heldByDigest(*prepared.DigestUntilMs, recipient.ID, uint64(wallClock{}.NowMs()))
		}
	}
	if req.Wait {
		defer func() { app.releaseTalkWait(ctx, prepared, report, &result) }()
	}
	deadline := time.Now().Add(plan.timeout)
	if err := app.requests.BeginSend(ctx, prepared.AttemptID); err != nil {
		return report.observerFailure("REQUEST_STATE_ERROR", "Could not begin request delivery.", 1)
	}

	// Settle before observing the reply. A refusal before the transport
	// starts is proven-unsent; a possible handoff is never replayed.
	settled := false
	settle := func(outcome core.Settlement) *output.Failure {
		settled = true
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := app.requests.Settle(cleanup, prepared.AttemptID, outcome); err != nil {
			failure := report.observerFailure("REQUEST_STATE_ERROR", "Could not settle request delivery. Inspect before retrying.", 1)
			if outcome != core.SettlementDefinitelyFailed {
				failure.Request.DeliveryState = "uncertain"
			}
			return failure
		}
		return nil
	}
	defer func() {
		if !settled {
			if failure := settle(core.SettlementDefinitelyFailed); failure != nil {
				result = failure
			}
		}
	}()

	if failure := talkObserverState(ctx, plan, report, deadline); failure != nil {
		return failure
	}
	if target.Binding != nil {
		var current *core.Binding
		err = app.store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			current, err = tx.Bindings().FindByIdentity(target.Identity.ID)
			return err
		})
		if err != nil || !reflect.DeepEqual(current, target.Binding) {
			return report.observerFailure("DELIVERY_PREPARATION_FAILED", "The recipient's binding changed before delivery. No message was delivered live.", 1)
		}
	}
	if failure := talkObserverState(ctx, plan, report, deadline); failure != nil {
		return failure
	}

	frame := output.RequestFrame(plan.message, sender, string(prepared.RequestID), string(prepared.Receipt), nil)
	sendCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	delivered, handled, err := app.live.tryCodexChannel(sendCtx, plan.root, target, frame)
	var claudeFault channel.SendFault
	if !handled && target.Binding != nil && app.live.claudeSend != nil {
		result := app.live.claudeSend(sendCtx, plan.root, target, frame)
		switch result.Outcome {
		case channel.SendUnsupported:
		case channel.SendQueued:
			delivered, handled = ports.DeliveryDelivered, true
		case channel.SendUnacknowledged:
			report.DeliveryState = "uncertain"
			delivered, handled = ports.DeliveryUncertain, true
		case channel.SendUncertain:
			delivered, handled = ports.DeliveryUncertain, true
		default:
			delivered, handled, claudeFault = ports.DeliveryNotStarted, true, result.Fault
		}
	}
	stop()
	if !handled {
		input := ports.DeliveryInput{Text: frame, BeforeSubmit: plan.pasteDelay}
		if target.Binding != nil {
			driver, failure := app.liveDriver(ctx, target.Identity, *target.Binding, target.Pane)
			if failure != nil {
				return report.observerFailure(failure.Code, failure.Message, failure.Status)
			}
			input.Submit = driver.SubmitPlan(frame)
		}
		if app.live.deliver == nil {
			return report.observerFailure("DELIVERY_PREPARATION_FAILED", "No message was delivered live.", 1)
		}
		if failure := talkObserverState(ctx, plan, report, deadline); failure != nil {
			return failure
		}
		sendCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second+plan.pasteDelay)
		delivered, err = app.live.deliver(sendCtx, plan.root, target, input)
		stop()
	}
	if delivered == ports.DeliveryDelivered && err != nil {
		delivered = ports.DeliveryUncertain
	}
	switch delivered {
	case ports.DeliveryDelivered:
		if failure := settle(core.SettlementSent); failure != nil {
			return failure
		}
		report.Status = "sent"
		if plan.detach {
			return report
		}
		return app.observeTalk(ctx, plan, prepared, report, deadline)
	case ports.DeliveryUncertain:
		if failure := settle(core.SettlementUncertain); failure != nil {
			return failure
		}
		if report.DeliveryState == "uncertain" {
			report.Status = "sent"
			if plan.detach {
				return report
			}
			return app.observeTalk(ctx, plan, prepared, report, deadline)
		}
		failure := report.observerFailure("DELIVERY_UNCERTAIN", "The request may have reached the pane. Inspect before retrying.", 1)
		failure.Request.DeliveryState = "uncertain"
		return failure
	default:
		if failure := settle(core.SettlementDefinitelyFailed); failure != nil {
			return failure
		}
		failure := report.observerFailure("DELIVERY_PREPARATION_FAILED", "No message was delivered live.", 1)
		if errors.Is(err, errCodexChannelDelivery) {
			failure = report.observerFailure("DELIVERY_CHANNEL_UNAVAILABLE", "The recipient's message channel is unavailable. No message was delivered live.", 1)
		}
		if claudeFault != "" {
			code, message := claudeTalkFault(claudeFault)
			failure = report.observerFailure(code, message, 1)
		}
		failure.Request.DeliveryState = "not_delivered"
		return failure
	}
}

func claudeTalkFault(fault channel.SendFault) (code, message string) {
	switch fault {
	case channel.ChannelNotReady:
		return "CHANNEL_NOT_READY", "The session opted into a message channel that is not ready. Nothing was sent and nothing was pasted."
	case channel.ChannelUnreachable:
		return "CHANNEL_UNREACHABLE", "The session opted into a message channel that is not reachable. Nothing was sent and nothing was pasted."
	case channel.ChannelStale:
		return "CHANNEL_ENROLLMENT_ENDED", "The session's message-channel enrollment belongs to a launch that has ended. Nothing was sent and nothing was pasted."
	default:
		return "DELIVERY_PREPARATION_FAILED", "The recipient's message channel refused delivery. Nothing was sent and nothing was pasted."
	}
}

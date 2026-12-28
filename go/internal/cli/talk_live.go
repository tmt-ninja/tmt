package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/gemini"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var errCodexChannelDelivery = errors.New("Codex message channel refused delivery")

// codexChannelRefusal carries the Codex channel's fault to talk's failure,
// which native classifies like Claude's (delivery.rs runtime_failure and
// ChannelFault::error_code).
type codexChannelRefusal struct{ fault channel.SendFault }

func (codexChannelRefusal) Error() string { return errCodexChannelDelivery.Error() }

func (codexChannelRefusal) Is(target error) bool { return target == errCodexChannelDelivery }

type liveTalkHost struct {
	runtimeLiveness func(context.Context, core.ProcessIncarnation) (runtime.State, error)
	replacement     func(context.Context, uint64, core.DriverName) (core.ProcessIncarnation, error)
	launchChild     func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (bool, error)
	driver          func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (ports.Driver, error)
	capture         func(context.Context, ports.PaneRef, ports.CaptureOpts) (ports.Screen, error)
	checkPaste      func(context.Context, home.Root, delivery.PasteTarget) error
	deliver         func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (talkPaste, error)
	codexSend       func(context.Context, home.Root, delivery.PasteTarget, string) channel.SendResult
	claudeSend      func(context.Context, home.Root, delivery.PasteTarget, string) channel.SendResult
	// listing replaces the tmux client's scoped ProbeBindings in tests.
	listing func(context.Context, core.Binding) (core.EndpointProbe, error)
	// hostProbe replaces the status read of a binding on another host.
	hostProbe func(context.Context, home.Root, core.Identity, core.Binding) core.EndpointProbe
	// hostSnapshot replaces resolution's snapshot of a non-tmux host.
	hostSnapshot func(context.Context, home.Root, core.Binding) (core.EndpointProbe, error)
}

// liveInputDriver resolves a proved main provider against native's runtime
// registry (RuntimeRegistry::first_party), not a fixed list. A provider Go has
// a screen classifier for keeps it; any other registered runtime (Pi, Agy)
// gets native host::driver::send's input, which types once the runtime is
// verified and reads no screen state.
func liveInputDriver(classified []ports.Driver, provider string) ports.Driver {
	for _, driver := range classified {
		if driver.Name() == provider {
			return driver
		}
	}
	if core.DriverName(provider).HasNativeResumeRuntime() {
		return nativeInputDriver{name: provider}
	}
	return nil
}

// nativeInputDriver is native host::driver::send for a runtime with no screen
// rules: delivery waits only on the verified runtime, then pastes and
// submits with Enter, as host input does.
type nativeInputDriver struct{ name string }

func (d nativeInputDriver) Name() string { return d.name }

func (d nativeInputDriver) LaunchCommand(ports.AgentLaunch) (ports.ProcessSpec, error) {
	return ports.ProcessSpec{}, fmt.Errorf("%s input driver does not launch", d.name)
}

// Classify reports Idle because native input reads no screen state; the
// runtime verification before it is the only gate.
func (nativeInputDriver) Classify(ports.Screen) ports.DriverState { return ports.DriverIdle }

func (nativeInputDriver) SubmitPlan(string) []ports.KeyStep { return drivers.Enter() }

func systemLiveTalkHost(acquire func() (tmux.Client, error)) liveTalkHost {
	drivers := []ports.Driver{claude.Driver{}, codex.Driver{}, gemini.Driver{}}
	return liveTalkHost{
		runtimeLiveness: func(ctx context.Context, incumbent core.ProcessIncarnation) (runtime.State, error) {
			if incumbent.PID == 0 || incumbent.PID > math.MaxInt32 {
				return runtime.Unknown, nil
			}
			pid := int(incumbent.PID)
			observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, pid)
			return observed.Match(runtime.Incarnation{PID: pid, Start: incumbent.StartIdentity}), err
		},
		replacement: (runtime.Observer{Process: process.Runner{}}).ObserveReplacement,
		launchChild: func(ctx context.Context, identity core.Identity, binding core.Binding, probe core.EndpointProbe) (bool, error) {
			client, err := acquire()
			if err != nil {
				return false, err
			}
			return (runtime.Observer{Process: client.Process}).ProveBoundLaunchChild(ctx, identity, binding, probe)
		},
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
			return liveInputDriver(drivers, provider.Name), nil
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
		checkPaste: func(ctx context.Context, root home.Root, target delivery.PasteTarget) error {
			client, err := acquire()
			if err != nil {
				return err
			}
			_, err = delivery.CheckPasteTarget(ctx, snapshotPasteHost{client}, client.Process, root, target)
			return err
		},
		deliver: func(ctx context.Context, root home.Root, target delivery.PasteTarget, input ports.DeliveryInput) (talkPaste, error) {
			client, err := acquire()
			if err != nil {
				return talkPaste{Outcome: ports.DeliveryNotStarted}, err
			}
			outcome, skipped, err := delivery.GuardedPaste(ctx, snapshotPasteHost{client}, client.Process, root, target, input)
			return talkPaste{Outcome: outcome, Unattributed: skipped}, err
		},
	}
}

// talkPaste is one guarded paste's result: its outcome and the channel
// records no driver could attribute to any pane (native delivery.rs
// guarded_paste's unattributed), which only talk names.
type talkPaste struct {
	Outcome      ports.DeliveryOutcome
	Unattributed []string
}

// deliverOutcome is a paste whose unattributed records are not reported:
// every deliver user but talk, as native's other send callers.
func (h liveTalkHost) deliverOutcome(ctx context.Context, root home.Root, target delivery.PasteTarget,
	input ports.DeliveryInput,
) (ports.DeliveryOutcome, error) {
	pasted, err := h.deliver(ctx, root, target, input)
	return pasted.Outcome, err
}

// warnUnattributedRecord is native talk_command.rs warn_unattributed_record:
// a channel record that names no pane protects and blocks nothing.
func warnUnattributedRecord(record string) {
	_ = clistyle.WriteWarning(os.Stderr, outputTerminal(os.Stderr),
		"Skipped channel record "+record+": it names no pane, so it cannot protect or block this one.",
		"delete it if its session is gone")
}

// snapshotPasteHost is talk's paste boundary: native host::driver::send
// observes the recipient's pane through the endpoint snapshot (server
// identity, one scoped list-panes) right before input.
type snapshotPasteHost struct{ tmux.Client }

func (h snapshotPasteHost) ProbeBinding(ctx context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
	return h.SnapshotPane(ctx, pane)
}

// tryCodexChannel uses only fresh endpoint and enrollment evidence for a
// claimed request. Unsupported lets the caller check readiness for guarded paste.
func (host liveTalkHost) tryCodexChannel(ctx context.Context, root home.Root, target delivery.PasteTarget,
	text string,
) (outcome ports.DeliveryOutcome, handled bool, err error) {
	if target.Binding == nil || host.codexSend == nil {
		return ports.DeliveryNotStarted, false, nil
	}
	result := host.codexSend(ctx, root, target, text)
	switch result.Outcome {
	case channel.SendQuestion:
		return ports.DeliveryNotStarted, true, delivery.ErrMemberQuestion
	case channel.SendQueued:
		return ports.DeliveryDelivered, true, nil
	case channel.SendUnsupported:
		return ports.DeliveryNotStarted, false, nil
	case channel.SendUncertain, channel.SendUnacknowledged:
		return ports.DeliveryUncertain, true, nil
	default:
		return ports.DeliveryNotStarted, true, codexChannelRefusal{result.Fault}
	}
}

// liveDriverForInput proves the recipient's endpoint and runtime and picks the
// driver whose submit plan types the message. Like native host::driver::send
// (host/driver.rs:293-325), delivery checks presence and the recorded
// runtime only; screen classifies only when the caller asks for it.
func (app application) liveDriverForInput(ctx context.Context, recipient core.Identity, binding core.Binding, pane ports.PaneRef,
	passthrough, classify bool,
) (ports.Driver, *output.Failure) {
	unready := &output.Failure{
		Code: "DELIVERY_PREPARATION_FAILED", Message: "Recipient readiness could not be verified; the request was not delivered live.", Status: 1,
	}
	if app.caller.probe == nil || app.live.driver == nil || classify && app.live.capture == nil || app.live.deliver == nil {
		return nil, unready
	}
	// Native host::driver::send observes the recipient's pane through the
	// endpoint snapshot (show-options, one scoped list-panes) before input.
	observe := app.caller.snapshot
	if observe == nil {
		observe = app.caller.probe
	}
	probe, err := observe(ctx, pane)
	if err != nil || probe.State != core.EndpointProbeLive {
		// An endpoint/status failure precedes transport: native
		// send_messages maps NotSent(Evidence) to Delivery::Unavailable.
		return nil, unready
	}
	state, observed := core.EvaluateBinding(recipient, &binding, probe)
	if state != core.BindingActive || binding.PaneIncarnation == nil || observed.Incarnation == nil {
		return nil, &output.Failure{Code: "RECONCILIATION_FAILED", Message: "The recipient's recorded binding did not match the verified pane.", Status: 1}
	}
	if binding.Session.PlainProgram != nil {
		return nil, &output.Failure{Code: "RECIPIENT_NOT_AGENT", Message: "The target is running a plain program, not an agent.", Status: 1}
	}
	driver, err := app.live.driver(ctx, recipient, binding, probe)
	if err != nil {
		return nil, unready
	}
	var owned bool
	if driver == nil && !passthrough {
		driver = app.provePlainLaunchInput(ctx, recipient, binding, probe)
		owned = driver != nil
	}
	if driver == nil {
		return nil, unready
	}
	if !classify {
		return driver, nil
	}
	screen, err := app.live.capture(ctx, pane, ports.CaptureOpts{})
	if err != nil || screen.Pane != pane {
		return nil, unready
	}
	stateAfterCapture := driver.Classify(screen)
	switch {
	case stateAfterCapture == ports.DriverIdle || passthrough && stateAfterCapture == ports.DriverBusy || owned && stateAfterCapture == ports.DriverUnknown:
		return driver, nil
	case stateAfterCapture == ports.DriverPrompt:
		return nil, &output.Failure{Code: "DELIVERY_AWAITING_APPROVAL", Message: "The recipient is waiting on an approval prompt. No message was delivered live.", Status: 1}
	default:
		return nil, unready
	}
}

// channelUnsupportedKey marks a talk delivery whose channel routes all
// answered Unsupported (never opted in, or the enrollment is not
// applicable): native then takes the baseline host input
// (host/driver.rs send :295-319) whatever the seat's channel preference.
type channelUnsupportedKey struct{}

func withChannelUnsupported(ctx context.Context) context.Context {
	return context.WithValue(ctx, channelUnsupportedKey{}, true)
}

func channelAnsweredUnsupported(ctx context.Context) bool {
	answered, _ := ctx.Value(channelUnsupportedKey{}).(bool)
	return answered
}

// Native host input (host/driver.rs send, :293-325) verifies the recorded
// runtime, never its process name, so an exec that renamed the launched
// child keeps it. The current plain Claude or Codex preference selects its
// screen classifier only after proving the exact attached launch and child.
func (app application) provePlainLaunchInput(ctx context.Context, recipient core.Identity, binding core.Binding, probe core.EndpointProbe) ports.Driver {
	if app.store == nil || app.live.launchChild == nil || binding.Session.RuntimeState != "running" ||
		binding.Session.Runtime == nil || binding.Session.LaunchOwner == nil {
		return nil
	}
	var snapshot *core.ResumeSnapshot
	if err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		snapshot, err = tx.Bindings().ReadResume(recipient.ID)
		return err
	}); err != nil || snapshot == nil || snapshot.Identity != recipient || !reflect.DeepEqual(snapshot.PriorBinding, &binding) ||
		snapshot.PreferredDriver == nil {
		return nil
	}
	var driver ports.Driver
	switch *snapshot.PreferredDriver {
	case core.DriverClaude:
		// A channel Claude is delivered through its channel, never typed,
		// unless that channel answered Unsupported for this delivery.
		if snapshot.PreferredChannel == nil || *snapshot.PreferredChannel && !channelAnsweredUnsupported(ctx) {
			return nil
		}
		driver = claude.Driver{}
	case core.DriverCodex:
		// An enrolled Codex took its channel route before readiness; one
		// whose channel answered Unsupported takes host input, as native.
		if snapshot.PreferredChannel != nil && *snapshot.PreferredChannel && !channelAnsweredUnsupported(ctx) {
			return nil
		}
		driver = codex.Driver{}
	default:
		return nil
	}
	if verified, err := app.live.launchChild(ctx, recipient, binding, probe); err != nil || !verified {
		return nil
	}
	return driver
}

// A named pane without any managed runtime evidence uses native host input.
// GuardedPaste still re-proves its binding and excludes channel enrollment.
func (app application) liveSubmitPlan(ctx context.Context, recipient core.Identity, binding core.Binding, pane ports.PaneRef, text string, passthrough bool) ([]ports.KeyStep, *output.Failure) {
	session := binding.Session
	if session.RuntimeState == "unknown" && session.Runtime == nil && session.LaunchOwner == nil && session.PlainProgram == nil {
		return nil, nil
	}
	driver, failure := app.liveDriverForInput(ctx, recipient, binding, pane, passthrough, false)
	if failure != nil {
		return nil, failure
	}
	return driver.SubmitPlan(text), nil
}

func (app application) deliverTalk(ctx context.Context, plan talkPlan, target delivery.PasteTarget,
	req core.PrepareRequest, sender string,
) (result output.Report) {
	prepared, err := app.requests.Prepare(ctx, req)
	if err != nil {
		return talkFailure(err)
	}
	app.warnTalkOverlap(plan, prepared)
	report := talkReport{RequestID: prepared.RequestID, Target: plan.target, Pane: target.Pane.PaneID, RequestedPriority: plan.priority, Priority: prepared.Priority}
	if target.Binding != nil {
		recipient := target.Identity
		report.Identity = &output.TargetIdentity{Name: string(recipient.Name), CanonicalName: recipient.CanonicalName}
		if prepared.DigestUntilMs != nil {
			return report.heldByDigest(*prepared.DigestUntilMs, recipient.ID, uint64(wallClock{}.NowMs()))
		}
	}
	if req.Wait {
		defer func() { app.releaseTalkWait(ctx, plan.root, prepared, report, &result) }()
	}
	// Settle before observing the reply. A refusal before the transport
	// starts is proven-unsent; a possible handoff is never replayed.
	settled := false
	settle := func(outcome core.Settlement) *output.Failure {
		settled = true
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := app.requests.Settle(cleanup, prepared.AttemptID, outcome); err != nil {
			// Native state_error(error, possible_delivery) sets no delivery state.
			return report.stateFailure(plan.root, err, outcome != core.SettlementDefinitelyFailed)
		}
		return nil
	}
	if notices, ok := app.requests.(ports.RequestNoticeService); ok && req.Originator.IdentityID != nil {
		if err := notices.EnableNotifications(ctx, prepared.RequestID, talkNoticePolicy(ctx, plan.timeout, req.Wait)); err != nil {
			if failure := settle(core.SettlementDefinitelyFailed); failure != nil {
				return failure
			}
			return report.stateFailure(plan.root, err, false)
		}
	}
	deadline := time.Now().Add(plan.timeout)
	if err := app.requests.BeginSend(ctx, prepared.AttemptID); err != nil {
		return report.stateFailure(plan.root, err, false)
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
		if err != nil {
			return report.stateFailure(plan.root, err, false)
		}
		if !reflect.DeepEqual(current, target.Binding) {
			// Native has no "binding changed" refusal: a recipient that is
			// no longer the prepared one is not eligible for the wake
			// (talk_command.rs :402-404, :446), Delivery::Unavailable.
			return talkChannelFailure(&report, "", nil)
		}
	}
	if failure := talkObserverState(ctx, plan, report, deadline); failure != nil {
		return failure
	}

	frame := output.RequestFrame(plan.message, sender, string(prepared.RequestID), string(prepared.Receipt), nil)
	outcome, failure := app.sendTalkFrame(ctx, plan, target, &report, frame, deadline)
	switch outcome {
	case ports.DeliveryDelivered:
		if failure := settle(core.SettlementSent); failure != nil {
			return failure
		}
	case ports.DeliveryUncertain:
		if failure := settle(core.SettlementUncertain); failure != nil {
			return failure
		}
	default:
		if failure := settle(core.SettlementDefinitelyFailed); failure != nil {
			return failure
		}
		failure = app.pausedInShell(ctx, plan, &report, target, failure)
	}
	return app.afterTalkInput(ctx, plan, prepared, report, deadline, outcome, failure)
}

// pausedInShell answers a message that did not reach an agent which somebody
// suspended with Ctrl-Z: only fg in its own shell lets it go on.
// Any other failure stays as it is.
func (app application) pausedInShell(ctx context.Context, plan talkPlan, report *talkReport, target delivery.PasteTarget, unsent *output.Failure) *output.Failure {
	binding := target.Binding
	if unsent == nil || plan.passthrough || binding == nil || binding.Server.Host == "pty" || binding.Session.Runtime == nil || binding.Session.Runtime.PID > math.MaxInt32 {
		return unsent
	}
	agent := runtime.Incarnation{PID: int(binding.Session.Runtime.PID), Start: binding.Session.Runtime.StartIdentity}
	if !(runtime.Observer{Process: process.Runner{}}).SuspendedInShell(ctx, agent) {
		return unsent
	}
	name := target.Identity.Name
	failure := report.failure("MEMBER_PAUSED", string(name)+" is paused. The request is queued.", 1)
	failure.Suggestion = "Go to it and type fg: " + newBindingCLI(app.store, app.caller.lookup).reachCommand(name, *binding) + " · " + report.inspection()
	return failure
}

// A named inbox attempt stays queued while the one-shot wake owns delivery.
// A successful wake acknowledges the same incoming revision it published.
func (app application) deliverQueuedTalk(ctx context.Context, plan talkPlan, target delivery.PasteTarget,
	prepared core.PreparedRequest, report talkReport, wait bool, sender string,
) (result output.Report) {
	if wait {
		defer func() { app.releaseTalkWait(ctx, plan.root, prepared, report, &result) }()
	}
	deadline := time.Now().Add(plan.timeout)
	if failure := talkObserverState(ctx, plan, report, deadline); failure != nil {
		return failure
	}
	if !plan.passthrough && app.paneInMode(ctx, target) && app.holdDirectNotice(ctx, plan.root, target,
		core.DirectNotice{RecipientID: target.Identity.ID, RequestID: prepared.RequestID, PaneInMode: true}, app.requestDiagnostics) {
		return report.heldByScroll(target.Identity.ID)
	}
	query := core.ReleasedWakeQuery{RequestID: prepared.RequestID, RecipientID: target.Identity.ID, NoReply: plan.noReply}
	if !plan.passthrough && !plan.noReply {
		// Native talk_command.rs reads the recipient's current binding again
		// (delivery.rs receipt_window), not the binding it resolved earlier.
		_, current, err := app.sendNowRecipient(ctx, target.Identity.ID)
		if err != nil {
			return report.requestFailure(plan.root, err, false)
		}
		if window := piReceiptWindow(ctx, plan.root, current); window != nil {
			query.ReceiptDeadlineMs = window
			plan.piRequest = &channel.PiRequest{Attempt: string(prepared.AttemptID), Urgent: plan.urgent, DeadlineMs: window}
		}
	}
	var claim core.ReleasedWakeClaim
	var err error
	if plan.passthrough {
		claim, err = app.requests.(ports.PassthroughWaker).ClaimPassthroughWake(ctx, query.RequestID, query.RecipientID)
	} else {
		claim, err = app.requests.ClaimReleasedWake(ctx, query)
	}
	if err != nil {
		return report.requestFailure(plan.root, err, false)
	}
	if claim.MemberQuestion {
		return report.heldByQuestion(query.RecipientID)
	}
	if claim.DigestUntilMs != nil {
		return report.heldByDigest(*claim.DigestUntilMs, query.RecipientID, uint64(wallClock{}.NowMs()))
	}
	if !claim.Claimed {
		report.Status, report.Pane, report.RecipientIdentityID = "queued", "", query.RecipientID
		lookup, err := app.requests.Result(ctx, prepared.RequestID)
		if err != nil {
			return report.requestFailure(plan.root, err, false)
		}
		if lookup.Status == core.ResponseAvailable && lookup.Final != nil {
			final := lookup.Final
			report.Status, report.Response = "completed", &final.Body
			report.BodyBytes, report.SubmittedAtMs = &final.BodyBytes, &final.SubmittedAtMs
		}
		return report
	}
	if claim.Generation == nil {
		return report.stateFailure(plan.root, nil, false)
	}
	proof := core.ReleasedWakeProof{RequestID: query.RequestID, RecipientID: query.RecipientID, Generation: *claim.Generation}
	// Native settles an offline acceptance as unavailable even if the
	// recipient binds during publication. The retained attempt stays pullable.
	outcome := ports.DeliveryNotStarted
	var failure *output.Failure
	if !report.boundOffline {
		var keepClaim bool
		outcome, failure, keepClaim = app.sendClaimedTalk(ctx, plan, target, prepared, &report, deadline, proof, sender)
		if keepClaim {
			// Native talk_command.rs:405-412 propagates a capture storage
			// error before settle_delivery: the claim stays, unsettled.
			return failure
		}
	}
	settlement := core.WakeUnavailable
	switch outcome {
	case ports.DeliveryDelivered:
		settlement = core.WakeSent
	case ports.DeliveryUncertain:
		settlement = core.WakeUncertain
	default:
		failure = app.pausedInShell(ctx, plan, &report, target, failure)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if report.WaitingFor == "member_question" && outcome == ports.DeliveryNotStarted {
		settlement = core.WakeQuestion
	}
	if err := app.requests.SettleReleasedWake(cleanup, core.ReleasedWakeSettlement{Proof: proof, Outcome: settlement}); err != nil {
		// Native settle_delivery (:82-97).
		return report.stateFailure(plan.root, err, settlement != core.WakeUnavailable)
	}
	if settlement == core.WakeQuestion {
		return report.heldByQuestion(proof.RecipientID)
	}
	if report.boundOffline {
		return report
	}
	if report.sendOffline {
		// Native talk_command.rs :451-455: settled unavailable above,
		// then reported like an offline recipient queued for its inbox.
		report.Status, report.Offline, report.boundOffline = "queued", true, true
		report.Notification, report.WaitingFor = "not_attempted", "recipient_inbox_pull"
		report.Suggestion = report.recipientRecovery()
		return report
	}
	return app.afterTalkInput(ctx, plan, prepared, report, deadline, outcome, failure)
}

func (app application) sendClaimedTalk(ctx context.Context, plan talkPlan, target delivery.PasteTarget,
	prepared core.PreparedRequest, report *talkReport, deadline time.Time, proof core.ReleasedWakeProof, sender string,
) (ports.DeliveryOutcome, *output.Failure, bool) {
	identity, current, err := app.sendNowRecipient(ctx, proof.RecipientID)
	if err != nil {
		return ports.DeliveryNotStarted, report.stateFailure(plan.root, err, false), false
	}
	if identity == nil || *identity != target.Identity || !reflect.DeepEqual(current, target.Binding) {
		// Not the prepared recipient any more: Delivery::Unavailable.
		return ports.DeliveryNotStarted, talkChannelFailure(report, "", nil), false
	}
	payload, err := app.requests.ReadClaimedWake(ctx, proof)
	if err != nil {
		return ports.DeliveryNotStarted, report.stateFailure(plan.root, err, false), false
	}
	if payload == nil || payload.Attempt.AttemptID != prepared.AttemptID || payload.Attempt.RequestID != proof.RequestID {
		// The request is no longer a claimed, unanswered one: not eligible.
		return ports.DeliveryNotStarted, talkChannelFailure(report, "", nil), false
	}
	if failure := talkObserverState(ctx, plan, *report, deadline); failure != nil {
		return ports.DeliveryNotStarted, failure, false
	}
	frame := payload.Message
	if plan.noReply {
		frame = output.NoReplyMessage(frame, sender)
	} else if !plan.passthrough {
		request := releasedRequest{ID: prepared.RequestID, Recipient: proof.RecipientID, Message: frame, Sender: sender, Receipt: string(prepared.Receipt)}
		if prepared.InjectPreamble {
			request.Preamble = plan.preamble
		}
		// Native talk preparation.rs:213-357 and talk_command.rs:405-412:
		// a capturing driver gets the captured frame, whose capture starts
		// before input; a false start leaves the wake unavailable, untyped.
		var typed bool
		frame, typed, err = requestText(ctx, app.requests, request, plan.captured)
		if err != nil {
			// Native start_reply_capture (:412-413): state_error(error, false).
			return ports.DeliveryNotStarted, report.stateFailure(plan.root, err, false), true
		}
		if !typed {
			return ports.DeliveryNotStarted, nil, false
		}
	}
	if plan.directPane && !plan.passthrough && target.Binding != nil {
		// Native send_messages reads status first for every route
		// (delivery.rs :478-490); a pane target had none at preparation.
		// Offline (the pane is gone, or the recorded runtime ended and
		// nothing replaced it) queues the request untyped.
		_, availability, err := app.talkRecipientAvailability(ctx, plan.root, target.Identity, target.Binding)
		if err != nil {
			return ports.DeliveryNotStarted, bindingFailure("DELIVERY_PREPARATION_FAILED", "Could not read recipient state.", 1), false
		}
		if availability.offline {
			report.sendOffline = true
			return ports.DeliveryNotStarted, nil, false
		}
	}
	outcome, failure := app.sendTalkFrame(ctx, plan, target, report, frame, deadline)
	return outcome, failure, false
}

func (app application) sendTalkFrame(ctx context.Context, plan talkPlan, target delivery.PasteTarget,
	report *talkReport, frame string, deadline time.Time,
) (ports.DeliveryOutcome, *output.Failure) {
	if target.Binding != nil && !plan.passthrough {
		ctx = delivery.ForMember(ctx, app.store, target.Identity.ID)
		if err := channel.CheckMember(ctx, nil); err != nil {
			return questionFailure(report, ports.DeliveryNotStarted, err)
		}
	}
	if target.Binding != nil && target.Binding.Server.Host != "tmux" {
		return app.sendHostTalkFrame(ctx, plan, target, report, frame, deadline)
	}
	if target.Binding == nil && target.Unbound != nil && target.Unbound.Server.Host == "pty" {
		return app.sendPTYPaneFrame(ctx, plan, target, report, frame, deadline)
	}
	if target.Binding == nil && target.Unbound != nil && target.Unbound.Server.Host != "tmux" {
		return app.sendExternalPaneFrame(ctx, plan, target, report, frame, deadline)
	}
	sendCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	if plan.piRequest != nil {
		// A reserved Pi window requires the channel and never pastes
		// (native send_messages requires_channel).
		result := channel.SendPi(sendCtx, process.Runner{}, channel.PiDelivery{Root: plan.root, Identity: target.Identity,
			Binding: target.Binding, Content: frame, Request: plan.piRequest, NowMs: func() uint64 { return uint64(wallClock{}.NowMs()) }})
		stop()
		switch result.Outcome {
		case channel.SendQuestion:
			return questionFailure(report, ports.DeliveryNotStarted, delivery.ErrMemberQuestion)
		case channel.SendQueued:
			return ports.DeliveryDelivered, nil
		case channel.SendUnacknowledged:
			report.DeliveryState = "uncertain"
			return ports.DeliveryUncertain, nil
		case channel.SendUncertain:
			return ports.DeliveryUncertain, nil
		}
		return ports.DeliveryNotStarted, talkChannelFailure(report, result.Fault, nil)
	}
	delivered, handled, err := app.live.tryCodexChannel(sendCtx, plan.root, target, frame)
	var claudeFault channel.SendFault
	if !handled && target.Binding != nil && app.live.claudeSend != nil {
		result := app.live.claudeSend(sendCtx, plan.root, target, frame)
		switch result.Outcome {
		case channel.SendUnsupported:
		case channel.SendQuestion:
			delivered, handled, err = ports.DeliveryNotStarted, true, delivery.ErrMemberQuestion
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
		input := ports.DeliveryInput{Text: frame, BeforeSubmit: plan.pasteDelay, AsWritten: plan.asWritten(target.Binding)}
		if target.Binding != nil {
			// Every channel route above answered Unsupported (or had none):
			// native's baseline host input follows (host/driver.rs :295-319).
			submit, failure := app.liveSubmitPlan(withChannelUnsupported(ctx), target.Identity, *target.Binding, target.Pane, frame, plan.passthrough)
			if failure != nil {
				// Native reports the pane's enrollment refusal ahead of any
				// fallback readiness refusal. No input authority is granted here.
				if app.live.checkPaste != nil {
					check, stop := context.WithTimeout(ctx, 3*time.Second)
					err := app.live.checkPaste(check, plan.root, target)
					stop()
					if blocked := talkPasteRefusal(report, err); blocked != nil {
						return ports.DeliveryNotStarted, blocked
					}
				}
				// Native outcomes for a recipient that cannot take input:
				// NotAgent, AwaitingApproval, else Unavailable (:468-535).
				return ports.DeliveryNotStarted, hostTalkRefusal(report, target.Identity, *target.Binding, failure.Code)
			}
			input.Submit = submit
		}
		if app.live.deliver == nil {
			return ports.DeliveryNotStarted, talkChannelFailure(report, "", nil)
		}
		if failure := talkObserverState(ctx, plan, *report, deadline); failure != nil {
			return ports.DeliveryNotStarted, failure
		}
		sendCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second+plan.pasteDelay)
		var pasted talkPaste
		pasted, err = app.live.deliver(sendCtx, plan.root, target, input)
		stop()
		delivered = pasted.Outcome
		// Native talk names them at both paste sites (talk_command.rs:342, :441).
		for _, record := range pasted.Unattributed {
			warnUnattributedRecord(record)
		}
	}
	if errors.Is(err, delivery.ErrMemberQuestion) {
		return questionFailure(report, delivered, err)
	}
	if delivered == ports.DeliveryDelivered && err != nil {
		delivered = ports.DeliveryUncertain
	}
	var staged *delivery.StageError
	if delivered == ports.DeliveryUncertain && !handled && (target.Binding == nil || errors.As(err, &staged)) {
		// Native Delivery::Transport (:536-551) for a pane or a named
		// recipient whose host input failed mid-way.
		return delivered, paneRouteFailure(report, delivered, err)
	}
	if delivered != ports.DeliveryNotStarted {
		return delivered, nil
	}
	if errors.Is(err, runtime.ErrShellInFront) {
		return delivered, shellTalkRefusal(ctx, report, target.Binding)
	}
	if errors.Is(err, tmux.ErrPaneInMode) {
		return delivered, scrolledTalkRefusal(report)
	}
	if blocked := talkPasteRefusal(report, err); blocked != nil {
		return delivered, blocked
	}
	if !handled && app.live.deliver != nil && (errors.As(err, &staged) || target.Binding == nil) {
		// Native DeliveryError::socket_permission_denied examines the
		// prepare failure's own cause, not an error deleting the buffer.
		if staged != nil && staged.Stage == delivery.StagePrepare &&
			tmux.SocketPermissionDeniedOn(ctx, target.Pane.Server, staged.Err) {
			return delivered, report.failure("TMUX_PERMISSION_DENIED",
				"TMT cannot access the tmux socket. An agent sandbox may be blocking it: use the provider's escalation to inspect the retained request. No message was sent; inspect before retrying.", 1)
		}
		return delivered, paneRouteFailure(report, delivered, err)
	}
	var codexRefusal codexChannelRefusal
	if errors.As(err, &codexRefusal) {
		// Native talk has no DELIVERY_CHANNEL_UNAVAILABLE.
		return delivered, talkChannelFailure(report, codexRefusal.fault, nil)
	}
	if claudeFault != "" {
		return delivered, talkChannelFailure(report, claudeFault, nil)
	}
	// Native Delivery::Unavailable: unverified_delivery.
	return delivered, talkChannelFailure(report, "", nil)
}

// paneRouteFailure is native talk_command.rs's failure for a Pane route
// (:556-595, Host::send): DeliveryError Display (host/delivery.rs:87-103)
// with its stage and the non-inbox inspection suggestion (:138-146), and no
// delivery state. Every host's Pane route uses it; the Inbox route keeps its
// own texts.
func paneRouteFailure(report *talkReport, outcome ports.DeliveryOutcome, err error) *output.Failure {
	stage := delivery.FailedStage(err)
	code, message := "DELIVERY_PREPARATION_FAILED", "Message preparation failed before pane input."
	if outcome == ports.DeliveryUncertain {
		if stage == delivery.StagePrepare {
			stage = delivery.StagePaste // An uncertain input began its paste.
		}
		code, message = "DELIVERY_UNCERTAIN", "Message delivery is uncertain during "+stage+"."
	}
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		message += " Subprocess cleanup also failed."
	}
	failure := report.failure(code, message, 1)
	failure.Request.DeliveryState = ""
	failure.Stage = stage
	failure.Suggestion = report.inspection()
	return failure
}

// Native talk_command.rs::nothing_pasted preserves the pane record's
// recovery instruction at both baseline paste sites.
func talkPasteRefusal(report *talkReport, err error) *output.Failure {
	if !errors.Is(err, delivery.ErrChannelEvidence) {
		return nil
	}
	var evidence *channel.EvidenceError
	if !errors.As(err, &evidence) {
		// A channel directory that cannot be read is unknown, never "no
		// enrollment" (native guarded_paste).
		evidence = &channel.EvidenceError{Fault: channel.ChannelUnverifiable}
	}
	return talkChannelFailure(report, evidence.Fault, evidence)
}

func (app application) afterTalkInput(ctx context.Context, plan talkPlan, prepared core.PreparedRequest, report talkReport,
	deadline time.Time, outcome ports.DeliveryOutcome, failure *output.Failure,
) output.Report {
	if failure != nil {
		return failure
	}
	if outcome == ports.DeliveryUncertain && report.DeliveryState != "uncertain" {
		// Native talk_command.rs :550-561: an Uncertain outcome for a named
		// recipient carries no suggestion and no delivery state of its own.
		return report.failure("DELIVERY_UNCERTAIN", "Recipient delivery did not complete; inspect the retained request.", 1)
	}
	report.Status = "sent"
	if plan.detach || plan.passthrough {
		return report
	}
	return app.observeTalk(ctx, plan, prepared, report, deadline)
}

// talkChannelFailure is native talk's failure when channel evidence or a
// runtime channel stops a request (one owner for every route):
//   - pane evidence, or a send fault NotReady, Unreachable or Stale, is
//     Delivery::ChannelUnavailable (talk_command.rs :460-467, or :349-351 for
//     a raw pane): fault.error_code(), nothing_pasted(evidence) and "Check
//     the session…" before the inspection (the raw pane gives the
//     inspection alone); no delivery state;
//   - every other send fault is Delivery::Unavailable (delivery.rs
//     runtime_failure): unverified_delivery (:172-180).
func talkChannelFailure(report *talkReport, fault channel.SendFault, evidence *channel.EvidenceError) *output.Failure {
	if evidence == nil {
		switch fault {
		case channel.ChannelNotReady, channel.ChannelUnreachable, channel.ChannelStale:
			evidence = &channel.EvidenceError{Fault: fault}
		default:
			failure := report.failure("DELIVERY_PREPARATION_FAILED",
				"Recipient readiness could not be verified; the request was not delivered live and stays queued.", 1)
			failure.Request.DeliveryState = "not_delivered"
			failure.Suggestion = report.recipientRecovery() + " " + report.inspection()
			return failure
		}
	}
	failure := report.failure(evidence.Fault.ErrorCode(), evidence.Message()+" Nothing was sent and nothing was pasted.", 1)
	failure.Suggestion = report.inspection()
	if report.Identity != nil {
		failure.Suggestion = "Check the session, then retry later; the request stays queued. " + failure.Suggestion
	}
	return failure
}

// sendHostTalkFrame is native delivery.rs send_messages for a binding on the
// built-in terminal or an external host: the same channel, member and
// terminal paths send-now uses, with talk's refusals.
func (app application) sendHostTalkFrame(ctx context.Context, plan talkPlan, target delivery.PasteTarget,
	report *talkReport, frame string, deadline time.Time,
) (ports.DeliveryOutcome, *output.Failure) {
	if failure := talkObserverState(ctx, plan, *report, deadline); failure != nil {
		return ports.DeliveryNotStarted, failure
	}
	runner := process.Runner{}
	binding := *target.Binding
	sendCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second+plan.pasteDelay)
	defer stop()
	if binding.Server.Host == "pty" {
		if code := sendNowMemberRefusal(sendCtx, plan.root, target.Identity, binding); code != "" {
			return ports.DeliveryNotStarted, hostTalkRefusal(report, target.Identity, binding, code)
		}
	} else if binding.Session.PlainProgram != nil && !plan.passthrough {
		// Native rechecks status when it delivers and NotAgent is never
		// delivered (delivery.rs :471-484). Preparation refuses only a
		// presence it proved, so a plain program that it could not observe
		// is stopped here, before the channel and before any host input.
		// A person's own passthrough text also comes through here
		// (talkPassthrough, deliverQueuedTalk) and is typed as written.
		return ports.DeliveryNotStarted, hostTalkRefusal(report, target.Identity, binding, "RECIPIENT_NOT_AGENT")
	}
	delivered, handled, err := app.sendNowChannel(sendCtx, plan.root, runner, target, frame, plan.piRequest)
	if !handled {
		text := delivery.PaneInputText(frame)
		if binding.Server.Host == "pty" {
			delivered, err = pty.DeliverMember(sendCtx, plan.root, target.Identity, binding, text, plan.pasteDelay, plan.asWritten(&binding))
		} else {
			delivered, err = sendNowExternalInput(sendCtx, plan.root, runner, target.Identity, binding, text, plan.pasteDelay, plan.asWritten(&binding))
		}
	}
	if delivered == ports.DeliveryDelivered && err != nil {
		delivered = ports.DeliveryUncertain
	}
	if errors.Is(err, delivery.ErrMemberQuestion) {
		return questionFailure(report, delivered, err)
	}
	if errors.Is(err, runtime.ErrShellInFront) && delivered == ports.DeliveryNotStarted {
		return delivered, shellTalkRefusal(ctx, report, target.Binding)
	}
	if errors.Is(err, pty.ErrAgentStarting) {
		return delivered, startingTalkRefusal(report, string(target.Identity.Name))
	}
	if !handled && err != nil && delivered != ports.DeliveryDelivered &&
		!errors.Is(err, host.ErrExternalAwaitingApproval) && !errors.Is(err, delivery.ErrChannelEvidence) {
		// Native Delivery::Transport (talk_command.rs :536-551): the host's
		// DeliveryError with its stage and the inspection, sent or not.
		return delivered, paneRouteFailure(report, delivered, err)
	}
	if delivered != ports.DeliveryNotStarted {
		return delivered, nil
	}
	if errors.Is(err, host.ErrExternalAwaitingApproval) {
		return delivered, hostTalkRefusal(report, target.Identity, binding, "DELIVERY_AWAITING_APPROVAL")
	}
	var refusal channelRefusal
	if errors.As(err, &refusal) {
		var evidence *channel.EvidenceError
		if refusal.unavailable {
			evidence = &channel.EvidenceError{Fault: refusal.fault}
		}
		return delivered, talkChannelFailure(report, refusal.fault, evidence)
	}
	if blocked := talkPasteRefusal(report, err); blocked != nil {
		return delivered, blocked
	}
	return delivered, hostTalkRefusal(report, target.Identity, binding, "SEND_NOW_UNREACHABLE")
}

// scrolledTalkRefusal is for a pane whose agent cannot hold a message: its
// hooks have not reported, or it has no name.
func scrolledTalkRefusal(report *talkReport) *output.Failure {
	failure := report.failure("PANE_IN_MODE", "Somebody is scrolling in the tmux pane of "+report.Target+", so nothing was typed.", 1)
	failure.Suggestion = "Send it again after they leave copy mode (q). " + report.inspection()
	return failure
}

// startingTalkRefusal is for an agent that does not read its terminal yet. No
// later start or report wakes it for this message, so the next step sends the
// same one: another talk would be a second copy.
func startingTalkRefusal(report *talkReport, name string) *output.Failure {
	failure := report.failure("DELIVERY_PREPARATION_FAILED", name+" is still starting and does not read its terminal yet. Nothing was typed.", 1)
	failure.Request.DeliveryState = "not_delivered"
	if report.Mode == "passthrough" {
		failure.Suggestion = "This message is not kept. Send it again when " + name + " is ready."
		return failure
	}
	failure.Suggestion = fmt.Sprintf("The message waits in the inbox of %s, and nothing types it later by itself. When %s is ready, its sender can send this same message with '%s send-now %s'. Another talk would be a second copy.",
		name, name, flavor.Binary, report.RequestID)
	return failure
}

// asWritten: a person's own text may go to a shell only where they mean one, in a
// pane that they name or in a member that they started as a plain program. Where
// an agent was, they still talk to the agent.
func (p talkPlan) asWritten(binding *core.Binding) bool {
	return p.passthrough && (binding == nil || binding.Session.PlainProgram != nil)
}

// shellTalkRefusal is for a terminal where a shell would run the message.
func shellTalkRefusal(ctx context.Context, report *talkReport, binding *core.Binding) *output.Failure {
	code, reason, step := behindShell(ctx, report.Target, binding)
	failure := report.failure(code, reason+". Nothing was typed.", 1)
	switch {
	case report.Mode == "passthrough":
		step += " This message is not kept; without --passthrough it waits in the inbox."
	case report.Identity != nil:
		step += " The message waits in its inbox."
	}
	failure.Suggestion = step + " " + report.inspection()
	return failure
}

// paneInMode reports a verified tmux recipient whose pane somebody scrolls.
// Without an answer the message goes on: the input checks the pane again.
func (app application) paneInMode(ctx context.Context, target delivery.PasteTarget) bool {
	if target.Binding == nil || target.Binding.Server.Host != "tmux" || app.tmux == nil {
		return false
	}
	client, err := app.tmux()
	if err != nil {
		return false
	}
	scrolled, err := client.PaneInMode(ctx, target.Pane)
	return err == nil && scrolled
}

// hostTalkRefusal keeps the inspection attached to a queued request.
func hostTalkRefusal(report *talkReport, identity core.Identity, binding core.Binding, code string) *output.Failure {
	name := string(identity.Name)
	var failure *output.Failure
	retry := "Retry after it continues; the request stays queued. "
	switch code {
	case "MEMBER_PAUSED":
		failure = report.failure(code, name+" is paused. The request is queued.", 1)
		retry = pausedStep(core.CommandWord(name)) + " "
	case "MEMBER_ENDED":
		failure = report.failure(code, name+"'s agent has ended. The request is queued.", 1)
		retry = endedStep(core.CommandWord(name)) + " "
	case "DELIVERY_AWAITING_APPROVAL":
		failure = report.failure(code, name+" is waiting on its user; nothing was sent.", 1)
	case "RECIPIENT_NOT_AGENT":
		program := ""
		if binding.Session.PlainProgram != nil {
			program = *binding.Session.PlainProgram
		}
		failure = report.failure(code, name+" is running a plain program ("+program+"), not an AI agent; a message pasted there would run as a command. Nothing was sent.", 1)
		retry = "Nothing was pasted; the request stays queued until an AI agent binds there. "
	default:
		// Native Delivery::Unavailable: unverified_delivery.
		return talkChannelFailure(report, "", nil)
	}
	failure.Suggestion = retry + report.inspection()
	return failure
}

// sendExternalPaneFrame is native's Pane route on an external host: input
// into the pane refreshed before preparation (Host::send, external input_at),
// with the same failure shape as the built-in Pane route.
func (app application) sendExternalPaneFrame(ctx context.Context, plan talkPlan, target delivery.PasteTarget,
	report *talkReport, frame string, deadline time.Time,
) (ports.DeliveryOutcome, *output.Failure) {
	if failure := talkObserverState(ctx, plan, *report, deadline); failure != nil {
		return ports.DeliveryNotStarted, failure
	}
	sendCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second+plan.pasteDelay)
	defer stop()
	delivered, err := host.InputExternalPane(sendCtx, plan.root, process.Runner{}, target.Unbound.Server, target.Pane.PaneID,
		target.Unbound.Process.PID, delivery.PaneInputText(frame), plan.pasteDelay, plan.asWritten(nil))
	if delivered == ports.DeliveryDelivered && err != nil {
		delivered = ports.DeliveryUncertain
	}
	if delivered == ports.DeliveryDelivered {
		return delivered, nil
	}
	if errors.Is(err, runtime.ErrShellInFront) && delivered == ports.DeliveryNotStarted {
		return delivered, shellTalkRefusal(ctx, report, nil)
	}
	return delivered, paneRouteFailure(report, delivered, err)
}

// sendPTYPaneFrame is native's Pane route on the built-in host: raw input
// into the pane refreshed before preparation (host/pty.rs input).
func (app application) sendPTYPaneFrame(ctx context.Context, plan talkPlan, target delivery.PasteTarget,
	report *talkReport, frame string, deadline time.Time,
) (ports.DeliveryOutcome, *output.Failure) {
	if failure := talkObserverState(ctx, plan, *report, deadline); failure != nil {
		return ports.DeliveryNotStarted, failure
	}
	fence := target.Unbound
	evidence := pty.PaneEvidence{Socket: target.Pane.Server, PaneID: target.Pane.PaneID, Running: fence.Process.PID != 0,
		Supervisor: core.ProcessIncarnation{PID: fence.Server.PID, StartIdentity: fence.Server.StartTime}, Pane: fence.Process}
	sendCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second+plan.pasteDelay)
	defer stop()
	delivered, err := pty.DeliverPane(sendCtx, plan.root, evidence, delivery.PaneInputText(frame), plan.pasteDelay, plan.asWritten(nil))
	if delivered == ports.DeliveryDelivered && err != nil {
		delivered = ports.DeliveryUncertain
	}
	if delivered == ports.DeliveryDelivered {
		return delivered, nil
	}
	if errors.Is(err, runtime.ErrShellInFront) && delivered == ports.DeliveryNotStarted {
		return delivered, shellTalkRefusal(ctx, report, nil)
	}
	return delivered, paneRouteFailure(report, delivered, err)
}

func questionFailure(report *talkReport, outcome ports.DeliveryOutcome, err error) (ports.DeliveryOutcome, *output.Failure) {
	if !errors.Is(err, delivery.ErrMemberQuestion) {
		return outcome, paneRouteFailure(report, outcome, err)
	}
	report.WaitingFor = "member_question"
	if outcome == ports.DeliveryNotStarted {
		return outcome, nil
	}
	return outcome, bindingFailure("DELIVERY_UNCERTAIN", "The member is waiting for a person. Text may already be in the input line. Check it before continuing. Do not resend.", 1)
}

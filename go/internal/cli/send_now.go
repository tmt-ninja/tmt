package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) sendNow(ctx context.Context, root home.Root, selected identitySelection, selector string, delay time.Duration) (report output.Report) {
	me, _, failure := app.requestIdentities(ctx, selected, nil)
	if failure != nil {
		return failure
	}
	return app.sendNowAs(ctx, root, me.ID, core.RequestRef(selector), delay)
}

func (app application) apiSendNow(root home.Root) api.SendNowExecution {
	return func(ctx context.Context, store *storage.Storage, caller core.IdentityID, id core.RequestID, delay time.Duration) (api.SendNowResponse, error) {
		invocation := app
		invocation.store = store
		invocation.requests = storage.NewRequestService(store, wallClock{})
		switch report := invocation.sendNowAs(ctx, root, caller, core.RequestRef(id), delay).(type) {
		case sendNowReport:
			return api.SendNowResponse(report), nil
		case *output.Failure:
			return api.SendNowResponse{}, &core.RequestFailure{Code: report.Code, Message: report.Message}
		default:
			return api.SendNowResponse{}, errors.New("unexpected send-now report")
		}
	}
}

func (app application) sendNowAs(ctx context.Context, root home.Root, caller core.IdentityID, ref core.RequestRef, delay time.Duration) (report output.Report) {
	release, err := app.requests.ReleaseSendNow(ctx, ref, caller)
	if err != nil {
		return sendNowFailure(err)
	}
	id := release.RequestID
	if release.Already != nil {
		return sendNowReport{Status: "already", RequestID: id, State: string(*release.Already)}
	}

	// Native deliver_released reserves an enrolled Pi binding's receipt
	// window before the claim; the claim then owns that exact deadline.
	named, current, err := app.sendNowRecipient(ctx, release.RecipientID)
	if err != nil {
		return sendNowFailure(err)
	}
	if named != nil && current != nil {
		// The release took the message off the checklist. While somebody
		// scrolls it goes back there, or nothing would send it afterwards.
		target := delivery.PasteTarget{Pane: ports.PaneRef{Server: current.Server.Socket, PaneID: current.PaneID}, Binding: current, Identity: *named}
		if app.paneInMode(ctx, target) && app.holdDirectNotice(ctx, root, target,
			core.DirectNotice{RecipientID: named.ID, RequestID: id, PaneInMode: true}, app.requestDiagnostics) {
			return sendNowUntyped(id, "PANE_IN_MODE")
		}
		if errors.Is(runtime.RefuseShell(ctx, current.PanePID), runtime.ErrShellInFront) && app.holdDirectNotice(ctx, root, target,
			core.DirectNotice{RecipientID: named.ID, RequestID: id, PaneInMode: true}, nil) {
			return sendNowBehindShell(ctx, id, *named, *current)
		}
	}
	window := piReceiptWindow(ctx, root, current)
	query := core.ReleasedWakeQuery{RequestID: id, RecipientID: release.RecipientID, ReceiptDeadlineMs: window, SendNow: true}
	claim, err := app.requests.ClaimReleasedWake(ctx, query)
	if err != nil {
		return sendNowFailure(err)
	}
	if claim.MemberQuestion {
		return sendNowUntyped(id, "DELIVERY_AWAITING_APPROVAL")
	}
	if !claim.Claimed {
		// Native reports every lost claim race as already/sent.
		return sendNowReport{Status: "already", RequestID: id, State: "sent"}
	}
	if claim.Generation == nil {
		return sendNowFailure(nil)
	}
	proof := core.ReleasedWakeProof{RequestID: id, RecipientID: query.RecipientID, Generation: *claim.Generation}
	outcome := core.WakeUnavailable

	keepClaim := false
	defer func() {
		if keepClaim {
			// Native deliver_released propagates a capture storage error
			// before settling (delivery.rs:228-238): the claim stays.
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		err := app.requests.SettleReleasedWake(cleanup, core.ReleasedWakeSettlement{Proof: proof, Outcome: outcome})
		if err == nil || outcome == core.WakeUncertain {
			return
		}
		if outcome == core.WakeSent {
			failed := bindingFailure("SEND_NOW_ERROR", "Could not settle send-now delivery.", 1)
			failed.Suggestion = fmt.Sprintf("Inspect with '"+flavor.Binary+" result %s'.", id)
			report = failed
			return
		}
		report = sendNowFailure(err)
	}()

	recipient, binding, err := app.sendNowRecipient(ctx, proof.RecipientID)
	if err != nil {
		return sendNowFailure(err)
	}
	if recipient == nil || binding == nil {
		return sendNowUntyped(id, "SEND_NOW_UNREACHABLE")
	}
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	runner := process.Runner{}
	switch binding.Server.Host {
	case "tmux":
		if app.caller.probe == nil {
			return sendNowUntyped(id, "SEND_NOW_UNREACHABLE")
		}
		probe, err := app.caller.probe(ctx, pane)
		if state, _ := core.EvaluateBinding(*recipient, binding, probe); err != nil || state != core.BindingActive {
			return sendNowUntyped(id, "SEND_NOW_UNREACHABLE")
		}
		if binding.Session.PlainProgram != nil {
			return sendNowUntyped(id, "RECIPIENT_NOT_AGENT")
		}
	case "pty":
		if code := sendNowMemberRefusal(ctx, root, *recipient, *binding); code != "" {
			return sendNowUntyped(id, code)
		}
	default:
		probe := sendNowExternalProbe(ctx, root, runner, *binding)
		if state, _ := core.EvaluateBinding(*recipient, binding, probe); state != core.BindingActive {
			return sendNowUntyped(id, "SEND_NOW_UNREACHABLE")
		}
		if binding.Session.PlainProgram != nil {
			return sendNowUntyped(id, "RECIPIENT_NOT_AGENT")
		}
		if !sendNowRuntimeReady(ctx, *binding) {
			return sendNowUntyped(id, "SEND_NOW_UNREACHABLE")
		}
	}
	currentRecipient, currentBinding, err := app.sendNowRecipient(ctx, proof.RecipientID)
	if err != nil {
		return sendNowFailure(err)
	}
	if currentRecipient == nil || *currentRecipient != *recipient || !reflect.DeepEqual(currentBinding, binding) {
		return sendNowUntyped(id, "SEND_NOW_UNREACHABLE")
	}
	payload, err := app.requests.ReadClaimedWake(ctx, proof)
	if err != nil {
		return sendNowFailure(err)
	}
	if payload == nil {
		return sendNowClosed()
	}
	attempt := payload.Attempt
	if attempt.RequestID != id || attempt.Route.Kind != core.RequestRouteInbox ||
		attempt.Route.Recipient == nil || *attempt.Route.Recipient != proof.RecipientID || attempt.AttemptID == "" {
		return sendNowFailure(nil)
	}
	receipt := core.EncodeReceipt(id, attempt.AttemptID, attempt.Route)
	sender := payload.SenderName
	if sender == "" {
		sender = "unknown"
	}
	var thread *output.RequestThreadRoot
	if root := payload.ThreadRoot; root != nil {
		thread = &output.RequestThreadRoot{RequestID: string(root.RequestID), Text: root.Text}
	}
	frame, typed, err := releasedRequestText(ctx, app.requests, releasedRequest{ID: id, Recipient: proof.RecipientID,
		Message: payload.Message, RemoteDevice: payload.RemoteDevice, Sender: sender, Receipt: string(receipt), Thread: thread})
	if err != nil {
		keepClaim = true
		return sendNowFailure(err)
	}
	if !typed {
		// Native deliver_released: a capture that cannot start settles the
		// wake unavailable and types nothing (Released::Closed).
		return sendNowClosed()
	}
	if ctx.Err() != nil {
		return sendNowUntyped(id, "SEND_NOW_UNREACHABLE")
	}

	sendCtx, cancel := context.WithTimeout(ctx, 8*time.Second+delay)
	defer cancel()
	target := delivery.PasteTarget{Pane: pane, Binding: binding, Identity: *recipient}
	var piRequest *channel.PiRequest
	if window != nil {
		// Native send-now passes urgent and the reserved deadline.
		piRequest = &channel.PiRequest{Attempt: string(attempt.AttemptID), Urgent: true, DeadlineMs: window}
	}
	sendCtx = delivery.ForMember(sendCtx, app.store, recipient.ID)
	delivered, handled, err := app.sendNowChannel(sendCtx, root, runner, target, frame, piRequest)
	if !handled {
		switch binding.Server.Host {
		case "tmux":
			submit, failure := app.liveSubmitPlan(sendCtx, *recipient, *binding, pane, frame, false)
			if failure != nil {
				return sendNowUntyped(id, failure.Code)
			}
			if app.live.deliver == nil {
				return sendNowUntyped(id, "SEND_NOW_UNREACHABLE")
			}
			delivered, err = app.live.deliverOutcome(sendCtx, root, target,
				ports.DeliveryInput{Text: frame, BeforeSubmit: delay, Submit: submit})
		case "pty":
			delivered, err = pty.DeliverMember(sendCtx, root, *recipient, *binding, delivery.PaneInputText(frame), delay, false)
		default:
			delivered, err = sendNowExternalInput(sendCtx, root, runner, *recipient, *binding, delivery.PaneInputText(frame), delay, false)
		}
	}
	if errors.Is(err, delivery.ErrMemberQuestion) && delivered == ports.DeliveryNotStarted {
		outcome = core.WakeQuestion
		if errors.Is(err, delivery.ErrInputLine) {
			failure := bindingFailure("DELIVERY_AWAITING_INPUT", "Queued. The member has not shown its input line yet.", 1)
			failure.Suggestion = inputLineSuggestion
			return failure
		}
		return sendNowUntyped(id, "DELIVERY_AWAITING_APPROVAL")
	}
	report, outcome = sendNowDeliveryResult(id, delivered, err)
	if delivered == ports.DeliveryNotStarted && errors.Is(err, runtime.ErrShellInFront) {
		report = sendNowBehindShell(ctx, id, *recipient, *binding)
	}
	return report
}

func sendNowDeliveryResult(id core.RequestID, delivered ports.DeliveryOutcome, err error) (output.Report, core.WakeState) {
	switch {
	case delivered == ports.DeliveryDelivered && err == nil:
		return sendNowReport{Status: "sent", RequestID: id, State: "delivered"}, core.WakeSent
	case delivered == ports.DeliveryNotStarted:
		var transport *delivery.StageError
		code := "SEND_NOW_UNREACHABLE"
		switch {
		case errors.Is(err, host.ErrExternalAwaitingApproval):
			code = "DELIVERY_AWAITING_APPROVAL"
		case errors.Is(err, delivery.ErrChannelEvidence):
			code = "DELIVERY_CHANNEL_UNAVAILABLE"
		case errors.Is(err, tmux.ErrPaneInMode):
			code = "PANE_IN_MODE"
		case errors.As(err, &transport):
			// Native reports any transport failure as uncertain, including
			// prepare failures whose retained wake is still unavailable.
			code = "DELIVERY_UNCERTAIN"
		}
		return sendNowUntyped(id, code), core.WakeUnavailable
	default:
		return sendNowUntyped(id, "DELIVERY_UNCERTAIN"), core.WakeUncertain
	}
}

func (app application) sendNowChannel(ctx context.Context, root home.Root, runner ports.Process,
	target delivery.PasteTarget, text string, piRequest *channel.PiRequest,
) (ports.DeliveryOutcome, bool, error) {
	binding := target.Binding
	enrollments, err := channel.InspectEnrollments(ctx, runner, root, string(binding.ID))
	if err != nil {
		// Native delivery.rs route_harness: the bare fault of the binding's
		// own record, without its path or recovery text.
		fault := channel.ChannelInvalidRecord
		var evidence *channel.EvidenceError
		if errors.As(err, &evidence) {
			fault = evidence.Fault
		}
		return ports.DeliveryNotStarted, true, channelRefusal{fault: fault, unavailable: true}
	}
	if len(enrollments) > 1 {
		return ports.DeliveryNotStarted, true, delivery.ErrChannelEvidence
	}
	// Native send_messages: a reserved window requires the Pi channel; it
	// never falls back to typing into the pane. A window for another
	// harness is ChannelFault::Mismatch.
	if piRequest != nil && (len(enrollments) == 0 || enrollments[0].Driver != "pi") {
		return ports.DeliveryNotStarted, true, channelRefusal{fault: channel.ChannelMismatch, unavailable: true}
	}
	if len(enrollments) == 0 {
		return ports.DeliveryNotStarted, false, nil
	}
	provider := enrollments[0].Driver
	if provider == "pi" {
		return sendNowPi(ctx, root, runner, target, text, piRequest)
	}
	if binding.Server.Host == "tmux" {
		return app.live.sendNowTmuxChannel(ctx, root, target, provider, text)
	}
	var probe core.EndpointProbe
	if binding.Server.Host == "pty" {
		// This read is after the wake payload. Earlier member evidence
		// cannot authorize a channel send across a claim or a wait.
		member, err := pty.ReadTerminalState(ctx, root, target.Identity, *binding)
		if err != nil || member.Paused || member.Ended != nil || member.Shell {
			return ports.DeliveryNotStarted, true, delivery.ErrChannelEvidence
		}
		probe = member.Probe
	} else {
		probe = sendNowExternalProbe(ctx, root, runner, *binding)
	}
	state, pane := core.EvaluateBinding(target.Identity, binding, probe)
	if state != core.BindingActive || pane.Incarnation == nil || binding.PaneIncarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation {
		return ports.DeliveryNotStarted, true, delivery.ErrChannelEvidence
	}
	switch provider {
	case "claude":
		result := channel.SendClaude(ctx, runner, channel.ClaudeDelivery{
			Root: root, Identity: target.Identity, Binding: *binding, Probe: probe, Content: text,
		})
		return sendNowChannelOutcome(result)
	case "codex":
		result := channel.SendCodex(ctx, runner, channel.CodexDelivery{
			Root: root, Identity: target.Identity, Binding: *binding, Probe: probe, Content: text, Build: Version,
		})
		return sendNowChannelOutcome(result)
	default:
		return ports.DeliveryNotStarted, true, delivery.ErrChannelEvidence
	}
}

func (host liveTalkHost) sendNowTmuxChannel(ctx context.Context, root home.Root, target delivery.PasteTarget,
	provider, text string,
) (ports.DeliveryOutcome, bool, error) {
	var send func(context.Context, home.Root, delivery.PasteTarget, string) channel.SendResult
	switch provider {
	case "claude":
		send = host.claudeSend
	case "codex":
		send = host.codexSend
	}
	if send == nil {
		return ports.DeliveryNotStarted, true, delivery.ErrChannelEvidence
	}
	return sendNowChannelOutcome(send(ctx, root, target, text))
}

// channelRefusal is a channel fence refusal that keeps native's fault.
// unavailable marks the faults native reports as ChannelUnavailable before
// any send (delivery.rs route selection); a send fault is classified by
// runtime_failure.
type channelRefusal struct {
	fault       channel.SendFault
	unavailable bool
}

func (channelRefusal) Error() string { return delivery.ErrChannelEvidence.Error() }

func (channelRefusal) Is(target error) bool { return target == delivery.ErrChannelEvidence }

func sendNowChannelOutcome(result channel.SendResult) (ports.DeliveryOutcome, bool, error) {
	switch result.Outcome {
	case channel.SendQuestion:
		return ports.DeliveryNotStarted, true, delivery.ErrMemberQuestion
	case channel.SendQueued:
		return ports.DeliveryDelivered, true, nil
	case channel.SendUnsupported:
		return ports.DeliveryNotStarted, false, nil
	case channel.SendUnacknowledged, channel.SendUncertain:
		return ports.DeliveryUncertain, true, nil
	default:
		if result.Fault != "" {
			return ports.DeliveryNotStarted, true, channelRefusal{fault: result.Fault}
		}
		return ports.DeliveryNotStarted, true, delivery.ErrChannelEvidence
	}
}

func sendNowExternalProbe(ctx context.Context, root home.Root, runner ports.Process, binding core.Binding) core.EndpointProbe {
	if binding.PaneIncarnation == nil {
		return core.EndpointProbe{}
	}
	// Delivery already has the recorded endpoint. The scoped snapshot
	// checks the approved driver and samples both process starts without
	// asking the driver to rediscover the server.
	probe, err := host.ProbeExternalBinding(ctx, root, runner, binding)
	if err != nil || len(probe.Panes) != 1 || probe.Panes[0].Marker == nil {
		return core.EndpointProbe{}
	}
	return probe
}

func sendNowExternalInput(ctx context.Context, root home.Root, runner ports.Process, recipient core.Identity, binding core.Binding,
	text string, delay time.Duration, asWritten bool,
) (ports.DeliveryOutcome, error) {
	return host.SendExternal(ctx, root, runner, recipient, binding, text, delay, asWritten, func(ctx context.Context) bool {
		return sendNowRuntimeReady(ctx, binding)
	})
}

func sendNowMemberRefusal(ctx context.Context, root home.Root, recipient core.Identity, binding core.Binding) string {
	state, err := pty.ReadTerminalState(ctx, root, recipient, binding)
	switch {
	case err != nil:
		return "SEND_NOW_UNREACHABLE"
	case state.Ended != nil || state.Shell:
		return "MEMBER_ENDED"
	case binding.Session.PlainProgram != nil:
		return "RECIPIENT_NOT_AGENT"
	case state.Paused:
		return "MEMBER_PAUSED"
	case !sendNowRuntimeReady(ctx, binding):
		return "SEND_NOW_UNREACHABLE"
	default:
		return ""
	}
}

func sendNowRuntimeReady(ctx context.Context, binding core.Binding) bool {
	session := binding.Session
	if session.Runtime == nil {
		// Native permits a legacy binding with no runtime observation.
		return session.RuntimeState == "unknown"
	}
	observer := runtime.Observer{Process: process.Runner{}}
	live := func(process core.ProcessIncarnation) bool {
		if process.PID == 0 || process.PID > math.MaxInt32 {
			return false
		}
		expected := runtime.Incarnation{PID: int(process.PID), Start: process.StartIdentity}
		found, err := observer.Observe(ctx, expected.PID)
		return err == nil && found.Match(expected) == runtime.Alive
	}
	if !live(*session.Runtime) {
		return false
	}
	if session.RuntimeState != "running" {
		endedSession := session.RuntimeState == "unknown" && session.LastTransition != nil && *session.LastTransition == "ended"
		if (session.RuntimeState != "ended" && !endedSession) || binding.PanePID == 0 || binding.PanePID > math.MaxInt32 {
			return false
		}
		// Provider session end can leave the same pane runtime alive.
		pane := int(binding.PanePID)
		inPane, err := observer.InProcessTree(ctx, int(session.Runtime.PID), pane, pane)
		if err != nil || !inPane {
			return false
		}
	}
	return session.LaunchOwner == nil || live(*session.LaunchOwner)
}

func (app application) sendNowRecipient(ctx context.Context, id core.IdentityID) (*core.Identity, *core.Binding, error) {
	var identity *core.Identity
	var binding *core.Binding
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = tx.Identities().FindByID(id)
		if err != nil || identity == nil {
			return err
		}
		binding, err = tx.Bindings().FindByIdentity(id)
		return err
	})
	return identity, binding, err
}

type sendNowReport api.SendNowResponse

func (r sendNowReport) JSON() any                  { return r }
func (r sendNowReport) HumanStream() output.Stream { return output.Stdout }
func (r sendNowReport) ExitStatus() int            { return 0 }
func (r sendNowReport) Human(w io.Writer) error {
	if r.Status == "sent" {
		return success(w, "Sent now.")
	}
	return success(w, "It already reached the agent, or is on its way; it was not sent again.")
}

func sendNowFailure(err error) *output.Failure {
	var typed *core.RequestFailure
	if errors.As(err, &typed) && typed != nil {
		failure := responseServiceFailure(typed)
		if failure.Code == "SEND_NOW_UNCONFIRMED" {
			failure.Suggestion = strings.Replace(failure.Suggestion, "Inspect with 'tmt result ", "Inspect with '"+flavor.Binary+" result ", 1)
		}
		return failure
	}
	return bindingFailure("SEND_NOW_ERROR", "Could not send the message now.", 1)
}

func sendNowClosed() *output.Failure {
	return bindingFailure("SEND_NOW_CLOSED", "Could not send now: it already has an answer, or was withdrawn or expired", 1)
}

// Both talk and send-now get these refusals from the built-in terminal.
func pausedStep(name string) string {
	return "Let it go on with " + flavor.Binary + " resume -- " + name + ", or on the board with Resume in its terminal."
}

// endedStep needs no exit from a shell there: a resume takes the terminal back.
func endedStep(name string) string {
	return "Start it again with " + flavor.Binary + " resume -- " + name + ", or with Resume on the board."
}

func sendNowBehindShell(ctx context.Context, id core.RequestID, recipient core.Identity, binding core.Binding) *output.Failure {
	code, reason, step := behindShell(ctx, string(recipient.Name), &binding)
	failure := bindingFailure(code, "Could not send now. "+reason+". Nothing was typed; the message stays in its inbox.", 1)
	failure.Suggestion = fmt.Sprintf("%s Then retry '"+flavor.Binary+" send-now %s'.", step, id)
	return failure
}

func sendNowUntyped(id core.RequestID, code string) *output.Failure {
	message := ""
	switch code {
	case "DELIVERY_AWAITING_APPROVAL":
		message = "Could not send now: the agent is waiting for approval on its machine"
	case "PANE_IN_MODE":
		message = "Could not send now: somebody is scrolling in the tmux pane of the member"
	case "RECIPIENT_NOT_AGENT":
		message = "Could not send now: the member runs a plain program, not an AI agent"
	case "MEMBER_PAUSED", "MEMBER_ENDED":
		reason, step := "The member is paused.", pausedStep("<name>")
		if code == "MEMBER_ENDED" {
			reason, step = "The member's agent has ended.", endedStep("<name>")
		}
		failure := bindingFailure(code, "Could not send now. "+reason, 1)
		failure.Suggestion = fmt.Sprintf("%s Then retry '"+flavor.Binary+" send-now %s'.", step, id)
		return failure
	case "DELIVERY_CHANNEL_UNAVAILABLE":
		message = "Could not send now: the agent's channel is not available"
	case "DELIVERY_UNCERTAIN":
		failure := bindingFailure(code, "It may have been sent. Delivery is not confirmed, so do not send it again.", 1)
		failure.Suggestion = fmt.Sprintf("Inspect with '"+flavor.Binary+" result %s'.", id)
		return failure
	default:
		code = "SEND_NOW_UNREACHABLE"
		message = "Could not send now: the agent could not be reached"
	}
	failure := bindingFailure(code, message, 1)
	failure.Suggestion = fmt.Sprintf("Nothing was typed; retry '"+flavor.Binary+" send-now %s' after it continues.", id)
	return failure
}

// piReceiptWindow is native delivery.rs receipt_window for the recipient's
// current binding: a deadline only for an enrolled Pi launch.
func piReceiptWindow(ctx context.Context, root home.Root, binding *core.Binding) *uint64 {
	if binding == nil || !channel.PiNeedsReceiptWindow(ctx, process.Runner{}, root, binding) {
		return nil
	}
	deadline := uint64(wallClock{}.NowMs()) + uint64(channel.PiReceiptWindow.Milliseconds())
	return &deadline
}

// sendNowPi is native pi::send through the registered channel: unsupported
// may paste only without a reserved window.
func sendNowPi(ctx context.Context, root home.Root, runner ports.Process, target delivery.PasteTarget,
	text string, request *channel.PiRequest,
) (ports.DeliveryOutcome, bool, error) {
	result := channel.SendPi(ctx, runner, channel.PiDelivery{Root: root, Identity: target.Identity, Binding: target.Binding,
		Content: text, Request: request, NowMs: func() uint64 { return uint64(wallClock{}.NowMs()) }})
	if result.Outcome == channel.SendUnsupported && request != nil {
		// Native send_messages requires_channel: ChannelFault::Inactive.
		return ports.DeliveryNotStarted, true, channelRefusal{fault: channel.ChannelInactive, unavailable: true}
	}
	return sendNowChannelOutcome(result.SendResult)
}

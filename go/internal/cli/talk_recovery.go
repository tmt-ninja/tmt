package cli

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// talkAvailability is native delivery::status (tmt-adapters delivery.rs
// :340-392) as talk preparation reads it for an identified recipient
// (talk_command/preparation.rs :53-71): the one decision about the
// recipient, made before the delay and before anything is stored.
type talkAvailability struct {
	// offline: presence is gone, or the recorded runtime ended and nothing
	// replaced it; the request is queued for the inbox.
	offline bool
	// notAgent names the plain program a present binding runs; a request
	// typed there would run as a command, so talk refuses before storing.
	notAgent *string
	// probe and endpoint are the one scoped listing of a tmux member's
	// server and the error of its tmux command. Native's status turns that
	// failure into Unavailable and goes on (tmux/mod.rs probe :617-679);
	// resolution then reports it (resolveTalkRecipient).
	probe    core.EndpointProbe
	endpoint error
}

// talkRecipientAvailability decides it from the reads talk already makes.
// It returns the binding recovery may have committed.
//
// Talk asks only for a named recipient that is not passthrough. Native
// reads status for a name and never for a pane target (preparation.rs
// :38-53), and a person's own passthrough text is typed as they wrote it
// (:61-66): that route keeps its own live read in talk_passthrough.go.
//
// Ported here: Offline for a named tmux member (recoverTalkRuntime,
// observeTalkRuntimeOffline, the listing) and NotAgent on every host.
// A plain program counts only for a binding that is present, as native
// checks presence first (:351-355, :382-386): a lost tmux pane is Offline,
// and an ended built-in terminal is native's Ended, which the send-time
// refusal reports. Paused, Ended and Unavailable keep their send-time
// refusals (hostTalkRefusal), and Offline for other hosts is still open in
// PORTING.
//
// tmux commands, which native's counts bind (PORTING, talk preparation
// status): this function adds none to the three reads named above.
func (app application) talkRecipientAvailability(ctx context.Context, root home.Root, identity core.Identity,
	binding *core.Binding,
) (*core.Binding, talkAvailability, error) {
	var found talkAvailability
	if binding == nil {
		return binding, found, nil
	}
	binding, offline, err := app.recoverTalkRuntime(ctx, root, identity, binding)
	if err == nil && !offline {
		offline, err = app.observeTalkRuntimeOffline(ctx, identity, binding)
	}
	if err != nil {
		return nil, found, err
	}
	if offline {
		// Already proved by recovery or its fresh sample: native's status
		// answers Offline there and nothing else is read.
		found.offline = true
		return binding, found, nil
	}
	found.probe, found.endpoint = app.talkBindingProbe(ctx, *binding)
	state, pane := core.BindingUnknown, (*core.PaneObservation)(nil)
	if found.endpoint == nil {
		state, pane = core.EvaluateBinding(identity, binding, found.probe)
	}
	found.offline = state == core.BindingEndpointLost
	if found.offline || binding.Session.PlainProgram == nil {
		return binding, found, nil
	}
	present := state == core.BindingActive && pane != nil && pane.Incarnation != nil
	if binding.Server.Host != "tmux" {
		present = app.talkBindingPresent(ctx, root, identity, *binding)
	}
	if present {
		found.notAgent = binding.Session.PlainProgram
	}
	return binding, found, nil
}

// talkBindingPresent is the presence half of native's status for a binding
// on a host other than tmux that records a plain program: the pane is
// observed and still the bound one. A host that cannot be observed proves
// nothing, and the request then meets the send-time checks as before.
func (app application) talkBindingPresent(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) bool {
	observation, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if binding.Server.Host == "pty" {
		member, err := pty.ReadTerminalState(observation, root, identity, binding)
		return err == nil && member.Ended == nil && !member.Shell
	}
	probe := sendNowExternalProbe(observation, root, process.Runner{}, binding)
	state, pane := core.EvaluateBinding(identity, &binding, probe)
	return state == core.BindingActive && pane.Incarnation != nil
}

// resolveTalkRecipient is native target.rs resolve_identity (:135-169) as
// talk preparation runs it for a recipient that is not offline
// (preparation.rs :79-97), before anything is stored. A tmux command that
// failed is recipient_failure (:171-197). A live pane is reconciled in the
// same step, which touches an active binding. A listing that answered
// without proving either is left to the send-time checks, as before.
func (app application) resolveTalkRecipient(ctx context.Context, target string, identity core.Identity, binding *core.Binding,
	availability talkAvailability,
) (*core.Binding, *output.Failure) {
	if availability.endpoint != nil {
		return nil, recipientEndpointFailure(ctx, binding.Server, availability.endpoint)
	}
	if state, pane := core.EvaluateBinding(identity, binding, availability.probe); state != core.BindingActive || pane == nil {
		return binding, nil
	}
	reconciled, err := reconcileTargetEntry(ctx, app.store, bindingEntry{identity: &identity, binding: binding}, availability.probe)
	if err != nil {
		return nil, bindingFailure("RECONCILIATION_FAILED", "Could not update identity state.", 1)
	}
	if reconciled.state == core.BindingActive && reconciled.entry.binding != nil {
		return reconciled.entry.binding, nil
	}
	// The write re-read the row and no longer finds the observed target
	// active: it was removed or rebound since the listing. Native refuses
	// from the committed state (target.rs :148-167), with talk's hint for
	// a saved identity (preparation.rs :82-95).
	if reconciled.entry.identity == nil {
		return nil, identityMissing(target)
	}
	failure := inactiveCheckTarget(target)
	if reconciled.entry.identity.Lifetime == core.LifetimeSaved {
		failure.Suggestion = "A saved identity without an active pane receives plain `" + flavor.Binary +
			" talk <identity> <message>` through its inbox; run the command again."
	}
	return nil, failure
}

// talkNotAgent is native talk_command/preparation.rs not_agent (:468-479):
// nothing was prepared or stored, so it carries no request.
func talkNotAgent(name core.Name, program string) *output.Failure {
	failure := bindingFailure("RECIPIENT_NOT_AGENT", fmt.Sprintf(
		"%s is running a plain program (%s), not an AI agent; a message pasted there would run as a command. Nothing was sent.", name, program), 1)
	failure.Suggestion = fmt.Sprintf("%s receives messages once an AI agent starts in that terminal; until then use its terminal directly.", name)
	return failure
}

// recoverTalkRuntime mirrors native delivery.rs recover for named tmux talk.
// A proved replacement takes precedence. Otherwise, an exact gone runtime is
// recorded as ended and this request is queued without trying live input.
func (app application) recoverTalkRuntime(ctx context.Context, root home.Root, identity core.Identity, binding *core.Binding) (*core.Binding, bool, error) {
	if !app.canObserveTalkRuntime(binding) || app.live.replacement == nil {
		return binding, false, nil
	}

	observation, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if !app.observeTalkPane(observation, identity, binding) {
		return binding, false, nil
	}

	recorded := binding.Session.Runtime
	if recorded != nil {
		state, err := app.live.runtimeLiveness(observation, *recorded)
		if err != nil || observation.Err() != nil || state != runtime.Gone {
			return binding, false, nil
		}
	}

	var preferred *core.DriverName
	if err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		preferred, err = tx.Bindings().ReadPreferredDriver(identity.ID)
		return err
	}); err != nil {
		return nil, false, err
	}
	var replacement core.ProcessIncarnation
	if preferred != nil && preferred.HasNativeResumeRuntime() {
		var err error
		replacement, err = app.live.replacement(observation, binding.PanePID, *preferred)
		if err != nil || observation.Err() != nil || recorded != nil && replacement == *recorded {
			replacement = core.ProcessIncarnation{}
		}
	}
	if recorded == nil && replacement.PID == 0 {
		return binding, false, nil
	}
	offline := replacement.PID == 0
	if !offline && (!app.observeTalkPane(observation, identity, binding) || observation.Err() != nil) {
		return binding, false, nil
	}
	var committed *core.Binding
	if err := app.store.Write(ctx, func(tx ports.StoreTx) error {
		now := uint64(wallClock{}.NowMs())
		var err error
		if offline {
			committed, err = tx.Bindings().RecordRuntimeLost(identity, *binding, now)
		} else {
			committed, err = tx.Bindings().RecoverRuntime(identity, *binding, *preferred, replacement, now)
		}
		return err
	}); err != nil {
		return nil, false, err
	}
	if committed == nil {
		return binding, false, nil
	}
	if !offline || binding.Session.RuntimeState != "ended" {
		app.refreshRuntimePaneBadge(ctx, root, *committed, false)
	}
	return committed, offline, nil
}

// observeTalkRuntimeOffline is native delivery::status's fresh sample after
// recovery. An inconclusive sample or a changed entry establishes nothing;
// normal delivery still has to prove its own live target before typing.
func (app application) observeTalkRuntimeOffline(ctx context.Context, identity core.Identity, binding *core.Binding) (bool, error) {
	if !app.canObserveTalkRuntime(binding) || binding.Session.Runtime == nil {
		return false, nil
	}
	observation, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if !app.observeTalkPane(observation, identity, binding) {
		return false, nil
	}
	state, err := app.live.runtimeLiveness(observation, *binding.Session.Runtime)
	if err != nil || observation.Err() != nil || state != runtime.Gone {
		return false, nil
	}
	current, currentBinding, err := app.sendNowRecipient(ctx, identity.ID)
	return current != nil && *current == identity && reflect.DeepEqual(currentBinding, binding), err
}

func (app application) canObserveTalkRuntime(binding *core.Binding) bool {
	return binding.Server.Host == "tmux" && binding.PaneIncarnation != nil &&
		app.caller.probe != nil && app.live.runtimeLiveness != nil
}

func (app application) observeTalkPane(ctx context.Context, identity core.Identity, binding *core.Binding) bool {
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	probe, err := app.caller.probe(ctx, pane)
	if err != nil {
		return false
	}
	state, observed := core.EvaluateBinding(identity, binding, probe)
	return state == core.BindingActive && observed.Incarnation != nil
}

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
}

// talkRecipientAvailability decides it with native's status reads: one,
// and for a present pane one more after recovery. It returns the binding
// recovery may have committed.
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
// tmux commands, which native's counts bind: each status read is one
// filtered list-panes (and the probe's server identity read when the
// listing is empty); TestNamedTalkPreparationMatchesNative holds both arms
// to native's list per row.
func (app application) talkRecipientAvailability(ctx context.Context, root home.Root, identity core.Identity,
	binding *core.Binding,
) (*core.Binding, talkAvailability, error) {
	var found talkAvailability
	if binding == nil {
		return binding, found, nil
	}
	if binding.Server.Host != "tmux" {
		if binding.Session.PlainProgram != nil && app.talkBindingPresent(ctx, root, identity, *binding) {
			found.notAgent = binding.Session.PlainProgram
		}
		return binding, found, nil
	}
	// Native delivery::status (:339-392): the first status read. Gone is
	// Offline and ends it; anything but Present is Unavailable, which
	// decides nothing here and leaves the answer to resolution's own read.
	present, lost := app.talkBindingStatus(ctx, identity, binding)
	if lost {
		found.offline = true
		return binding, found, nil
	}
	if !present {
		return binding, found, nil
	}
	// Recovery works from that observation and lists nothing itself, as
	// native recover (:274-334). The window between the observation and
	// its compare-and-set write is native's.
	binding, _, err := app.recoverTalkRuntime(ctx, root, identity, binding)
	if err != nil {
		return nil, found, err
	}
	// The second status read, after recovery, alone decides: the first
	// sample is never the final answer. Not Present here is Unavailable,
	// also when the pane was lost in between. For a present pane native
	// samples the recorded runtime again (host/driver.rs :242-260), also
	// after recovery wrote the loss, which keeps the key: only a fresh
	// Gone is Offline.
	if present, _ = app.talkBindingStatus(ctx, identity, binding); !present {
		return binding, found, nil
	}
	ended, err := app.observeTalkRuntimeOffline(ctx, identity, binding)
	if err != nil {
		return nil, found, err
	}
	switch {
	case ended:
		found.offline = true
	case binding.Session.PlainProgram != nil:
		found.notAgent = binding.Session.PlainProgram
	}
	return binding, found, nil
}

// talkBindingStatus is one status read of a tmux member: one scoped listing
// of its recorded server. present is the bound pane observed alive; lost is
// the proof that queues for the inbox. A tmux command that failed is
// neither, as native's probe turns it into Unknown (tmux/mod.rs :617-679).
func (app application) talkBindingStatus(ctx context.Context, identity core.Identity, binding *core.Binding) (present, lost bool) {
	probe, err := app.talkBindingProbe(ctx, *binding)
	if err != nil {
		return false, false
	}
	state, pane := core.EvaluateBinding(identity, binding, probe)
	return state == core.BindingActive && pane != nil && pane.Incarnation != nil, state == core.BindingEndpointLost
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
// same step, which touches an active binding; a listed pane that is not
// active is reconciled too and refused here, before anything is stored.
func (app application) resolveTalkRecipient(ctx context.Context, target string, identity core.Identity, binding *core.Binding,
) (*core.Binding, *output.Failure) {
	// Resolution's own read (native target.rs current_snapshot): it never
	// reuses a status read.
	probe, err := app.talkRecipientObservation(ctx, *binding)
	if err != nil {
		return nil, recipientEndpointFailure(ctx, binding.Server, err)
	}
	// Native reconciles every snapshot it got (binding/observation.rs
	// current_presence: reconcile_observed, then only an Active row is a
	// presence): a pane that is gone, or there without this binding's
	// marker, detaches the binding (retires a temporary identity on a lost
	// pane) and is refused below from the committed row. Only a read that
	// did not answer reconciles nothing.
	if probe.State != core.EndpointProbeLive {
		return binding, nil
	}
	reconciled, err := reconcileTargetEntry(ctx, app.store, bindingEntry{identity: &identity, binding: binding}, probe)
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

// talkRecipientObservation is resolution's own read of a tmux recipient:
// native current_snapshot, where a failed command or rows that cannot be
// read are an error and the recipient is refused before anything is stored
// (target.rs :147-153). The status reads before it keep the probe, as
// native delivery::status does. Go only: when no tmux client can be built
// the read proves nothing and returns no error, a state native does not
// have (its host session always exists); talk then goes on with the
// recorded binding and the send-time checks decide.
func (app application) talkRecipientObservation(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
	if binding.Server.Host != "tmux" || app.live.listing != nil || app.tmux == nil {
		return app.talkBindingProbe(ctx, binding)
	}
	client, err := app.tmux()
	if err != nil {
		return core.EndpointProbe{}, nil
	}
	return client.ObserveBindings(ctx, binding.Server, []string{binding.PaneID})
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
	if !offline && observation.Err() != nil {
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
	state, err := app.live.runtimeLiveness(observation, *binding.Session.Runtime)
	if err != nil || observation.Err() != nil || state != runtime.Gone {
		return false, nil
	}
	current, currentBinding, err := app.sendNowRecipient(ctx, identity.ID)
	return current != nil && *current == identity && reflect.DeepEqual(currentBinding, binding), err
}

func (app application) canObserveTalkRuntime(binding *core.Binding) bool {
	return binding.Server.Host == "tmux" && binding.PaneIncarnation != nil && app.live.runtimeLiveness != nil
}

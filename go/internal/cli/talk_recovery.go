package cli

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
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
	// contested is the recorded pane that runs on without the member's mark. It
	// may be somebody else's, so nothing is typed there and the request waits.
	contested *core.Binding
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
// Ported here, for a binding on any host: Offline (the host's probe no
// longer has the pane, or the recorded runtime ended and nothing replaced
// it: recoverTalkRuntime, observeTalkRuntimeOffline) and NotAgent. A plain
// program counts only for a binding that is present, as native checks
// presence first (:351-355, :382-386): a lost pane is Offline, and an ended
// built-in terminal is native's Ended, which the send-time refusal reports.
// Paused, Ended and Unavailable keep their send-time refusals
// (hostTalkRefusal).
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
	// Native delivery::status (:339-392), one sequence for every host
	// (host/driver.rs status :232-260): the first status read. Gone is
	// Offline and ends it; anything but Present is Unavailable, which
	// decides nothing here and leaves the answer to resolution's own read.
	present, lost := app.talkBindingStatus(ctx, root, identity, binding)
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
	if present, _ = app.talkBindingStatus(ctx, root, identity, binding); !present {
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

// talkBindingStatus is one status read of a member: one scoped read of its
// recorded server through its host. present is the bound pane observed
// alive; lost is the proof that queues for the inbox. A read that failed or
// did not answer is neither, as native's probe turns it into Unknown
// (tmux/mod.rs :617-679, host/driver.rs :245-251).
func (app application) talkBindingStatus(ctx context.Context, root home.Root, identity core.Identity, binding *core.Binding) (present, lost bool) {
	var probe core.EndpointProbe
	if binding.Server.Host == "tmux" {
		var err error
		if probe, err = app.talkBindingProbe(ctx, *binding); err != nil {
			return false, false
		}
	} else {
		probe = app.talkHostProbe(ctx, root, identity, *binding)
	}
	state, pane := core.EvaluateBinding(identity, binding, probe)
	return state == core.BindingActive && pane != nil && pane.Incarnation != nil, state == core.BindingEndpointLost
}

// talkHostProbe is that read on a host other than tmux. The built-in host
// answers from its supervisor: a terminal that ended or fell back to its
// shell is not a presence here, and native's Ended stays with the send-time
// refusal. An external host answers with native's ExternalDriver::probe
// (host/external/session.rs :611-646, host.ProbeExternalRecipient), in one
// driver call: the recorded server is Dead only when its process is seen
// gone or replaced, Live only when it is the same process and the driver
// answers, and unknown otherwise. A snapshot without the pane is the loss
// only on a server whose process start was verified; one that could not be
// verified proves nothing and nothing is queued for it. A pane the driver
// returned whose own start could not be sampled is still in the answer; it
// is then neither present nor lost here.
func (app application) talkHostProbe(ctx context.Context, root home.Root, identity core.Identity, binding core.Binding) core.EndpointProbe {
	if app.live.hostProbe != nil {
		return app.live.hostProbe(ctx, root, identity, binding)
	}
	observation, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if binding.Server.Host == "pty" {
		member, err := pty.ReadTerminalState(observation, root, identity, binding)
		if err != nil || member.Ended != nil || member.Shell {
			return core.EndpointProbe{}
		}
		marker := binding.Marker(identity)
		return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server, Panes: []core.PaneObservation{
			{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: &marker}}}
	}
	probe, err := host.ProbeExternalRecipient(observation, root, process.Runner{}, binding)
	if err != nil {
		return core.EndpointProbe{}
	}
	return probe
}

// resolveTalkRecipient is native target.rs resolve_identity (:135-169) as
// talk preparation runs it for a recipient that is not offline
// (preparation.rs :79-97), before anything is stored. A tmux command that
// failed is recipient_failure (:171-197). A live pane is reconciled in the
// same step, which touches an active binding; a listed pane that is not
// active is reconciled too and refused here, before anything is stored. Only
// a pane that runs on without the member's mark is not a refusal: contested is
// its binding, nothing may be typed there, and the request can wait for the
// identity in the inbox.
func (app application) resolveTalkRecipient(ctx context.Context, root home.Root, target string, identity core.Identity, binding *core.Binding,
) (active, contested *core.Binding, failure *output.Failure) {
	// Resolution's own read (native target.rs current_snapshot): it never
	// reuses a status read.
	probe, err := app.talkRecipientObservation(ctx, root, *binding)
	if err != nil {
		if binding.Server.Host == "pty" {
			// Both built-in terminals and members without a terminal have a
			// supervisor socket. A refused connection here precedes any send.
			if pty.SupervisorRefused(err) {
				return nil, nil, bindingFailure("RECONCILIATION_FAILED", fmt.Sprintf("%s is not accepting messages. Nothing was sent. Run %s workspace restore, then send the message again.", identity.Name, flavor.Binary), 1)
			}
			return nil, nil, builtInEndpointFailure(err, &binding.Server, directPTYEvidenceFailure())
		}
		return nil, nil, recipientEndpointFailure(ctx, binding.Server, err)
	}
	// Native reconciles every snapshot it got (binding/observation.rs
	// current_presence: reconcile_observed, then only an Active row is a
	// presence): a pane that is gone detaches the binding, or retires a
	// temporary identity, and is refused below from the committed row. A pane
	// without this binding's marker keeps the binding (#8844).
	// A read that did not answer reconciles nothing.
	if probe.State != core.EndpointProbeLive {
		return binding, nil, nil
	}
	reconciled, err := reconcileTargetEntry(ctx, root, app.store, bindingEntry{identity: &identity, binding: binding}, probe)
	if err != nil {
		// The request is stored only after this.
		failure := identityStateFailure(err)
		failure.Message += " Nothing was sent."
		return nil, nil, failure
	}
	if reconciled.state == core.BindingActive && reconciled.entry.binding != nil {
		return reconciled.entry.binding, nil, nil
	}
	// The write re-read the row and no longer finds the observed target
	// active: it was removed or rebound since the listing. Native refuses
	// from the committed state (target.rs :148-167), with talk's hint for
	// a saved identity (preparation.rs :82-95).
	if reconciled.entry.identity == nil {
		return nil, nil, identityMissing(target)
	}
	if reconciled.state == core.BindingMarkerMismatch && reconciled.entry.binding != nil {
		return nil, reconciled.entry.binding, nil
	}
	failure = inactiveCheckTarget(target)
	if reconciled.entry.identity.Lifetime == core.LifetimeSaved {
		failure.Suggestion = "A saved identity without an active pane receives plain `" + flavor.Binary +
			" talk <identity> <message>` through its inbox; run the command again."
	}
	return nil, nil, failure
}

// contestedInbox says why a request waits in the inbox though the recorded pane
// runs on, and how both the request and the pane are settled.
func contestedInbox(identity core.Identity, binding core.Binding) string {
	return fmt.Sprintf("Pane %s no longer carries the mark of %s and may belong to somebody else, so the request waits. %s pulls it with %s inbox --identity %s --json. %s",
		binding.PaneID, identity.Name, identity.Name, flavor.Binary, core.CommandWord(string(identity.Name)), contestedNextStep(identity, binding))
}

// contestedTalk refuses a talk to a pane ID: it names a pane, not a member, so
// there is no inbox to wait in.
func contestedTalk(identity core.Identity, binding core.Binding) *output.Failure {
	failure := bindingFailure("RECONCILIATION_FAILED", fmt.Sprintf(
		"Pane %s no longer carries the mark of %s and may belong to somebody else. Nothing was sent.", binding.PaneID, identity.Name), 1)
	failure.Suggestion = contestedNextStep(identity, binding)
	return failure
}

// talkRecipientObservation is resolution's own read of the recipient's
// host: native current_snapshot, where a failed command or rows that cannot
// be read are an error and the recipient is refused before anything is
// stored (target.rs :147-153). The status reads before it keep the probe,
// as native delivery::status does. An external host answers with its
// driver's scoped snapshot (host/external/session.rs snapshot :589-605,
// host.SnapshotExternalBinding), which keeps a returned pane whose process
// start could not be sampled: dropped, it would read as a lost pane and the
// reconcile would detach a binding that is there.
//
// The built-in host reads its recorded supervisor's snapshot
// (host/pty.rs :545-636), including its observed marker.
//
// Go only: when no tmux client can be built the read proves nothing and
// returns no error, a state native does not have (its host session always
// exists); talk then goes on with the recorded binding and the send-time
// checks decide.
func (app application) talkRecipientObservation(ctx context.Context, root home.Root, binding core.Binding) (core.EndpointProbe, error) {
	if binding.Server.Host != "tmux" {
		if app.live.hostSnapshot != nil {
			return app.live.hostSnapshot(ctx, root, binding)
		}
		if binding.Server.Host == "pty" {
			return pty.SnapshotMember(ctx, root, binding)
		}
		return host.SnapshotExternalBinding(ctx, root, process.Runner{}, binding)
	}
	if app.live.listing != nil || app.tmux == nil {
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

// canObserveTalkRuntime: the recorded runtime is a process on this machine
// whatever host shows its pane, so every host reads it the same way (native
// HostDriver::observed_runtime, runtime::binding_runtime).
func (app application) canObserveTalkRuntime(binding *core.Binding) bool {
	return binding.PaneIncarnation != nil && app.live.runtimeLiveness != nil
}

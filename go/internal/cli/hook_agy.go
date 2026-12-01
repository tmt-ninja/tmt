//go:build darwin || linux

package cli

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/exthooks"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) runAgyHook(ctx context.Context, root home.Root, body []byte, launch *hookCoordinates, activityOnly bool) (report hookReport) {
	// Native Agy always returns a provider object when no context was produced.
	defer func() {
		if report.context == "" {
			report.context = "{}"
		}
	}()
	stop, isStop := agy.DecodeStopCapture(body)
	var prompt agy.PreInvocation
	var tool agy.ToolActivity
	var isPrompt, isTool bool
	var startup agy.Startup
	if !isStop {
		prompt, isPrompt = agy.DecodePreInvocation(body)
		if !isPrompt {
			tool, isTool = agy.DecodeToolActivity(body)
			if !isTool {
				var ok bool
				startup, ok = agy.DecodeStartup(body)
				if !ok || startup.Transition != agy.StartupStarted {
					return hookReport{}
				}
			}
		}
	}
	// Like native observe_activity_event, this shortcut only rules out
	// completion when there is no sole matching Waiting provider session.
	if isTool && tool.Form == nil && !storage.HasWaitingAgyToolSession(ctx, root, tool.Session) {
		return hookReport{}
	}
	if isStop && activityOnly && agy.HasSetupStopObserver() {
		return hookReport{}
	}
	claim, probe, failure := app.caller.observeHook(ctx)
	if failure != nil || probe.Server.Host != "tmux" {
		return hookReport{}
	}
	store := app.store
	if store == nil {
		current, err := openExistingHookStore(ctx, root)
		if err != nil || current == nil {
			return hookReport{}
		}
		defer current.Close()
		store = current
	}
	if !isStop {
		app.drainProviderSnapshot(ctx, root, store)
	}

	endpoint := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	target, identity, err := readAgyHookTarget(ctx, store, endpoint)
	if err != nil {
		return hookReport{}
	}
	observer := runtime.Observer{Process: process.Runner{}}
	callerPID := os.Getpid()
	var original runtime.Incarnation
	if target == nil && launch == nil && !isStop && !isPrompt && !isTool {
		pane := bindingPane(probe, claim.pane)
		if pane == nil || pane.Marker != nil {
			return hookReport{}
		}
		original, err = observer.MainInPane(ctx, callerPID, int(pane.PID), "agy")
		if err != nil || !original.Valid() {
			return hookReport{}
		}
		bound := app.bindAgyRememberedStart(ctx, root, store, claim, probe, *pane, startup.Session)
		if bound == nil {
			text := unboundContextHint + "\n"
			return hookReport{context: encodeAgyContext("systemMessage", map[string]string{"systemMessage": text}, text)}
		}
		probe = *bound
		target, identity, err = readAgyHookTarget(ctx, store, endpoint)
	}
	if err != nil || target == nil || identity == nil {
		return hookReport{}
	}
	binding := target.Binding
	proved := proveAgyStartup(ctx, observer, callerPID, *identity, binding, probe, (isPrompt || isStop) && launch == nil)
	if !proved.Valid() || original.Valid() && proved != original {
		return hookReport{}
	}
	incarnation := core.ProcessIncarnation{PID: uint64(proved.PID), StartIdentity: proved.Start}
	var owner *core.ProcessIncarnation
	if launch != nil {
		if launch.IdentityID != binding.IdentityID || launch.BindingID != binding.ID ||
			!validHookIncarnation(launch.Owner) || launch.Owner.PID == incarnation.PID {
			return hookReport{}
		}
		owner = &launch.Owner
		inTree, err := observer.InProcessTree(ctx, proved.PID, int(owner.PID), int(binding.PanePID))
		if err != nil || !inTree {
			return hookReport{}
		}
		liveOwner, err := observer.Observe(ctx, int(owner.PID))
		if err != nil || liveOwner.Match(runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}) != runtime.Alive {
			return hookReport{}
		}
		fresh, err := observer.Observe(ctx, proved.PID)
		if err != nil || fresh.Match(proved) != runtime.Alive {
			return hookReport{}
		}
	}
	if isStop {
		if owner == nil && !stop.Interrupted && binding.Session == (core.BindingSessionState{RuntimeState: "unknown"}) {
			target = adoptAgySession(ctx, store, *target, incarnation, stop.Session)
			if target == nil {
				return hookReport{}
			}
		}
		app.captureAgyStop(ctx, root, store, *target, owner, incarnation, stop, activityOnly)
		return hookReport{}
	}
	if isPrompt {
		if owner != nil && binding.Session.ProviderSessionID == nil {
			if prompt.Invocation != 1 {
				return hookReport{}
			}
			return startAgyPrompt(ctx, root, store, *target, probe, owner, incarnation, ports.RuntimeIncumbentUnproved, prompt)
		}
		if owner == nil && binding.Session == (core.BindingSessionState{RuntimeState: "unknown"}) {
			adopted := adoptAgySession(ctx, store, *target, incarnation, prompt.Session)
			if adopted == nil {
				if prompt.Invocation == 1 && incarnation.PID != binding.PanePID {
					return startAgyPrompt(ctx, root, store, *target, probe, nil, incarnation, ports.RuntimeIncumbentUnproved, prompt)
				}
				return hookReport{}
			}
			target = adopted
		} else if owner == nil && prompt.Invocation == 1 {
			evidence := observeAgyIncumbent(ctx, observer, binding, incarnation)
			if evidence != ports.RuntimeIncumbentUnproved {
				return startAgyPrompt(ctx, root, store, *target, probe, nil, incarnation, evidence, prompt)
			}
		}
		return publishAgyPrompt(ctx, root, store, *target, probe, owner, incarnation, prompt)
	}
	if isTool {
		recordAgyToolActivity(ctx, store, *target, owner, incarnation, tool)
		return hookReport{}
	}
	evidence := ports.RuntimeIncumbentUnproved
	if owner == nil && binding.Session != (core.BindingSessionState{RuntimeState: "unknown"}) {
		evidence = observeAgyIncumbent(ctx, observer, binding, incarnation)
		if evidence == ports.RuntimeIncumbentUnproved {
			return hookReport{}
		}
	}
	admitted := commitAgyStartup(ctx, store, ports.AgyStartupObservation{
		Target: *target, Owner: owner, Runtime: incarnation, IncumbentEvidence: evidence,
		Session: startup.Session, Model: startup.Model, ObservedAtMs: hookNowMs(),
	})
	if !admitted || owner != nil && binding.Session.RuntimeState != "running" {
		return hookReport{}
	}
	var expected *core.BindingSessionState
	if evidence != ports.RuntimeIncumbentUnproved {
		expected = &core.BindingSessionState{RuntimeState: "running", Runtime: &incarnation,
			ProviderSessionID: &startup.Session, LastTransition: new(string(core.LaunchTransitionStarted))}
	}
	text, ok := hookStartContextTextWithSession(ctx, root, binding, startup.Session, probe, false, expected)
	if !ok {
		return hookReport{}
	}
	return hookReport{context: encodeAgyContext("systemMessage", map[string]string{"systemMessage": text}, text)}
}

func observeAgyIncumbent(ctx context.Context, observer runtime.Observer, binding core.Binding, candidate core.ProcessIncarnation) ports.RuntimeIncumbentEvidence {
	old := binding.Session.Runtime
	if old == nil || *old == candidate || candidate.PID == binding.PanePID || !validHookIncarnation(*old) {
		return ports.RuntimeIncumbentUnproved
	}
	expected := runtime.Incarnation{PID: int(old.PID), Start: old.StartIdentity}
	observation, err := observer.Observe(ctx, expected.PID)
	if err != nil {
		return ports.RuntimeIncumbentUnproved
	}
	classification := observation.Match(expected)
	if classification != runtime.Gone && classification != runtime.Alive {
		return ports.RuntimeIncumbentUnproved
	}
	// Native refused_start rechecks the movable candidate after observing the
	// incumbent. The old liveness observation cannot verify the new process.
	current, err := observer.MainInPane(ctx, int(candidate.PID), int(binding.PanePID), "agy")
	if err != nil || (core.ProcessIncarnation{PID: uint64(current.PID), StartIdentity: current.Start}) != candidate {
		return ports.RuntimeIncumbentUnproved
	}
	if classification == runtime.Gone {
		return ports.RuntimeIncumbentGone
	}
	return ports.RuntimeIncumbentAlive
}

func commitAgyStartup(ctx context.Context, store ports.Store, event ports.AgyStartupObservation) bool {
	var admitted bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		admitted, err = tx.Bindings().ObserveAgyStartup(event)
		return err
	})
	return err == nil && admitted
}

// Native observe_bound_main_event_with admits the session as Resumed, then
// commits the prompt against the new snapshot in a separate transaction.
func startAgyPrompt(ctx context.Context, root home.Root, store ports.Store, target ports.AgyHookTarget,
	probe core.EndpointProbe, owner *core.ProcessIncarnation, runtime core.ProcessIncarnation,
	evidence ports.RuntimeIncumbentEvidence, event agy.PreInvocation,
) hookReport {
	if !commitAgyStartup(ctx, store, ports.AgyStartupObservation{
		Target: target, Owner: owner, Runtime: runtime, FirstPreInvocation: true, IncumbentEvidence: evidence,
		Session: event.Session, Model: event.Model, ObservedAtMs: hookNowMs(),
	}) {
		return hookReport{}
	}
	binding := target.Binding
	expected := binding.Session
	if owner == nil {
		expected.RuntimeState = "running"
		expected.Runtime = &runtime
		expected.LaunchOwner = nil
	}
	expected.ProviderSessionID = &event.Session
	expected.LastTransition = new(string(core.LaunchTransitionResumed))
	expected.StartRefusal = nil
	fresh, identity, err := readAgyHookTarget(ctx, store, binding.EndpointKey())
	if err != nil || fresh == nil || identity == nil || fresh.Binding.ID != binding.ID ||
		!reflect.DeepEqual(fresh.Binding.Session, expected) {
		return hookReport{}
	}
	if state, _ := core.EvaluateBinding(*identity, &fresh.Binding, probe); state != core.BindingActive {
		return hookReport{}
	}
	if !commitAgyPrompt(ctx, root, store, *fresh, owner, runtime, event) {
		return hookReport{}
	}
	text, ok := hookStartContextTextWithSession(ctx, root, fresh.Binding, event.Session, probe, false, &expected)
	if !ok {
		return hookReport{}
	}
	return hookReport{context: encodeAgyContext("systemMessage", map[string]string{"systemMessage": text}, text)}
}

// Native adopt_initial_session learns coordinates before processing the
// event. A fresh snapshot fences the separate prompt or capture path.
func adoptAgySession(ctx context.Context, store ports.Store, target ports.AgyHookTarget,
	runtime core.ProcessIncarnation, session string,
) *ports.AgyHookTarget {
	if !commitAgyStartup(ctx, store, ports.AgyStartupObservation{
		Target: target, Runtime: runtime, InitialAdoption: true,
		Session: session, ObservedAtMs: hookNowMs(),
	}) {
		return nil
	}
	binding := target.Binding
	binding.Session = core.BindingSessionState{RuntimeState: "running", Runtime: &runtime,
		ProviderSessionID: &session, LastTransition: new(string(core.LaunchTransitionStarted))}
	fresh, _, err := readAgyHookTarget(ctx, store, binding.EndpointKey())
	if err != nil || fresh == nil || !reflect.DeepEqual(fresh.Binding, binding) {
		return nil
	}
	return fresh
}

func (app application) captureAgyStop(ctx context.Context, root home.Root, store ports.Store,
	target ports.AgyHookTarget, owner *core.ProcessIncarnation, incarnation core.ProcessIncarnation, stop agy.StopCapture, activityOnly bool,
) {
	capture, ok := store.(ports.CaptureStore)
	if !ok {
		return
	}
	input := ports.HookCapturePreparation{
		Expected: target.Binding, CaptureSelectionFingerprint: target.CaptureSelectionFingerprint,
		Driver: "agy", Runtime: incarnation, ProviderSession: stop.Session, Model: stop.Model,
		Continuation: stop.Continuation, Interrupted: stop.Interrupted, ObservedAtMs: hookNowMs(),
	}
	if owner != nil {
		input.Owner = *owner
	}
	if !stop.Interrupted && !activityOnly {
		input.Final = stop.Final
	}
	prepared, err := capture.PrepareHookCapture(ctx, input)
	if err != nil || prepared == nil || !hookCommitAllowed(ctx) {
		return
	}
	_, _ = app.publishPreparedProviderCapture(ctx, root, capture, *prepared)
}

func recordAgyToolActivity(ctx context.Context, store ports.Store, target ports.AgyHookTarget,
	owner *core.ProcessIncarnation, runtime core.ProcessIncarnation, event agy.ToolActivity,
) {
	kind := ports.AgyToolFinished
	if event.Form != nil {
		kind = ports.AgyApprovalPrompt
	}
	var waitingSince *uint64
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		waitingSince, err = tx.Bindings().ObserveAgyToolActivity(ports.AgyToolActivityObservation{
			Target: target, Owner: owner, Runtime: runtime, Session: event.Session, Kind: kind,
			Model: event.Model, ObservedAtMs: hookNowMs(),
		})
		return err
	})
	forms, canRecord := store.(ports.ProviderFormStore)
	if err != nil || waitingSince == nil || event.Form == nil || !canRecord || !commitWindowOpen(ctx, time.Now()) {
		return
	}
	// This observation is best-effort after activity committed. Antigravity
	// has no captured client key plan, so ProviderVersion remains nil.
	binding := target.Binding
	_, _ = forms.RecordProviderForm(ctx, ports.ProviderFormObservation{
		BindingID: binding.ID, IdentityID: binding.IdentityID, Session: event.Session,
		Form: *event.Form, ToolUseID: event.ToolUseID, WaitingSinceMs: *waitingSince, OpenedAtMs: hookNowMs(),
	})
}

// bindAgyRememberedStart supplies only the exact identity choice and frozen
// pane to the existing reservation/publish/activate binder. It cannot
// provision a root or replace a marker found after the initial proof.
func (app application) bindAgyRememberedStart(ctx context.Context, root home.Root, store ports.Store, claim callerClaim,
	probe core.EndpointProbe, pane core.PaneObservation, session string,
) *core.EndpointProbe {
	var candidate *core.ResumeSnapshot
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		candidate, err = tx.Bindings().ReadAgyRememberedStart(session)
		return err
	})
	if err != nil || candidate == nil || candidate.Selected == nil || candidate.Selected.Mode != "default" ||
		pane.Incarnation == nil || !commitWindowOpen(ctx, time.Now()) {
		return nil
	}
	// A direct TMUX claim originally supplies only a socket/PID. Freeze the
	// verified server and pane incarnation for every binder probe.
	claim.server = probe.Server
	claim.process = core.ProcessIncarnation{PID: pane.PID, StartIdentity: *pane.Incarnation}
	binder := newBindingCLI(store, app.caller.lookup)
	binder.root = root
	entry, failure := binder.bind(ctx, claim.pane, claim, bindingSelection{id: candidate.Identity.ID, agyStart: candidate})
	if failure != nil || entry.identity == nil || entry.binding == nil || entry.identity.ID != candidate.Identity.ID {
		return nil
	}
	fresh, err := binder.host.ProbeBinding(ctx, claim.pane)
	state, _ := core.EvaluateBinding(*entry.identity, entry.binding, fresh)
	if err != nil || !claim.matchesProbe(fresh) || state != core.BindingActive {
		return nil
	}
	return &fresh
}

func readAgyHookTarget(ctx context.Context, store ports.Store, endpoint core.EndpointKey) (*ports.AgyHookTarget, *core.Identity, error) {
	var target *ports.AgyHookTarget
	var identity *core.Identity
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		target, err = tx.Bindings().ReadAgyHookTarget(endpoint)
		if err == nil && target != nil {
			identity, err = tx.Identities().FindByID(target.Binding.IdentityID)
		}
		return err
	})
	return target, identity, err
}

func proveAgyStartup(ctx context.Context, observer runtime.Observer, caller int,
	identity core.Identity, binding core.Binding, probe core.EndpointProbe, allowPaneProcess bool,
) runtime.Incarnation {
	state, pane := core.EvaluateBinding(identity, &binding, probe)
	if state != core.BindingActive || pane == nil || pane.Incarnation == nil || binding.PaneIncarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation {
		return runtime.Incarnation{}
	}
	main, err := observer.MainInPane(ctx, caller, int(binding.PanePID), "agy")
	if err != nil || !main.Valid() || uint64(main.PID) == binding.PanePID && (!allowPaneProcess || main.Start != *binding.PaneIncarnation) {
		return runtime.Incarnation{}
	}
	// Native Agy movable_process rechecks the already-selected process as
	// the pane's main provider and re-observes its exact start incarnation.
	current, err := observer.MainInPane(ctx, main.PID, int(binding.PanePID), "agy")
	if err != nil || current != main {
		return runtime.Incarnation{}
	}
	return main
}

func encodeAgyContext(kind string, value any, text string) string {
	if text == "" || len(text) > hookContextLimit {
		return ""
	}
	payload, err := json.Marshal(map[string]any{"injectSteps": []any{
		map[string]any{kind: value},
	}})
	if err != nil {
		return ""
	}
	return string(payload)
}

func publishAgyPrompt(ctx context.Context, root home.Root, store ports.Store, target ports.AgyHookTarget,
	probe core.EndpointProbe, owner *core.ProcessIncarnation, runtime core.ProcessIncarnation, event agy.PreInvocation,
) hookReport {
	binding := target.Binding
	state := binding.Session
	if state.RuntimeState != "running" || !reflect.DeepEqual(state.LaunchOwner, owner) || state.PlainProgram != nil ||
		state.Runtime == nil || *state.Runtime != runtime || state.ProviderSessionID == nil || *state.ProviderSessionID != event.Session {
		return hookReport{}
	}
	var displayed *core.RuntimeDisplay
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		displayed, err = tx.Bindings().ReadRuntimeDisplay(binding.IdentityID)
		return err
	})
	if err != nil || displayed == nil || displayed.Driver != "agy" || displayed.Mode != "default" || displayed.Session != event.Session {
		return hookReport{}
	}
	snapshot, err := storage.ReadCallerContext(ctx, root, binding.EndpointKey(), hookNowMs())
	if err != nil || snapshot == nil || !reflect.DeepEqual(snapshot.Binding, binding) {
		return hookReport{}
	}
	if current, _ := core.EvaluateBinding(snapshot.Identity, &snapshot.Binding, probe); current != core.BindingActive {
		return hookReport{}
	}
	render, cancel := renderContext(ctx)
	contributions := exthooks.ContextContributions(render, root, process.Runner{}, snapshot.Identity.ID)
	text := agyPromptContext(*snapshot, contributions)
	cancel()

	// A consented extension can run during rendering. Re-read the exact
	// binding and preferences after it returns before trying the writer CAS.
	current, identity, err := readAgyHookTarget(ctx, store, binding.EndpointKey())
	if err != nil || current == nil || identity == nil || !reflect.DeepEqual(*current, target) {
		return hookReport{}
	}
	if status, _ := core.EvaluateBinding(*identity, &current.Binding, probe); status != core.BindingActive {
		return hookReport{}
	}
	if !commitAgyPrompt(ctx, root, store, target, owner, runtime, event) || text == "" {
		return hookReport{}
	}
	return hookReport{context: encodeAgyContext("ephemeralMessage", text, text)}
}

func commitAgyPrompt(ctx context.Context, root home.Root, store ports.Store, target ports.AgyHookTarget,
	owner *core.ProcessIncarnation, runtime core.ProcessIncarnation, event agy.PreInvocation,
) bool {
	observation := ports.AgyPreInvocationObservation{
		Target: target, Owner: owner, Runtime: runtime, Session: event.Session, Invocation: event.Invocation, Model: event.Model,
		Prompt: event.Prompt, ObservedAtMs: hookNowMs(),
	}
	if event.Prompt != nil && core.HasKeepPromptPrefix(*event.Prompt) {
		if setting, err := configuredUserNameResolver(root)(); err == nil {
			if person, err := api.ReadConfiguredPerson(ctx, store, setting); err == nil && person != nil {
				observation.KeepOwner = &person.ID
			}
		}
	}
	var admitted bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		admitted, err = tx.Bindings().ObserveAgyPreInvocation(observation)
		return err
	})
	return err == nil && admitted
}

func agyPromptContext(snapshot core.CallerContextSnapshot, contributions []exthooks.ContextContribution) string {
	var incoming string
	if snapshot.Incoming != 0 {
		hint := callerContextWork(snapshot.Identity.ID, "inbox", snapshot.Incoming)
		incoming = fmt.Sprintf("Incoming X items: %d unacknowledged; pull with %s\n", hint.Count, hint.Inspect)
	}
	lines := make([]string, 0, len(contributions))
	length := len(incoming)
	for _, item := range contributions {
		// Native serde JSON quotes the summary without escaping Unicode line separators.
		summary, err := json.Marshal(item.Summary)
		if err != nil {
			continue
		}
		line := fmt.Sprintf("Extension %s (informational): %s\n", item.Extension, summary)
		lines = append(lines, line)
		length += len(line)
	}
	if length <= hookContextLimit {
		return incoming + strings.Join(lines, "")
	}
	const shortened = "Context shortened to the output limit.\n"
	for len(lines) != 0 && length+len(shortened) > hookContextLimit {
		length -= len(lines[len(lines)-1])
		lines = lines[:len(lines)-1]
	}
	return incoming + strings.Join(lines, "") + shortened
}

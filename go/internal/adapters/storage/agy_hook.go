package storage

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const agyDriver = core.DriverAgy

func (r bindingRows) ReadAgyHookTarget(endpoint core.EndpointKey) (*ports.AgyHookTarget, error) {
	binding, err := r.FindByEndpoint(endpoint)
	if err != nil || binding == nil {
		return nil, err
	}
	fingerprint, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil {
		return nil, err
	}
	selection, err := captureSelectionFingerprint(r.records, binding.ID)
	if err != nil {
		return nil, err
	}
	return &ports.AgyHookTarget{Binding: *binding, PreferencesFingerprint: fingerprint, CaptureSelectionFingerprint: selection}, nil
}

// ReadRememberedStart is native storage/context.rs
// context_by_remembered_session: a snapshot only for the sole unretired saved
// identity whose remembered session for harness is session, bound or not. A
// retained session grants no bind.
func (r bindingRows) ReadRememberedStart(harness core.DriverName, session string) (*core.ResumeSnapshot, error) {
	if !validStart(session) {
		return nil, nil
	}
	ids, err := scanRows(r.records, `SELECT p.identity_id FROM identity_session_preferences p
		JOIN identities i ON i.id=p.identity_id
		WHERE i.retired_at_ms IS NULL AND i.lifetime='saved'
		  AND p.provider_session_id=? AND p.remembered_harness=? LIMIT 2`,
		func(row scanner) (core.IdentityID, error) {
			var id core.IdentityID
			err := row.Scan(&id)
			return id, err
		}, session, harness)
	if err != nil || len(ids) != 1 {
		return nil, err
	}
	return r.ReadResume(ids[0])
}

// HasWaitingAgyToolSession implements native's sole-session read-only
// shortcut. A positive result never supplies callback or write authority.
func HasWaitingAgyToolSession(ctx context.Context, root home.Root, session string) bool {
	waiting := false
	err := withCurrentReadOnlyDatabase(ctx, root, "Antigravity tool activity", callerContextWaitMs, func(r records) error {
		_, activity, err := readAgyToolActivity(r, session)
		waiting = activity != nil && activity.State == "waiting"
		return err
	})
	return err == nil && waiting
}

func readAgyToolActivity(r records, session string) (core.BindingID, *launchActivity, error) {
	type toolSession struct {
		binding core.BindingID
		state   *core.ResumeDriverState
	}
	sessions, err := scanRows(r, `SELECT b.id,p.driver_state,p.driver_state_version
		FROM bindings b JOIN identities i ON i.id=b.identity_id
		JOIN identity_session_preferences p ON p.identity_id=b.identity_id
		WHERE i.retired_at_ms IS NULL AND b.observed_provider_session_id=?1
		  AND p.provider_session_id=?1 AND p.remembered_harness='agy' LIMIT 2`,
		func(row scanner) (toolSession, error) {
			var found toolSession
			var raw *string
			var version *uint16
			err := row.Scan(&found.binding, &raw, &version)
			if err == nil && raw != nil && version != nil {
				found.state = &core.ResumeDriverState{JSON: *raw, Version: *version}
			}
			return found, err
		}, session)
	if err != nil || len(sessions) != 1 {
		return "", nil, err
	}
	found := sessions[0]
	state := readDriverState(found.state)
	if state == nil || state.activity == nil || state.activity.Session != session {
		return "", nil, nil
	}
	return found.binding, state.activity, nil
}

func (r bindingRows) ObserveAgyStartup(event ports.AgyStartupObservation) (bool, error) {
	target := event.Target
	expected := &target.Binding
	old := expected.Session
	session := old
	if !event.InitialAdoption {
		session.StartRefusal = nil
	}
	sameStart := event.Owner == nil && !event.InitialAdoption &&
		old.LaunchOwner == nil && old.PlainProgram == nil && old.Runtime != nil && *old.Runtime == event.Runtime &&
		old.ProviderSessionID != nil
	samePlain := event.Owner == nil && !event.InitialAdoption && !event.FirstPreInvocation &&
		event.IncumbentEvidence == ports.RuntimeIncumbentUnproved && expected.MatchesSessionlessPlainRuntime(event.Runtime)
	ptySameStart := expected.Server.Host == "pty" && sameStart && !event.FirstPreInvocation && expected.PaneIncarnation != nil
	allowPaneProcess := samePlain || event.InitialAdoption || event.FirstPreInvocation && sameStart || ptySameStart
	emptyPTYStart := event.Owner == nil && !event.FirstPreInvocation &&
		session == (core.BindingSessionState{RuntimeState: "unknown"})
	replacement := event.IncumbentEvidence != ports.RuntimeIncumbentUnproved
	ptyStartup := expected.Server.Host == "pty" &&
		(!replacement && (event.Owner != nil || emptyPTYStart || ptySameStart || samePlain) ||
			replacement && !event.FirstPreInvocation && expected.PaneIncarnation != nil)
	externalStartup := externalAgyBinding(expected) && event.Owner == nil && !event.InitialAdoption && !event.FirstPreInvocation
	// A managed launch in an approved external pane is fenced like tmux:
	// native observes every provider's callback through for_verified_caller
	// and its storage has no host gate; the owner, intent and process
	// fences below stay exact.
	externalManaged := externalAgyBinding(expected) && event.Owner != nil
	if (expected.Server.Host != "tmux" && !ptyStartup && !externalStartup && !externalManaged) || !event.IncumbentEvidence.Valid() ||
		event.Runtime.PID == expected.PanePID && (!allowPaneProcess || expected.PaneIncarnation == nil ||
			*expected.PaneIncarnation != event.Runtime.StartIdentity) ||
		!safeTime(event.Runtime.PID) || !validStart(event.Runtime.StartIdentity) ||
		!validStart(event.Session) || !safeTime(event.ObservedAtMs) || event.Model != nil && !validHookModel(*event.Model) {
		return false, nil
	}
	if event.InitialAdoption && (event.Owner != nil || event.FirstPreInvocation || event.Model != nil) {
		return false, nil
	}
	if replacement && !validAgyReplacement(event) {
		return false, nil
	}
	if samePlain && old.RuntimeState == "ended" {
		return false, nil
	}
	if event.Owner == nil && !replacement && !sameStart && !samePlain && session != (core.BindingSessionState{RuntimeState: "unknown"}) {
		return false, nil
	}
	current, err := r.FindByIdentity(expected.IdentityID)
	if err != nil || !matchBinding(current, expected, false) {
		return false, err
	}
	fingerprint, err := launchPreferencesFingerprint(r.records, expected.ID)
	if err != nil || fingerprint != target.PreferencesFingerprint {
		return false, err
	}
	if event.Owner != nil {
		return r.observeManagedAgyStartup(event, fingerprint)
	}
	preferences, err := r.readResumeSelection(core.Identity{ID: expected.IdentityID})
	if err != nil {
		return false, err
	}
	var previous *decodedDriverState
	var selection *core.ResumeSnapshot
	sessionChanged := false
	remembered := preferences.Selected
	plain := replacement && old.PlainProgram != nil
	switch {
	case event.InitialAdoption:
		if remembered != nil {
			return false, nil
		}
		var retained bool
		err = r.one("SELECT EXISTS(SELECT 1 FROM identity_resume_records WHERE identity_id=?)", expected.IdentityID).Scan(&retained)
		if err != nil || retained {
			return false, err
		}
	case !samePlain && remembered != nil && remembered.Driver == agyDriver:
		if remembered.Mode != "default" {
			return false, nil
		}
		if sameStart {
			sessionChanged = *old.ProviderSessionID != event.Session
			// Native AgyObservation::propose can replace the key of the
			// same process only at an observed conversation boundary.
			unknown := old.RuntimeState == "unknown"
			turnover := unknown && old.LastTransition != nil && (*old.LastTransition == "ended" ||
				event.FirstPreInvocation && *old.LastTransition == "resumed")
			requiredSession := *old.ProviderSessionID
			if event.FirstPreInvocation {
				// Running with the exact key is ordinary activity. The
				// lifecycle fallback is only for the remembered prompt.
				if !unknown {
					return false, nil
				}
				requiredSession = event.Session
			}
			if old.RuntimeState == "ended" || sessionChanged && !turnover ||
				remembered.ProviderSession != requiredSession {
				return false, nil
			}
		} else if remembered.ProviderSession != event.Session && (!replacement || event.FirstPreInvocation) {
			return false, nil
		}
		previous = readDriverState(remembered.State)
	default:
		if !samePlain && (sameStart || event.FirstPreInvocation || !plain &&
			(remembered != nil || preferences.PreferredDriver != nil && *preferences.PreferredDriver != agyDriver)) {
			return false, nil
		}
		// Native launched(Agy) restores any retained Agy state and channel
		// before remember replaces the admitted session coordinates.
		selection, err = r.readResumeDriverChoice(preferences.Identity, agyDriver)
		if err != nil {
			return false, err
		}
		if selection.Selected != nil {
			previous = readDriverState(selection.Selected.State)
		}
	}
	var retainedOwner *core.ProcessIncarnation
	var ownerPID, ownerStart any
	if samePlain && old.LaunchOwner != nil {
		retainedOwner = old.LaunchOwner
		ownerPID, ownerStart = retainedOwner.PID, retainedOwner.StartIdentity
	}
	state, version, err := agyStartDocument(event, previous, retainedOwner != nil)
	if err != nil {
		return false, err
	}
	transition := core.LaunchTransitionStarted
	if event.FirstPreInvocation {
		transition = core.LaunchTransitionResumed
	}
	ok, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='running',last_transition=?,
		runtime_pid=?,runtime_start_identity=?,observed_provider_session_id=?,runtime_start_refusal=NULL,
		launch_owner_pid=?,launch_owner_start_identity=?,plain_program=NULL WHERE id=?`,
		transition, event.Runtime.PID, event.Runtime.StartIdentity, event.Session, ownerPID, ownerStart, expected.ID))
	if err := requiredMutation(ok, err, "binding changed during Antigravity startup"); err != nil {
		return false, err
	}
	// Native set_state confirms the old run's open Digest continuation
	// when run_replaced sees a different incarnation or a changed session.
	if replacement || sessionChanged {
		if err := endDigestContinuation(r.records, expected.IdentityID, event.ObservedAtMs); err != nil {
			return false, err
		}
	}
	if replacement || sessionChanged || samePlain || event.InitialAdoption || event.FirstPreInvocation && !sameStart {
		if err := r.closeBindingCapture(expected.ID, event.ObservedAtMs); err != nil {
			return false, err
		}
	}
	if event.InitialAdoption {
		// Native commit_initial_session remembers coordinates while keeping
		// the preferred driver and nullable channel of the empty selection.
		ok, err := r.rememberInitialSession(expected.IdentityID, agyDriver, "default", event.Session)
		return ok, requiredMutation(ok, err, "Antigravity preferences changed during initial adoption")
	}
	if selection != nil {
		if err := r.selectRememberedDriver(expected.IdentityID, agyDriver, selection.PreferredChannel); err != nil {
			return false, err
		}
	}
	if err := r.rememberDriverSession(expected.IdentityID, agyDriver, "default", event.Session, state, version); err != nil {
		return false, err
	}
	if retainedOwner == nil {
		return true, nil
	}
	owner := *retainedOwner
	if err := r.AssociateLaunchPreset(expected.IdentityID, expected.ID, owner, nil); err != nil {
		return false, err
	}
	intent, err := r.findLaunchIntent(ports.LaunchIntent{Expected: *expected, Owner: owner})
	if err != nil || intent == nil {
		return err == nil, err
	}
	settled, err := r.settleProviderLaunchIntent(expected.ID, owner, "admitted", nil, nil)
	return settled, requiredMutation(settled, err, "Antigravity intent changed during plain startup")
}

func externalAgyBinding(binding *core.Binding) bool {
	host := binding.Server.Host
	return host != "" && host != "tmux" && host != "pty" && binding.PaneIncarnation != nil
}

// RecordAgyStartRefusal mirrors native record_start_refusal and set_session_state.
func (r bindingRows) RecordAgyStartRefusal(event ports.AgyStartRefusalObservation) (bool, error) {
	expected := &event.Target.Binding
	session := expected.Session
	session.StartRefusal = nil
	ptyStartup := expected.Server.Host == "pty" &&
		(session.Runtime != nil || session == (core.BindingSessionState{RuntimeState: "unknown"}))
	if (expected.Server.Host != "tmux" && !ptyStartup && !externalAgyBinding(expected)) || expected.PaneIncarnation == nil ||
		!event.Reason.Valid() || !validStart(event.Session) || !safeTime(event.ObservedAtMs) {
		return false, nil
	}
	current, err := r.FindByIdentity(expected.IdentityID)
	if err != nil || !matchBinding(current, expected, false) {
		return false, err
	}
	fingerprint, err := launchPreferencesFingerprint(r.records, expected.ID)
	if err != nil || fingerprint != event.Target.PreferencesFingerprint {
		return false, err
	}
	return r.recordStartRefusal(expected, agyDriver, event.Session, event.Reason, event.ObservedAtMs)
}

// recordStartRefusal is native record_start_refusal's write for a binding the
// caller matched in this transaction: set_session_state with only the start
// refusal changed, which also leaves a non-running runtime's input closed.
func (r bindingRows) recordStartRefusal(expected *core.Binding, driver core.DriverName, session string,
	reason ports.StartRefusalReason, observedAtMs uint64,
) (bool, error) {
	if !reason.Valid() || !validStart(session) || !safeTime(observedAtMs) {
		return false, nil
	}
	// Native bindings/session.rs uses serde_json's preserved insertion order.
	document, err := jsonv2.Marshal(struct {
		Driver  core.DriverName          `json:"driver"`
		Session string                   `json:"session"`
		Reason  ports.StartRefusalReason `json:"reason"`
		AtMs    uint64                   `json:"atMs"`
	}{driver, session, reason, observedAtMs})
	if err != nil {
		return false, err
	}
	ok, err := affectedOne(r.exec("UPDATE bindings SET runtime_start_refusal=? WHERE id=?",
		string(document), expected.ID))
	if err != nil || !ok || expected.Session.RuntimeState == "running" {
		return ok, err
	}
	if err := endDigestContinuation(r.records, expected.IdentityID, observedAtMs); err != nil {
		return false, err
	}
	_, err = r.exec("UPDATE capture_batches SET closed_ms=? WHERE binding_id=? AND closed_ms IS NULL",
		observedAtMs, expected.ID)
	return err == nil, err
}

// AgyObservation::propose only accepts a different incarnation after exact
// loss or when a live incumbent has recorded its Ended transition.
func validAgyReplacement(event ports.AgyStartupObservation) bool {
	binding := event.Target.Binding
	old := binding.Session
	if event.Owner != nil || event.InitialAdoption || old.PlainProgram != nil && event.FirstPreInvocation ||
		old.Runtime == nil || *old.Runtime == event.Runtime || event.Runtime.PID == binding.PanePID {
		return false
	}
	return event.IncumbentEvidence == ports.RuntimeIncumbentGone ||
		event.IncumbentEvidence == ports.RuntimeIncumbentAlive &&
			old.LastTransition != nil && *old.LastTransition == "ended"
}

func agyStartDocument(event ports.AgyStartupObservation, previous *decodedDriverState, owned bool) (*string, *uint16, error) {
	// Native after_start keeps a readable launch model on an unreported
	// start. Observed model and usage do not cross the start.
	var model *string
	if previous != nil {
		model = previous.model
	}
	document := map[string]json.RawMessage{}
	version := uint16(1)
	if event.Model != nil {
		model = event.Model
		if err := recordHookModel(document, *model, event.ObservedAtMs); err != nil {
			return nil, nil, err
		}
		version = 5
	}
	if model != nil {
		value, err := json.Marshal(*model)
		if err != nil {
			return nil, nil, err
		}
		document["model"] = value
	}
	var state string
	var err error
	switch {
	case owned:
		// Native after_launch_start retains only this runtime's newer
		// activity. Otherwise Agy's false startup_ready fences Idle.
		if previous != nil && previous.activity != nil && previous.activity.PID == event.Runtime.PID &&
			previous.activity.Start == event.Runtime.StartIdentity {
			state, version, err = runtimeActivityDocument(document, previous.activity)
		} else {
			state, version, err = suppressStartupIdle(document, event.Session, event.Runtime)
		}
	case len(document) == 0:
		return nil, nil, nil
	default:
		state, err = encodeDriverState(document)
	}
	if err != nil {
		return nil, nil, err
	}
	return &state, &version, nil
}

type agyActivityState struct {
	raw      *string
	version  *uint16
	document map[string]json.RawMessage
	previous *launchActivity
	// sessionWaiting is the stored activity read as native's NotWaiting
	// shortcut reads it (provider_hook_command.rs:2475-2483): the same provider
	// session in a waiting period, whatever incarnation recorded it. previous
	// is that activity only when the verified runtime recorded it.
	sessionWaiting bool
}

// errAgyActivityFence says the binding or its preferences changed after the
// hook read its target. Native meets this as its commit's compare-and-set
// failing (provider_hook_command.rs:2934-2936), an error; it is not the
// not-current answer of an event for another session or runtime.
var errAgyActivityFence = errors.New("Antigravity binding or preferences changed during activity")

// readAgyActivity fences the exact already-admitted session and
// both preference sets inside the caller's write transaction. A nil state is
// an event that is not for the current session and runtime; a fence that moved
// since the target was read is errAgyActivityFence.
func (r bindingRows) readAgyActivity(target ports.AgyHookTarget, owner *core.ProcessIncarnation, runtime core.ProcessIncarnation,
	providerSession string, model *string, now uint64,
) (*agyActivityState, error) {
	expected := &target.Binding
	session := expected.Session
	hostSupported := expected.Server.Host == "tmux" || expected.Server.Host == "pty" || externalAgyBinding(expected)
	// An unscoped tmux or external callback (owner nil) is admitted with a
	// retained launch owner, as native observe_bound_main_event_with; an
	// owner-scoped one, and the built-in host until paired, need the exact
	// owner (CLI-29g). The row fence below stays exact.
	if !hostSupported || session.RuntimeState != "running" || !sameOptionalIncarnation(session.LaunchOwner, owner) && (owner != nil || expected.Server.Host == "pty") ||
		session.PlainProgram != nil || session.Runtime == nil || *session.Runtime != runtime ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != providerSession ||
		runtime.PID == expected.PanePID && (owner != nil || expected.PaneIncarnation == nil || *expected.PaneIncarnation != runtime.StartIdentity) ||
		!safeTime(runtime.PID) || !validStart(runtime.StartIdentity) ||
		!validStart(providerSession) || !safeTime(now) || model != nil && !validHookModel(*model) {
		return nil, nil
	}
	current, err := r.FindByIdentity(expected.IdentityID)
	if err != nil {
		return nil, err
	}
	if !matchBinding(current, expected, false) {
		return nil, errAgyActivityFence
	}
	fingerprint, err := launchPreferencesFingerprint(r.records, expected.ID)
	if err != nil {
		return nil, err
	}
	if fingerprint != target.PreferencesFingerprint {
		return nil, errAgyActivityFence
	}
	var state agyActivityState
	err = r.one(`SELECT driver_state,driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness='agy' AND runtime_mode='default' AND provider_session_id=?`,
		expected.IdentityID, providerSession).Scan(&state.raw, &state.version)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	readable := state.raw
	if state.raw != nil && (state.version == nil || readDriverState(&core.ResumeDriverState{Version: *state.version, JSON: *state.raw}) == nil) {
		readable = nil
	}
	document, previous, valid := loadActivityDocument(readable, state.version)
	if !valid {
		return nil, nil
	}
	state.sessionWaiting = previous != nil && previous.Session == providerSession && previous.State == "waiting"
	if previous != nil && (previous.Session != providerSession || previous.PID != runtime.PID || previous.Start != runtime.StartIdentity) {
		previous = nil
	}
	state.document, state.previous = document, previous
	return &state, nil
}

func (r bindingRows) writeAgyActivity(identity core.IdentityID, state *agyActivityState, next launchActivity, model *string) (bool, error) {
	if model != nil {
		if err := recordHookModel(state.document, *model, next.LastActivityMs); err != nil {
			return false, err
		}
	}
	encoded, version, err := runtimeActivityDocument(state.document, &next)
	if err != nil {
		return false, err
	}
	if state.raw != nil && state.version != nil && *state.raw == encoded && *state.version == version {
		return false, nil
	}
	changed, err := affectedOne(r.exec(`UPDATE identity_session_preferences SET driver_state=?,driver_state_version=?
		WHERE identity_id=? AND remembered_harness='agy' AND runtime_mode='default' AND provider_session_id=?`,
		encoded, version, identity, next.Session))
	return changed, requiredMutation(changed, err, "Antigravity preferences changed during activity")
}

func (r bindingRows) ObserveAgyPreInvocation(event ports.AgyPreInvocationObservation) (bool, error) {
	if event.Invocation == 0 || event.Prompt != nil && (event.Invocation != 1 || *event.Prompt == "" ||
		len(*event.Prompt) > 64*1024 || !utf8.ValidString(*event.Prompt)) {
		return false, nil
	}
	state, err := r.readAgyActivity(event.Target, event.Owner, event.Runtime, event.Session, event.Model, event.ObservedAtMs)
	if errors.Is(err, errAgyActivityFence) {
		// Unchanged here: a moved fence stays a silent refusal for this event.
		return false, nil
	}
	if err != nil || state == nil {
		return false, err
	}
	// Native Activity::observe rejects clock rollback. A later invocation
	// is ToolFinished and can only take a matching uncorrelated Waiting turn
	// to Working. An exact no-op retains authority to render prompt context.
	now, previous := event.ObservedAtMs, state.previous
	if previous != nil && now < previous.LastActivityMs ||
		event.Invocation > 1 && (previous == nil || previous.Turn != nil || previous.State != "waiting") {
		return true, nil
	}
	binding := event.Target.Binding
	changed, err := r.writeAgyActivity(binding.IdentityID, state, launchActivity{
		Session: event.Session, PID: event.Runtime.PID, Start: event.Runtime.StartIdentity,
		State: "working", SinceMs: now, LastActivityMs: now,
	}, event.Model)
	if err != nil {
		return false, err
	}
	if changed && event.Invocation == 1 {
		err = recordPromptBoundary(r.records, promptBoundary{
			binding: binding, driver: agyDriver, runtime: event.Runtime, session: event.Session, now: now,
		}, event.Prompt, event.KeepOwner)
	}
	return err == nil, err
}

// ObserveAgyToolActivity is native observe_bound_main_event_with and
// commit_main_event_turn_with for an Agy tool event
// (provider_hook_command.rs:2606-2663, 2778-2958). An event that is not for
// the current session and runtime is not admitted and not an error (native
// Stop::NotCurrent), and neither is a finished tool with no waiting period
// (Stop::NotWaiting, :2459-2483). Any other admitted event is reported as such
// whether it commits a transition or changes nothing (native writes nothing
// and returns Ok, :2910). A write that loses its fence is an error, as
// native's uncommitted compare-and-set. Go checks the fence when it reads,
// before it knows whether the event is a no-op, so a no-op with a moved fence
// is an error here where native returns Ok: PORTING CLI-34.
func (r bindingRows) ObserveAgyToolActivity(event ports.AgyToolActivityObservation) (ports.AgyToolActivityOutcome, error) {
	binding := event.Target.Binding
	paneActivity := event.Owner == nil && (binding.Server.Host == "pty" || externalAgyBinding(&binding))
	if event.Runtime.PID == binding.PanePID && !paneActivity ||
		event.Kind != ports.AgyApprovalPrompt && event.Kind != ports.AgyToolFinished {
		return ports.AgyToolActivityOutcome{}, nil
	}
	state, err := r.readAgyActivity(event.Target, event.Owner, event.Runtime, event.Session, event.Model, event.ObservedAtMs)
	if err != nil || state == nil {
		return ports.AgyToolActivityOutcome{}, err
	}
	// Native observe_activity_event (provider_hook_command.rs:2459-2483): a
	// finished tool with no waiting period recorded for the session is a quiet
	// no-op that names no server (Stop::NotWaiting), before any admission. The
	// shortcut compares the session and the phase only: a waiting period an
	// earlier incarnation recorded passes it, and the event is then admitted
	// with nothing to write (native Activity::observe drops the old
	// incarnation, activity.rs:87, 118-123).
	if event.Kind == ports.AgyToolFinished && !state.sessionWaiting {
		return ports.AgyToolActivityOutcome{}, nil
	}
	admitted := ports.AgyToolActivityOutcome{Admitted: true}
	if state.previous == nil || state.previous.Turn != nil {
		return admitted, nil
	}
	now, previous := event.ObservedAtMs, state.previous
	phase := "working"
	if event.Kind == ports.AgyApprovalPrompt {
		if previous.State == "waiting" {
			// A repeated approval signal may still record a form for the
			// existing period, without renewing its activity timestamp.
			admitted.WaitingSinceMs = &previous.SinceMs
			return admitted, nil
		}
		if previous.State != "working" {
			return admitted, nil
		}
		phase = "waiting"
	}
	if now < previous.LastActivityMs {
		return admitted, nil
	}
	changed, err := r.writeAgyActivity(event.Target.Binding.IdentityID, state, launchActivity{
		Session: event.Session, PID: event.Runtime.PID, Start: event.Runtime.StartIdentity,
		State: phase, SinceMs: now, LastActivityMs: now,
	}, event.Model)
	if err != nil {
		return ports.AgyToolActivityOutcome{}, err
	}
	if changed && phase == "waiting" {
		admitted.WaitingSinceMs = &now
	}
	return admitted, nil
}

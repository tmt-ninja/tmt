package storage

import (
	"encoding/json"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const launchTransitionEnded core.LaunchTransition = "ended"

// ObserveIndependentCodexLifecycle is native commit_session for the same
// embedded key on an already admitted, ownerless tmux binding.
func (r bindingRows) ObserveIndependentCodexLifecycle(event ports.IndependentCodexLifecycle) (bool, error) {
	expected, runtime, session := event.Expected, event.Runtime, event.ProviderSession
	state := expected.Session
	starting := event.Transition == core.LaunchTransitionStarted
	if !independentHookHost(&expected) || state.LaunchOwner != nil || state.PlainProgram != nil ||
		state.Runtime == nil || *state.Runtime != runtime || state.ProviderSessionID == nil || *state.ProviderSessionID != session ||
		!safeTime(event.ObservedAtMs) || !safeTime(runtime.PID) || !validStart(runtime.StartIdentity) || !validStart(session) ||
		(starting && state.RuntimeState != "running") || (!starting && event.Transition != core.LaunchTransitionEnded) {
		return false, nil
	}
	next, ok := state.ProposeCodex(runtime, session, event.Transition, starting)
	if !ok {
		return false, nil
	}
	if !starting {
		current, err := r.FindByIdentity(expected.IdentityID)
		if err != nil || !matchBinding(current, &expected, false) {
			return false, err
		}
		return r.replaceObservedSession(expected.ID, state, next, event.ObservedAtMs)
	}
	current, err := r.ReadResume(expected.IdentityID)
	if err != nil || current == nil || current.Fence != event.Fence || !matchBinding(current.PriorBinding, &expected, false) {
		return false, err
	}
	selected := current.Selected
	if selected == nil || selected.Driver != core.DriverCodex || selected.Mode != core.ResumeRuntimeEmbedded ||
		selected.ProviderSession != session {
		return false, nil
	}
	encoded, version, err := independentStartDocument(selected.State, event.Model, event.ObservedAtMs)
	if err != nil {
		return false, err
	}
	changed, err := r.replaceObservedSession(expected.ID, state, next, event.ObservedAtMs)
	if err != nil || !changed {
		return false, err
	}
	if _, err := r.exec("UPDATE bindings SET runtime_start_refusal=NULL WHERE id=?", expected.ID); err != nil {
		return false, err
	}
	err = r.rememberDriverSession(expected.IdentityID, core.DriverCodex, string(core.ResumeRuntimeEmbedded), session, encoded, version)
	return err == nil, err
}

func (r bindingRows) ObserveCodexHook(event ports.CodexHookObservation) (bool, error) {
	shared := event.Mode == core.ResumeRuntimeShared
	// CaptureStore owns terminal activities and their durable receipts.
	turnStart := event.Kind == core.CodexHookTurnStarted
	independent := turnStart && !shared && event.Owner == (core.ProcessIncarnation{})
	if (event.Mode != core.ResumeRuntimeEmbedded && !shared) ||
		(!codexLifecycleKind(event.Kind) && !turnStart) || (turnStart && !(independent && event.Turn == "") && !validStart(event.Turn)) ||
		!safeTime(event.ObservedAtMs) || !independent && (!safeTime(event.Owner.PID) || !validStart(event.Owner.StartIdentity)) ||
		!safeTime(event.Runtime.PID) || !validStart(event.Runtime.StartIdentity) || !validStart(event.Session) {
		return false, nil
	}
	binding, err := r.FindByIdentity(event.Expected.IdentityID)
	if err != nil || binding == nil || binding.Session.PlainProgram != nil {
		return false, err
	}
	start := event.Kind == core.CodexHookStarted || event.Kind == core.CodexHookResumed
	if !matchBinding(binding, &event.Expected, false) {
		if shared || !start {
			return false, nil
		}
		ok, err := r.matchesRacingAdmission(binding, event.Expected, event.Owner, event.Runtime,
			core.DriverCodex, event.Session, event.ObservedAtMs)
		if err != nil || !ok {
			return false, err
		}
		event.Expected = *binding
	}
	session := binding.Session
	if independent {
		if !independentHookHost(binding) || session.LaunchOwner != nil || session.Runtime == nil || *session.Runtime != event.Runtime {
			return false, nil
		}
		return r.observeCodexTurnStart(event, "")
	}
	launch, err := r.findLaunchIntent(ports.LaunchIntent{Expected: *binding, Owner: event.Owner})
	if err != nil || launch == nil || launch.driver != core.DriverCodex || event.ObservedAtMs < launch.starts {
		return false, err
	}
	switch launch.status {
	case "intent", "pending":
		// A proved-gone predecessor can still be recorded as running.
		// Only stage against the new intent. AdmitLaunch must independently
		// prove the new child before this event can change the binding.
		if shared || turnStart || session.Runtime != nil && *session.Runtime == event.Runtime ||
			event.ObservedAtMs >= launch.expires {
			return false, nil
		}
		if session.RuntimeState == "running" && (session.LaunchOwner != nil && *session.LaunchOwner == event.Owner ||
			!start && launch.status != "pending") {
			return false, nil
		}
	case "admitted":
		if session.Runtime == nil || *session.Runtime != event.Runtime ||
			session.LaunchOwner == nil || *session.LaunchOwner != event.Owner || session.RuntimeState == "ended" {
			return false, nil
		}
	default:
		return false, nil
	}
	if shared {
		if session.RuntimeState != "running" || session.ProviderSessionID == nil ||
			*session.ProviderSessionID != event.Session || event.Kind == core.CodexHookForked {
			return false, nil
		}
		// Native fences preferences for starting events. A verified End only
		// closes the exact admitted key and does not learn preferences.
		if event.Kind == core.CodexHookEnded {
			return r.observeAdmittedCodexHook(event, *launch)
		}
	}

	digest, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil {
		return false, err
	}
	if turnStart && digest != launch.digest {
		matches, err := codexPromptSelectionMatches(r.records, binding.ID, event.Runtime, event.Session, nil)
		if err != nil || !matches {
			return false, err
		}
		// Do not promote the narrower prompt proof to a launch fingerprint.
		return r.observeCodexTurnStart(event, "")
	}
	if digest != launch.digest {
		ok, err := r.matchingResumeObservation(binding.IdentityID, core.DriverCodex, event.Mode, event.Session, launch.digest, launch.starts, !turnStart)
		if err != nil || !ok {
			return false, err
		}
	}
	if launch.status != "admitted" {
		return r.observePendingCodexHook(event, *launch)
	}
	if turnStart {
		return r.observeCodexTurnStart(event, launch.digest)
	}
	return r.observeAdmittedCodexHook(event, *launch)
}

func codexLifecycleKind(kind core.CodexHookKind) bool {
	switch kind {
	case core.CodexHookStarted, core.CodexHookResumed, core.CodexHookCleared,
		core.CodexHookCompacted, core.CodexHookForked, core.CodexHookEnded:
		return true
	default:
		return false
	}
}

func (r bindingRows) observePendingCodexHook(event ports.CodexHookObservation, launch storedLaunchIntent) (bool, error) {
	if launch.status == "pending" {
		if !matchesPendingLaunch(launch, event.Runtime) || *launch.session != event.Session ||
			event.ObservedAtMs < *launch.observedAt || *launch.transition == launchTransitionEnded {
			return false, nil
		}
		if event.Kind != core.CodexHookEnded {
			return string(*launch.transition) == string(event.Kind), nil
		}
		// Foreground admission retains the exact thread and owner in Unknown.
		return affectedOne(r.exec(`UPDATE launch_observations SET provider_transition='ended', step='storage', reason='launch_ended'
			WHERE binding_id=? AND owner_pid=? AND owner_start=?`,
			event.Expected.ID, event.Owner.PID, event.Owner.StartIdentity))
	}
	if event.Kind == core.CodexHookEnded {
		return false, nil
	}
	state, version, err := r.codexStartDocument(event)
	if err != nil {
		return false, err
	}
	return affectedOne(r.exec(`UPDATE launch_observations SET status='pending', provider_pid=?, provider_start=?,
		provider_session=?, runtime_mode=?, observed_at_ms=?, provider_transition=?, driver_state=?, driver_state_version=?,
		step='storage', reason='not_admitted', detail=NULL WHERE binding_id=? AND owner_pid=? AND owner_start=?`,
		event.Runtime.PID, event.Runtime.StartIdentity, event.Session, event.Mode, event.ObservedAtMs, event.Kind,
		state, version, event.Expected.ID, event.Owner.PID, event.Owner.StartIdentity))
}

func (r bindingRows) observeAdmittedCodexHook(event ports.CodexHookObservation, launch storedLaunchIntent) (bool, error) {
	binding := event.Expected
	session := binding.Session
	sameThread := session.ProviderSessionID != nil && *session.ProviderSessionID == event.Session
	transition := core.LaunchTransition(event.Kind)
	// The core proposal is the one owner of the state decision.
	var next core.BindingSessionState
	var ok bool
	if event.Mode == core.ResumeRuntimeShared {
		next, ok = session.ProposeCodexChannel(event.Session, transition)
	} else {
		next, ok = session.ProposeCodex(event.Runtime, event.Session, transition, event.Kind != core.CodexHookEnded)
	}
	if !ok {
		return false, nil
	}
	if event.Kind == core.CodexHookEnded {
		if session.RuntimeState == "unknown" && session.LastTransition != nil && *session.LastTransition == "ended" {
			// Native commit_session rewrites the unchanged ended row through
			// set_state (storage/bindings/session.rs:434-456): one matched row
			// commits, and the change-cursor trigger (schema/086.sql) skips an
			// identical row. A committed non-running state fences open capture
			// batches again (storage/bindings.rs:281-286).
			err := r.closeBindingCapture(binding.ID, event.ObservedAtMs)
			return err == nil, err
		}
		// Native SessionEnd keeps the observed key and owner. Running can
		// resume only after another verified observation of that process.
		ok, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='unknown', last_transition='ended' WHERE id=?`, binding.ID))
		if err != nil || !ok {
			return false, err
		}
		if err := r.closeBindingCapture(binding.ID, event.ObservedAtMs); err != nil {
			return false, err
		}
		err = endDigestContinuation(r.records, binding.IdentityID, event.ObservedAtMs)
		return err == nil, err
	}
	state, version, err := r.codexStartDocument(event)
	if err != nil {
		return false, err
	}
	mode := string(event.Mode)
	launch.mode, launch.session, launch.driverState, launch.version = &mode, &event.Session, &state, &version
	if err := r.rememberLaunch(binding.IdentityID, core.DriverCodex, launch); err != nil {
		return false, err
	}
	// A verified channel startup learns the provider state and leaves the
	// existing transition intact, even if the previous event was a compact.
	if event.Mode != core.ResumeRuntimeShared || event.Kind != core.CodexHookStarted {
		updated, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state=?, last_transition=?,
			observed_provider_session_id=?, runtime_start_refusal=NULL WHERE id=?`,
			next.RuntimeState, next.LastTransition, next.ProviderSessionID, binding.ID))
		if err := requiredMutation(updated, err, "binding changed during Codex observation"); err != nil {
			return false, err
		}
	}
	if !sameThread {
		if err := r.closeBindingCapture(binding.ID, event.ObservedAtMs); err != nil {
			return false, err
		}
		// Native run_replaced closes a continuation only when a previously
		// known thread changes. A late thread disclosure is the same run.
		if session.ProviderSessionID != nil {
			if err := endDigestContinuation(r.records, binding.IdentityID, event.ObservedAtMs); err != nil {
				return false, err
			}
		}
	}
	digest, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil {
		return false, err
	}
	ok, err = affectedOne(r.exec(`UPDATE launch_observations SET preferences_fingerprint=?, step=NULL, reason=NULL, detail=NULL
		WHERE binding_id=? AND owner_pid=? AND owner_start=?`, digest, binding.ID, event.Owner.PID, event.Owner.StartIdentity))
	if err = requiredMutation(ok, err, "launch changed during Codex observation"); err != nil {
		return false, err
	}
	// provider_hook_command.rs:1789-1806: a starting commit associates the preset.
	err = r.associateCurrentLaunch(binding.IdentityID, nil)
	return err == nil, err
}

func (r bindingRows) closeBindingCapture(binding core.BindingID, now uint64) error {
	_, err := r.exec(`UPDATE capture_batches SET closed_ms=MAX(created_ms,?) WHERE binding_id=? AND closed_ms IS NULL`, now, binding)
	return err
}

// Codex lifecycle starts report a model but never establish startup idle.
// Native after_launch_start preserves activity recorded for the same process.
func (r bindingRows) codexStartDocument(event ports.CodexHookObservation) (string, uint16, error) {
	var raw *string
	var version *uint16
	err := r.one(`SELECT driver_state, driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness=?`, event.Expected.IdentityID, core.DriverCodex).Scan(&raw, &version)
	if err != nil && !isNoRows(err) {
		return "", 0, err
	}
	var previous *decodedDriverState
	if raw != nil && version != nil {
		previous = readDriverState(&core.ResumeDriverState{Version: *version, JSON: *raw})
	}

	document := make(map[string]json.RawMessage)
	var model *string
	if previous != nil {
		model = previous.model
	}
	if validHookModel(event.Model) {
		model = &event.Model
		observed, err := output.Marshal(map[string]any{"model": event.Model, "observedAtMs": event.ObservedAtMs})
		if err != nil {
			return "", 0, err
		}
		document["observed"] = observed
	}
	if model != nil {
		encoded, err := output.Marshal(*model)
		if err != nil {
			return "", 0, err
		}
		document["model"] = encoded
	}
	if event.Kind == core.CodexHookCompacted && previous != nil {
		return codexCompactedDocument(document, previous, event)
	}
	if previous != nil && previous.activity != nil &&
		previous.activity.PID == event.Runtime.PID && previous.activity.Start == event.Runtime.StartIdentity {
		return activityDocument(document, *previous.activity)
	}
	return suppressStartupIdle(document, event.Session, event.Runtime)
}

func codexCompactedDocument(document map[string]json.RawMessage, previous *decodedDriverState, event ports.CodexHookObservation) (string, uint16, error) {
	return compactedLaunchDocument(document, previous, event.Session, event.Runtime)
}

// compactedLaunchDocument is native driver_state::after_compaction then
// after_launch_start for a launch-owned start that is never startup-ready:
// compaction leaves the source counters and turn evidence intact. Version
// selection and optional-field trimming follow native driver_state::Document.
func compactedLaunchDocument(document map[string]json.RawMessage, previous *decodedDriverState, session string,
	runtime core.ProcessIncarnation,
) (string, uint16, error) {
	if previous.activity != nil {
		activity, err := output.Marshal(previous.activity)
		if err != nil {
			return "", 0, err
		}
		document["activity"] = activity
	}
	if previous.consumption != nil {
		document["consumption"] = json.RawMessage(previous.consumption)
	}
	if previous.activity == nil || previous.activity.PID != runtime.PID ||
		previous.activity.Start != runtime.StartIdentity {
		encoded, version, err := suppressStartupIdle(document, session, runtime)
		if !errors.Is(err, errOversizedDriverState) {
			return encoded, version, err
		}
		delete(document, "noStartupIdle")
	}
	if document["observed"] != nil {
		encoded, err := encodeDriverState(document)
		if !errors.Is(err, errOversizedDriverState) {
			return encoded, 5, err
		}
		delete(document, "observed")
	}
	if document["consumption"] != nil {
		encoded, err := fitDriverConsumption(document, encodeDriverState)
		if !errors.Is(err, errOversizedDriverState) {
			return encoded, 4, err
		}
		delete(document, "consumption")
	}
	version := uint16(1)
	if document["activity"] != nil {
		version = 3
	}
	encoded, err := encodeDriverState(document)
	return encoded, version, err
}

func fitDriverConsumption(document map[string]json.RawMessage, encode func(map[string]json.RawMessage) (string, error)) (string, error) {
	encoded, err := encode(document)
	if !errors.Is(err, errOversizedDriverState) {
		return encoded, err
	}
	var consumption, value map[string]json.RawMessage
	if err := json.Unmarshal(document["consumption"], &consumption); err != nil {
		return "", err
	}
	if err := json.Unmarshal(consumption["value"], &value); err != nil {
		return "", err
	}
	for _, optional := range [][]string{
		{"credits", "serviceTier"}, {"rateLimits"}, {"deltaByModel", "modelId"}, {"cacheWriteTokens"},
	} {
		for _, field := range optional {
			delete(value, field)
		}
		raw, err := output.Marshal(value)
		if err != nil {
			return "", err
		}
		consumption["value"] = raw
		raw, err = output.Marshal(consumption)
		if err != nil {
			return "", err
		}
		document["consumption"] = raw
		encoded, err = encode(document)
		if !errors.Is(err, errOversizedDriverState) {
			return encoded, err
		}
	}
	return "", errOversizedDriverState
}

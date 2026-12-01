package storage

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const agyDriver core.DriverName = "agy"

func (r bindingRows) ReadAgyHookTarget(endpoint core.EndpointKey) (*ports.AgyHookTarget, error) {
	if endpoint.Host != "tmux" {
		return nil, nil
	}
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

func (r bindingRows) ObserveAgyStartup(event ports.AgyStartupObservation) (bool, error) {
	target := event.Target
	expected := &target.Binding
	if expected.Server.Host != "tmux" || expected.Session != (core.BindingSessionState{RuntimeState: "unknown"}) ||
		event.Runtime.PID == expected.PanePID || !safeTime(event.Runtime.PID) || !validStart(event.Runtime.StartIdentity) ||
		!validStart(event.Session) || !safeTime(event.ObservedAtMs) || event.Model != nil && !validHookModel(*event.Model) {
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
	// A first independent start has no remembered or retained session. A
	// preferred Agy with no session may already have a saved channel choice.
	var admissible bool
	err = r.one(`SELECT NOT EXISTS(SELECT 1 FROM identity_session_preferences WHERE identity_id=?1
		AND (remembered_harness IS NOT NULL OR (preferred_harness IS NOT NULL AND preferred_harness<>'agy')))
		AND NOT EXISTS(SELECT 1 FROM identity_resume_records WHERE identity_id=?1)`, expected.IdentityID).Scan(&admissible)
	if err != nil || !admissible {
		return false, err
	}
	var state *string
	var version *uint16
	if event.Model != nil {
		document := map[string]json.RawMessage{}
		if err := recordHookModel(document, *event.Model, event.ObservedAtMs); err != nil {
			return false, err
		}
		model, err := json.Marshal(*event.Model)
		if err != nil {
			return false, err
		}
		document["model"] = model
		raw, err := json.Marshal(document)
		if err != nil {
			return false, err
		}
		text, v := string(raw), uint16(5)
		state, version = &text, &v
	}
	ok, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='running',last_transition='started',
		runtime_pid=?,runtime_start_identity=?,observed_provider_session_id=? WHERE id=?`,
		event.Runtime.PID, event.Runtime.StartIdentity, event.Session, expected.ID))
	if err := requiredMutation(ok, err, "binding changed during Antigravity startup"); err != nil {
		return false, err
	}
	err = r.rememberDriverSession(expected.IdentityID, agyDriver, "default", event.Session, state, version)
	return err == nil, err
}

func (r bindingRows) ObserveAgyPreInvocation(event ports.AgyPreInvocationObservation) (bool, error) {
	target := event.Target
	expected := &target.Binding
	session := expected.Session
	if event.Invocation == 0 || expected.Server.Host != "tmux" || session.RuntimeState != "running" ||
		session.LaunchOwner != nil || session.PlainProgram != nil || session.Runtime == nil || *session.Runtime != event.Runtime ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != event.Session ||
		event.Runtime.PID == expected.PanePID || !safeTime(event.Runtime.PID) || !validStart(event.Runtime.StartIdentity) ||
		!validStart(event.Session) || !safeTime(event.ObservedAtMs) || event.Model != nil && !validHookModel(*event.Model) ||
		event.Prompt != nil && (event.Invocation != 1 || *event.Prompt == "" || len(*event.Prompt) > 64*1024 || !utf8.ValidString(*event.Prompt)) {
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
	var raw *string
	var version *uint16
	err = r.one(`SELECT driver_state,driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness='agy' AND runtime_mode='default' AND provider_session_id=?`,
		expected.IdentityID, event.Session).Scan(&raw, &version)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	readable := raw
	if raw != nil && (version == nil || readDriverState(&core.ResumeDriverState{Version: *version, JSON: *raw}) == nil) {
		readable = nil
	}
	document, previous, valid := loadActivityDocument(readable, version)
	if !valid {
		return false, nil
	}
	if previous != nil && (previous.Session != event.Session || previous.PID != event.Runtime.PID || previous.Start != event.Runtime.StartIdentity) {
		previous = nil
	}
	// Native Activity::observe rejects clock rollback. A later invocation
	// is ToolFinished and can only take a matching uncorrelated Waiting turn
	// to Working. An exact no-op retains authority to render prompt context.
	now := event.ObservedAtMs
	if previous != nil && now < previous.LastActivityMs ||
		event.Invocation > 1 && (previous == nil || previous.Turn != nil || previous.State != "waiting") {
		return true, nil
	}
	if event.Model != nil {
		if err := recordHookModel(document, *event.Model, now); err != nil {
			return false, err
		}
	}
	next := launchActivity{Session: event.Session, PID: event.Runtime.PID, Start: event.Runtime.StartIdentity,
		State: "working", SinceMs: now, LastActivityMs: now}
	encoded, nextVersion, err := runtimeActivityDocument(document, &next)
	if err != nil {
		return false, err
	}
	if raw != nil && version != nil && *raw == encoded && *version == nextVersion {
		return true, nil
	}
	changed, err := affectedOne(r.exec(`UPDATE identity_session_preferences SET driver_state=?,driver_state_version=?
		WHERE identity_id=? AND remembered_harness='agy' AND runtime_mode='default' AND provider_session_id=?`,
		encoded, nextVersion, expected.IdentityID, event.Session))
	if err := requiredMutation(changed, err, "Antigravity preferences changed during prompt"); err != nil {
		return false, err
	}
	if event.Invocation == 1 {
		err = recordPromptBoundary(r.records, promptBoundary{
			binding: *expected, driver: agyDriver, runtime: event.Runtime, session: event.Session, now: now,
		}, event.Prompt, event.KeepOwner)
	}
	return err == nil, err
}

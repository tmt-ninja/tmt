package storage

import (
	"encoding/json"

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
	return &ports.AgyHookTarget{Binding: *binding, PreferencesFingerprint: fingerprint}, nil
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

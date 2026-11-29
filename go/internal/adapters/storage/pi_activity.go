package storage

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (r bindingRows) ObservePiActivity(event ports.PiActivityObservation) (bool, error) {
	if !event.Kind.Valid() || event.InitialPrompt && event.Kind != ports.PiActivityInputPrompt ||
		!safeTime(event.ObservedAtMs) || !safeTime(event.Runtime.PID) ||
		!validStart(event.Runtime.StartIdentity) || !validStart(event.Session) {
		return false, nil
	}
	binding, err := r.FindByIdentity(event.Expected.IdentityID)
	if err != nil || !matchBinding(binding, &event.Expected, false) {
		return false, err
	}
	session := binding.Session
	if session.RuntimeState != "running" || session.PlainProgram != nil ||
		!sameOptionalIncarnation(session.LaunchOwner, event.Owner) || session.Runtime == nil ||
		*session.Runtime != event.Runtime || session.ProviderSessionID == nil || *session.ProviderSessionID != event.Session {
		return false, nil
	}
	digest, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil || digest != event.PreferencesFingerprint {
		return false, err
	}
	var raw *string
	var version *uint16
	err = r.one(`SELECT driver_state,driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness='pi' AND runtime_mode='default' AND provider_session_id=?`,
		binding.IdentityID, event.Session).Scan(&raw, &version)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Native after_activity starts from an empty document when the whole
	// previous state is absent or unreadable.
	if raw != nil && (version == nil || readDriverState(&core.ResumeDriverState{Version: *version, JSON: *raw}) == nil) {
		raw = nil
	}
	document, previous, valid := loadActivityDocument(raw, version)
	if !valid {
		return false, nil
	}
	next := nextPiUIActivity(previous, event)
	if next == nil {
		return false, nil
	}
	if concreteRuntimeModel(piDriver, event.Model) {
		if err := recordHookModel(document, event.Model, event.ObservedAtMs); err != nil {
			return false, err
		}
	}
	encoded, nextVersion, err := piActivityDocument(document, next)
	if err != nil {
		return false, err
	}
	return affectedOne(r.exec(`UPDATE identity_session_preferences SET driver_state=?,driver_state_version=?
		WHERE identity_id=? AND remembered_harness='pi' AND runtime_mode='default' AND provider_session_id=?`,
		encoded, nextVersion, binding.IdentityID, event.Session))
}

// The native Pi decoder supplies no turn ID. ToolFinished has the native
// observe_activity_event waiting guard before Activity::observe.
func nextPiUIActivity(previous *launchActivity, event ports.PiActivityObservation) *launchActivity {
	if previous != nil && (previous.Session != event.Session || previous.PID != event.Runtime.PID ||
		previous.Start != event.Runtime.StartIdentity) {
		previous = nil
	}
	if previous == nil && !event.InitialPrompt || previous != nil &&
		(previous.Turn != nil || event.ObservedAtMs < previous.LastActivityMs) {
		return nil
	}
	var phase string
	switch event.Kind {
	case ports.PiActivityInputPrompt:
		phase = "waiting"
	case ports.PiActivityToolFinished:
		if previous == nil || previous.State != "waiting" {
			return nil
		}
		phase = "working"
	case ports.PiActivityTurnEnded:
		phase = "idle"
	}
	if previous != nil && previous.State == phase {
		return nil
	}
	return &launchActivity{Session: event.Session, PID: event.Runtime.PID, Start: event.Runtime.StartIdentity,
		State: phase, SinceMs: event.ObservedAtMs, LastActivityMs: event.ObservedAtMs}
}

func piActivityDocument(document map[string]json.RawMessage, next *launchActivity) (string, uint16, error) {
	activity, err := json.Marshal(next)
	if err != nil {
		return "", 0, err
	}
	document["activity"] = activity
	// Native Document::write preserves suppression across activity and drops
	// optional evidence in order only when the resulting bytes exceed the bound.
	for _, candidate := range []struct {
		field   string
		version uint16
	}{{"noStartupIdle", 6}, {"observed", 5}} {
		if document[candidate.field] != nil {
			encoded, err := encodePiActivityState(document)
			if !errors.Is(err, errOversizedDriverState) {
				return encoded, candidate.version, err
			}
			delete(document, candidate.field)
		}
	}
	if document["consumption"] != nil {
		encoded, err := fitDriverConsumption(document, encodePiActivityState)
		if !errors.Is(err, errOversizedDriverState) {
			return encoded, 4, err
		}
		delete(document, "consumption")
	}
	encoded, err := encodePiActivityState(document)
	return encoded, 3, err
}

func encodePiActivityState(document map[string]json.RawMessage) (string, error) {
	// The native JSON object uses insertion order for its driver-state bytes.
	encoded, err := jsonv2.Marshal(struct {
		Model         json.RawMessage `json:"model,omitempty"`
		Usage         json.RawMessage `json:"usage,omitempty"`
		Activity      json.RawMessage `json:"activity"`
		NoStartupIdle json.RawMessage `json:"noStartupIdle,omitempty"`
		Observed      json.RawMessage `json:"observed,omitempty"`
		Consumption   json.RawMessage `json:"consumption,omitempty"`
	}{document["model"], document["usage"], document["activity"], document["noStartupIdle"], document["observed"], document["consumption"]})
	if len(encoded) > 4096 {
		return "", errOversizedDriverState
	}
	return string(encoded), err
}

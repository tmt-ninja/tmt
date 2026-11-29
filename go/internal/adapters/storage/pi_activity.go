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
	state, err := r.readPiActivityState(event)
	if err != nil || state == nil {
		return false, err
	}
	next := nextPiUIActivity(state.current(event), event)
	if next == nil {
		return false, nil
	}
	return r.writePiActivityState(event, state, next)
}

type piActivityState struct {
	raw      *string
	version  *uint16
	document map[string]json.RawMessage
	previous *launchActivity
}

func (s *piActivityState) current(event ports.PiActivityObservation) *launchActivity {
	if s.previous == nil || s.previous.Session != event.Session || s.previous.PID != event.Runtime.PID ||
		s.previous.Start != event.Runtime.StartIdentity {
		return nil
	}
	return s.previous
}

func (r bindingRows) readPiActivityState(event ports.PiActivityObservation) (*piActivityState, error) {
	binding, err := r.FindByIdentity(event.Expected.IdentityID)
	if err != nil || !matchBinding(binding, &event.Expected, false) {
		return nil, err
	}
	session := binding.Session
	if session.RuntimeState != "running" || session.PlainProgram != nil ||
		!sameOptionalIncarnation(session.LaunchOwner, event.Owner) || session.Runtime == nil ||
		*session.Runtime != event.Runtime || session.ProviderSessionID == nil || *session.ProviderSessionID != event.Session {
		return nil, nil
	}
	digest, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil || digest != event.PreferencesFingerprint {
		return nil, err
	}
	var raw *string
	var version *uint16
	err = r.one(`SELECT driver_state,driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness='pi' AND runtime_mode='default' AND provider_session_id=?`,
		binding.IdentityID, event.Session).Scan(&raw, &version)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Native after_activity starts from an empty document when the whole
	// previous state is absent or unreadable.
	readable := raw
	if raw != nil && (version == nil || readDriverState(&core.ResumeDriverState{Version: *version, JSON: *raw}) == nil) {
		readable = nil
	}
	document, previous, valid := loadActivityDocument(readable, version)
	if !valid {
		return nil, nil
	}
	return &piActivityState{raw, version, document, previous}, nil
}

func (r bindingRows) writePiActivityState(event ports.PiActivityObservation, state *piActivityState, next *launchActivity) (bool, error) {
	if concreteRuntimeModel(piDriver, event.Model) {
		if err := recordHookModel(state.document, event.Model, event.ObservedAtMs); err != nil {
			return false, err
		}
	}
	encoded, nextVersion, err := piActivityDocument(state.document, next)
	if err != nil {
		return false, err
	}
	if state.raw != nil && state.version != nil && *state.raw == encoded && *state.version == nextVersion {
		return false, nil
	}
	return affectedOne(r.exec(`UPDATE identity_session_preferences SET driver_state=?,driver_state_version=?
		WHERE identity_id=? AND remembered_harness='pi' AND runtime_mode='default' AND provider_session_id=?`,
		encoded, nextVersion, event.Expected.IdentityID, event.Session))
}

// The native Pi decoder supplies no turn ID. ToolFinished has the native
// observe_activity_event waiting guard before Activity::observe.
func nextPiUIActivity(previous *launchActivity, event ports.PiActivityObservation) *launchActivity {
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
	activity, err := jsonv2.Marshal(next)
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

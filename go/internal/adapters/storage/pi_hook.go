package storage

import (
	"encoding/json"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const piDriver core.DriverName = "pi"

func (r bindingRows) ReadPiHookTarget(endpoint core.EndpointKey) (*ports.PiHookTarget, error) {
	binding, err := r.FindByEndpoint(endpoint)
	if err != nil || binding == nil {
		return nil, err
	}
	fingerprint, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil {
		return nil, err
	}
	return &ports.PiHookTarget{Binding: *binding, PreferencesFingerprint: fingerprint}, nil
}

func (r bindingRows) ObservePiHook(event ports.PiHookObservation) (bool, error) {
	if !event.Kind.Valid() || !safeTime(event.ObservedAtMs) || !safeTime(event.Runtime.PID) ||
		!validStart(event.Runtime.StartIdentity) || !validStart(event.Session) {
		return false, nil
	}
	binding, err := r.FindByIdentity(event.Expected.IdentityID)
	if err != nil || !matchBinding(binding, &event.Expected, false) ||
		!sameOptionalIncarnation(binding.Session.LaunchOwner, event.Owner) {
		return false, err
	}
	session := binding.Session
	if session.RuntimeState == "ended" {
		return false, nil
	}
	sameRuntime := session.Runtime != nil && *session.Runtime == event.Runtime
	sameSession := session.ProviderSessionID != nil && *session.ProviderSessionID == event.Session
	if event.Kind == core.PiHookEnded {
		if !sameRuntime || !sameSession {
			return false, nil
		}
		return r.endPiHook(*binding, event.ObservedAtMs)
	}
	if !validPiHookStart(*binding, event, sameRuntime, sameSession) {
		return false, nil
	}
	digest, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil || digest != event.PreferencesFingerprint {
		return false, err
	}
	prefs, err := r.piStartupPreferences(binding.IdentityID)
	if err != nil || !prefs.allowsPiStart(session, sameSession) {
		return false, err
	}
	if err := r.rememberPiHook(event, prefs); err != nil {
		return false, err
	}
	ok, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='running',last_transition=?,
		runtime_pid=?,runtime_start_identity=?,observed_provider_session_id=?,runtime_start_refusal=NULL,plain_program=NULL WHERE id=?`,
		event.Kind, event.Runtime.PID, event.Runtime.StartIdentity, event.Session, binding.ID))
	if err := requiredMutation(ok, err, "binding changed during Pi start"); err != nil {
		return false, err
	}
	if !sameSession {
		if err := r.closeBindingCapture(binding.ID, event.ObservedAtMs); err != nil {
			return false, err
		}
		if session.ProviderSessionID != nil {
			if err := endDigestContinuation(r.records, binding.IdentityID, event.ObservedAtMs); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

func sameOptionalIncarnation(a, b *core.ProcessIncarnation) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// PiObservation::propose permits same-process conversation turnover. The
// first slice admits an independent initial start but no incumbent replacement
// or managed provisional launch.
func validPiHookStart(binding core.Binding, event ports.PiHookObservation, sameRuntime, sameSession bool) bool {
	session := binding.Session
	if session.Runtime == nil {
		return event.Owner == nil && binding.PanePID != event.Runtime.PID && event.Kind != core.PiHookCleared
	}
	if !sameRuntime || (event.Owner != nil && session.ProviderSessionID == nil) {
		return false
	}
	turnover := session.RuntimeState == "unknown" && session.LastTransition != nil && *session.LastTransition == "ended"
	return turnover || event.Kind != core.PiHookStarted || session.ProviderSessionID == nil || sameSession
}

func (r bindingRows) endPiHook(binding core.Binding, now uint64) (bool, error) {
	ok, err := affectedOne(r.exec("UPDATE bindings SET runtime_state='unknown',last_transition='ended' WHERE id=?", binding.ID))
	if err := requiredMutation(ok, err, "binding changed during Pi shutdown"); err != nil {
		return false, err
	}
	if err := r.closeBindingCapture(binding.ID, now); err != nil {
		return false, err
	}
	err = endDigestContinuation(r.records, binding.IdentityID, now)
	return err == nil, err
}

type piStartupPreferences struct {
	preferred, remembered *core.DriverName
	channel               *bool
	state                 *decodedDriverState
}

func (r bindingRows) piStartupPreferences(identity core.IdentityID) (piStartupPreferences, error) {
	var prefs piStartupPreferences
	var raw *string
	var version *uint16
	// Native SessionPreferences::launched selects a retained Pi record
	// before remember clears staleness. Keep its starting model and channel.
	err := r.one(`SELECT p.preferred_harness,p.remembered_harness,
		CASE WHEN p.remembered_harness IS NOT 'pi' AND retained.harness IS NOT NULL THEN retained.channel
		     WHEN p.preferred_harness='pi' THEN p.channel END,
		CASE WHEN p.remembered_harness='pi' THEN p.driver_state ELSE retained.driver_state END,
		CASE WHEN p.remembered_harness='pi' THEN p.driver_state_version ELSE retained.driver_state_version END
		FROM identities i LEFT JOIN identity_session_preferences p ON p.identity_id=i.id
		LEFT JOIN identity_resume_records retained ON retained.identity_id=i.id AND retained.harness='pi'
		WHERE i.id=?`, identity).Scan(&prefs.preferred, &prefs.remembered, &prefs.channel, &raw, &version)
	if err == nil && raw != nil && version != nil {
		prefs.state = readDriverState(&core.ResumeDriverState{Version: *version, JSON: *raw})
	}
	return prefs, err
}

func (p piStartupPreferences) allowsPiStart(session core.BindingSessionState, sameSession bool) bool {
	if session.PlainProgram != nil || (session.LaunchOwner != nil && sameSession &&
		p.preferred != nil && *p.preferred == piDriver) {
		return true
	}
	recorded := p.remembered
	if recorded == nil {
		recorded = p.preferred
	}
	return recorded == nil || *recorded == piDriver
}

func (r bindingRows) rememberPiHook(event ports.PiHookObservation, prefs piStartupPreferences) error {
	state, err := piStartDocument(event, prefs.state)
	if err != nil {
		return err
	}
	if err := r.retainOtherLaunchDriver(event.Expected.IdentityID, piDriver); err != nil {
		return err
	}
	if _, err := r.exec("DELETE FROM identity_resume_records WHERE identity_id=? AND harness='pi'", event.Expected.IdentityID); err != nil {
		return err
	}
	var version *uint16
	var doc *string
	if state != nil {
		version, doc = &state.Version, &state.JSON
	}
	_, err = r.exec(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,driver_state,driver_state_version,channel) VALUES (?,'pi','pi','default',?,?,?,?)
		ON CONFLICT(identity_id) DO UPDATE SET preferred_harness='pi',remembered_harness='pi',runtime_mode='default',
		provider_session_id=excluded.provider_session_id,driver_state=excluded.driver_state,
		driver_state_version=excluded.driver_state_version,channel=excluded.channel,stale_at_ms=NULL,resume_pending_at_ms=NULL`,
		event.Expected.IdentityID, event.Session, doc, version, prefs.channel)
	return err
}

// Native Pi driver_state::after_start replaces observed evidence but keeps a
// readable starting model when Pi supplied none. Ownerless readiness is not
// managed launch evidence, even when the payload says StartupReady.
func piStartDocument(event ports.PiHookObservation, previous *decodedDriverState) (*core.ResumeDriverState, error) {
	document := make(map[string]json.RawMessage)
	var model *string
	if previous != nil {
		model = previous.model
	}
	version := uint16(1)
	if validHookModel(event.Model) {
		model = &event.Model
		observed, err := json.Marshal(struct {
			Model string `json:"model"`
			At    uint64 `json:"observedAtMs"`
		}{event.Model, event.ObservedAtMs})
		if err != nil {
			return nil, err
		}
		document["observed"] = observed
		version = 5
	}
	if model != nil {
		encoded, err := json.Marshal(*model)
		if err != nil {
			return nil, err
		}
		document["model"] = encoded
	}
	if event.Owner != nil {
		var text string
		var err error
		if previous != nil && previous.activity != nil &&
			previous.activity.PID == event.Runtime.PID && previous.activity.Start == event.Runtime.StartIdentity {
			text, version, err = activityDocument(document, *previous.activity)
		} else {
			text, version, err = suppressStartupIdle(document, event.Session, event.Runtime)
		}
		return &core.ResumeDriverState{Version: version, JSON: text}, err
	}
	if len(document) == 0 {
		return nil, nil
	}
	text, err := encodeDriverState(document)
	return &core.ResumeDriverState{Version: version, JSON: text}, err
}

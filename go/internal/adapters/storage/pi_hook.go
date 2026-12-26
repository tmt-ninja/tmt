package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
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
	selection, err := captureSelectionFingerprint(r.records, binding.ID)
	if err != nil {
		return nil, err
	}
	return &ports.PiHookTarget{Binding: *binding, PreferencesFingerprint: fingerprint, CaptureSelectionFingerprint: selection}, nil
}

func (r bindingRows) ObservePiHook(event ports.PiHookObservation) (bool, error) {
	if !event.Kind.Valid() || !event.IncumbentEvidence.Valid() || !safeTime(event.ObservedAtMs) || !safeTime(event.Runtime.PID) ||
		!validStart(event.Runtime.StartIdentity) || !validStart(event.Session) {
		return false, nil
	}
	binding, err := r.FindByIdentity(event.Expected.IdentityID)
	if err != nil || binding == nil {
		return false, err
	}
	if !matchBinding(binding, &event.Expected, false) {
		if event.Owner == nil || event.Kind != core.PiHookStarted && event.Kind != core.PiHookResumed {
			return false, nil
		}
		ok, err := r.matchesRacingAdmission(binding, event.Expected, *event.Owner, event.Runtime,
			piDriver, event.Session, event.ObservedAtMs)
		if err != nil || !ok {
			return false, err
		}
		// The admission can have remembered the driver; it stored the new fence.
		if event.PreferencesFingerprint, err = launchPreferencesFingerprint(r.records, binding.ID); err != nil {
			return false, err
		}
		event.Expected = *binding
	}
	session := binding.Session
	sameRuntime := session.Runtime != nil && *session.Runtime == event.Runtime
	replacement := session.Runtime != nil && !sameRuntime
	if replacement {
		if !validPiReplacement(*binding, event) {
			return false, nil
		}
		session.LaunchOwner = nil
	}
	if !sameOptionalIncarnation(session.LaunchOwner, event.Owner) {
		if event.Owner != nil && emptyPiLaunchBinding(*binding) {
			return r.stagePiHook(event)
		}
		return false, nil
	}
	if session.RuntimeState == "ended" && !replacement {
		return false, nil
	}
	sameSession := session.ProviderSessionID != nil && *session.ProviderSessionID == event.Session
	if event.Kind == core.PiHookEnded {
		if !sameRuntime || !sameSession {
			return false, nil
		}
		return r.endPiHook(*binding, event.ObservedAtMs)
	}
	late := event.Owner != nil && sameRuntime && session.RuntimeState == "running" && session.ProviderSessionID == nil
	admissible := late || replacement || validPiHookStart(*binding, event, sameRuntime, sameSession)
	initial := event.Owner == nil && session.RuntimeState == "unknown" && session.Runtime == nil &&
		session.PlainProgram == nil && event.Runtime.PID != binding.PanePID
	if !admissible && !initial {
		return false, nil
	}
	digest, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil || digest != event.PreferencesFingerprint {
		return false, err
	}
	if late {
		intent, err := r.exactPiHookIntent(event)
		if err != nil || intent == nil || intent.status != "intent" {
			return false, err
		}
	}
	prefs, err := r.piStartupPreferences(binding.IdentityID)
	if err != nil {
		return false, err
	}
	allowed := prefs.allowsPiStart(session, sameSession)
	if initial && prefs.remembered != nil {
		// Native refused_start reports the remembered driver mismatch before
		// observe_bound_lifecycle_event reports a refused Pi proposal.
		switch {
		case !allowed:
			return r.recordStartRefusal(binding, piDriver, event.Session, ports.StartRefusalDriverMismatch, event.ObservedAtMs)
		case !admissible:
			return r.recordStartRefusal(binding, piDriver, event.Session, ports.StartRefusalAdmissionRefused, event.ObservedAtMs)
		}
	}
	if !allowed || !admissible {
		return false, nil
	}
	if err := r.rememberPiHook(event, prefs, late); err != nil {
		return false, err
	}
	ok, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='running',last_transition=?,
		runtime_pid=?,runtime_start_identity=?,observed_provider_session_id=?,runtime_start_refusal=NULL,plain_program=NULL,
		launch_owner_pid=CASE WHEN ? THEN NULL ELSE launch_owner_pid END,
		launch_owner_start_identity=CASE WHEN ? THEN NULL ELSE launch_owner_start_identity END WHERE id=?`,
		event.Kind, event.Runtime.PID, event.Runtime.StartIdentity, event.Session, replacement, replacement, binding.ID))
	if err := requiredMutation(ok, err, "binding changed during Pi start"); err != nil {
		return false, err
	}
	if replacement || !sameSession {
		if err := r.closeBindingCapture(binding.ID, event.ObservedAtMs); err != nil {
			return false, err
		}
		if !replacement && session.ProviderSessionID != nil {
			if err := endDigestContinuation(r.records, binding.IdentityID, event.ObservedAtMs); err != nil {
				return false, err
			}
		}
	}
	if late {
		ok, err := r.settleProviderLaunchIntent(event.Expected.ID, *event.Owner, "admitted", nil, nil)
		if err := requiredMutation(ok, err, "Pi intent changed during late startup"); err != nil {
			return ok, err
		}
	}
	// provider_hook_command.rs:1789-1806: a starting commit associates the preset.
	if err := r.associateCurrentLaunch(binding.IdentityID, nil); err != nil {
		return false, err
	}
	return true, nil
}

// PiObservation::propose delegates different-incarnation starts to
// BindingSessionState::admit, which clears the old owner.
func validPiReplacement(binding core.Binding, event ports.PiHookObservation) bool {
	if event.Owner != nil || event.StartupInput || event.Runtime.PID == binding.PanePID {
		return false
	}
	switch event.Kind {
	case core.PiHookStarted, core.PiHookResumed, core.PiHookForked:
		transition := binding.Session.LastTransition
		return event.IncumbentEvidence == ports.PiIncumbentGone ||
			(event.IncumbentEvidence == ports.PiIncumbentAlive && transition != nil && *transition == "ended")
	default:
		return false
	}
}

func sameOptionalIncarnation(a, b *core.ProcessIncarnation) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// PiObservation::propose permits same-process conversation turnover. The
// direct path preserves same-incarnation ownership. Managed provisional
// startup and exact late naming use the launch observation separately.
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

func (r bindingRows) rememberPiHook(event ports.PiHookObservation, prefs piStartupPreferences, fresh bool) error {
	state, err := piStartDocument(event, prefs.state, fresh)
	if err != nil {
		return err
	}
	return r.writePiSession(event.Expected.IdentityID, event.Session, state, prefs.channel)
}

func (r bindingRows) writePiSession(identity core.IdentityID, session string, state *core.ResumeDriverState, channel *bool) error {
	if err := r.retainOtherLaunchDriver(identity, piDriver); err != nil {
		return err
	}
	if _, err := r.exec("DELETE FROM identity_resume_records WHERE identity_id=? AND harness='pi'", identity); err != nil {
		return err
	}
	var version *uint16
	var doc *string
	if state != nil {
		version, doc = &state.Version, &state.JSON
	}
	_, err := r.exec(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,driver_state,driver_state_version,channel) VALUES (?,'pi','pi','default',?,?,?,?)
		ON CONFLICT(identity_id) DO UPDATE SET preferred_harness='pi',remembered_harness='pi',runtime_mode='default',
		provider_session_id=excluded.provider_session_id,driver_state=excluded.driver_state,
		driver_state_version=excluded.driver_state_version,channel=excluded.channel,stale_at_ms=NULL,resume_pending_at_ms=NULL`,
		identity, session, doc, version, channel)
	return err
}

// Native Pi driver_state::after_start replaces observed evidence but keeps a
// readable starting model when Pi supplied none. Ownerless readiness is not
// managed launch evidence, even when the payload says StartupReady.
func piStartDocument(event ports.PiHookObservation, previous *decodedDriverState, fresh bool) (*core.ResumeDriverState, error) {
	type observedModel struct {
		Model string `json:"model"`
		At    uint64 `json:"observedAtMs"`
	}
	type startupFence struct {
		Session string `json:"session"`
		PID     uint64 `json:"pid"`
		Start   string `json:"start"`
	}
	// Preserve the native document's field order, including its v5 Idle shape.
	document := struct {
		Model         *string         `json:"model,omitempty"`
		Activity      *launchActivity `json:"activity,omitempty"`
		NoStartupIdle *startupFence   `json:"noStartupIdle,omitempty"`
		Observed      *observedModel  `json:"observed,omitempty"`
	}{}
	if previous != nil {
		document.Model = previous.model
	}
	version := uint16(1)
	if validHookModel(event.Model) {
		document.Model = &event.Model
		document.Observed = &observedModel{event.Model, event.ObservedAtMs}
		version = 5
	}
	if event.Owner != nil {
		switch {
		case previous != nil && previous.activity != nil && previous.activity.PID == event.Runtime.PID &&
			previous.activity.Start == event.Runtime.StartIdentity:
			document.Activity = previous.activity
		case fresh && event.StartupInput && event.StartupReady:
			document.Activity = &launchActivity{Session: event.Session, PID: event.Runtime.PID,
				Start: event.Runtime.StartIdentity, State: "idle", SinceMs: event.ObservedAtMs, LastActivityMs: event.ObservedAtMs}
		default:
			document.NoStartupIdle = &startupFence{event.Session, event.Runtime.PID, event.Runtime.StartIdentity}
		}
		if document.NoStartupIdle != nil {
			version = 6
		} else if document.Observed == nil {
			version = 3
		}
	}
	if document.Model == nil && document.Activity == nil && document.NoStartupIdle == nil {
		return nil, nil
	}
	text, err := output.Marshal(document)
	return &core.ResumeDriverState{Version: version, JSON: string(text)}, err
}

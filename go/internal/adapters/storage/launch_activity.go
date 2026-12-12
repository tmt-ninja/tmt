package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ObserveLaunchActivity is native observe_bound_lifecycle_event_with for a
// launch-owned Claude start. Unless the binding already runs this launch's
// exact process, native Learning::defer only stages the start on the launch
// row (session_learning.rs:637-755). Otherwise ClaudeObservation::propose
// decides, and a start it refuses records admission_refused. Anything that
// returns false is native's Err.
func (r bindingRows) ObserveLaunchActivity(observation ports.LaunchActivityObservation) (bool, error) {
	if !validLaunchObservation(observation) {
		return false, nil
	}
	current, err := r.FindByIdentity(observation.Expected.IdentityID)
	if err != nil {
		return false, err
	}
	if !matchBinding(current, &observation.Expected, false) {
		if observation.Transition != core.LaunchTransitionStarted && observation.Transition != core.LaunchTransitionResumed {
			return false, nil
		}
		ok, err := r.matchesRacingAdmission(current, observation.Expected, observation.Owner, observation.Runtime,
			core.DriverClaude, observation.ProviderSession, observation.ObservedAtMs)
		if err != nil || !ok {
			return false, err
		}
		observation.Expected = *current
	}
	session := current.Session
	if session.RuntimeState != "running" || session.Runtime == nil || *session.Runtime != observation.Runtime ||
		session.LaunchOwner == nil || *session.LaunchOwner != observation.Owner {
		return r.stageLaunchActivity(observation)
	}
	if session.PlainProgram != nil {
		return false, nil
	}
	if session.ProviderSessionID == nil {
		switch observation.Transition {
		case core.LaunchTransitionCleared:
			// Native name_launch names a launch only by a resume or
			// compaction, and admit takes a clear only after an end.
			return r.refuseClaudeStart(current, observation)
		case core.LaunchTransitionForked:
			return r.observeClaudeFork(current, observation)
		}
		return r.adoptLateLaunchSession(observation)
	}
	switch {
	case observation.Transition == core.LaunchTransitionForked:
		return r.observeClaudeFork(current, observation)
	case observation.Transition == core.LaunchTransitionCompacted:
		return r.observeCompacted(current, observation)
	case observation.Transition == core.LaunchTransitionCleared || *session.ProviderSessionID != observation.ProviderSession:
		return r.observeClaudeSwitch(current, observation)
	}
	return r.observeAdmitted(observation)
}

// refuseClaudeStart is native's None proposal for a verified start: it
// records admission_refused on the binding this transaction matched.
func (r bindingRows) refuseClaudeStart(current *core.Binding, observation ports.LaunchActivityObservation) (bool, error) {
	_, err := r.recordStartRefusal(current, core.DriverClaude, observation.ProviderSession,
		ports.StartRefusalAdmissionRefused, observation.ObservedAtMs)
	return false, err
}

func validLaunchObservation(observation ports.LaunchActivityObservation) bool {
	return safeTime(observation.ObservedAtMs) && safeTime(observation.Owner.PID) && validStart(observation.Owner.StartIdentity) &&
		safeTime(observation.Runtime.PID) && validStart(observation.Runtime.StartIdentity) &&
		validStart(observation.ProviderSession) &&
		(observation.Transition == core.LaunchTransitionStarted || observation.Transition == core.LaunchTransitionResumed ||
			observation.Transition == core.LaunchTransitionCompacted || observation.Transition == core.LaunchTransitionCleared ||
			observation.Transition == core.LaunchTransitionForked)
}

// observeClaudeSwitch is native ClaudeObservation::propose for a start of
// the same launch-owned running process that is a clear, or names another
// conversation: a clear or resume of the same conversation is a plain
// transition, and a clear or resume to another conversation is held
// (hold_switch) until its end. Any other start of another conversation is
// refused, as admit refuses a named key (the hosted pair
// TestClaudeResumeStartupForAnotherSessionMatchesNative, whose foreign
// start is a `startup`).
func (r bindingRows) observeClaudeSwitch(current *core.Binding, observation ports.LaunchActivityObservation) (bool, error) {
	state, transition, session := current.Session, observation.Transition, observation.ProviderSession
	var next core.BindingSessionState
	ok := false
	switch {
	case *state.ProviderSessionID == session:
		next, ok = state.Transition(observation.Runtime, &session, transition, nil)
	default:
		next, ok = state.HoldSwitch(observation.Runtime, &session, transition)
	}
	if !ok {
		return r.refuseClaudeStart(current, observation)
	}
	return r.commitClaudeStart(current, observation, next)
}

// observeClaudeFork is native propose for a fork of the same launch-owned
// running process: core admit (an unnamed key is named, a named key admits
// only its own conversation), committed like the other starts.
func (r bindingRows) observeClaudeFork(current *core.Binding, observation ports.LaunchActivityObservation) (bool, error) {
	session := observation.ProviderSession
	next, ok := current.Session.Admit(observation.Runtime, &session, core.LaunchTransitionForked)
	if !ok {
		return r.refuseClaudeStart(current, observation)
	}
	return r.commitClaudeStart(current, observation, next)
}

// commitClaudeStart is native commit_session for a proposed Claude start:
// one binding CAS, then the remembered session and launch state, the
// capture fence and the preset association.
func (r bindingRows) commitClaudeStart(current *core.Binding, observation ports.LaunchActivityObservation,
	next core.BindingSessionState,
) (bool, error) {
	state, session := current.Session, observation.ProviderSession
	var old *string
	var version *uint16
	err := r.one(`SELECT driver_state, driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness=?`, current.IdentityID, core.DriverClaude).Scan(&old, &version)
	if err != nil && !isNoRows(err) {
		return false, err
	}
	document, previous, valid := loadActivityDocument(old, version)
	if !valid {
		return false, nil
	}
	encoded, nextVersion, err := launchStartDocument(document, previous, observation)
	if err != nil {
		return false, err
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_start_refusal=NULL, runtime_state=?1, last_transition=?2, observed_provider_session_id=?3
		WHERE id=?4 AND runtime_state=?5 AND last_transition IS ?6 AND runtime_pid=?7 AND runtime_start_identity=?8
			AND observed_provider_session_id IS ?9`,
		next.RuntimeState, *next.LastTransition, next.ProviderSessionID, current.ID, state.RuntimeState,
		state.LastTransition, observation.Runtime.PID, observation.Runtime.StartIdentity, state.ProviderSessionID))
	if err != nil || !changed {
		return false, err
	}
	if err := r.rememberDriverSession(current.IdentityID, core.DriverClaude, "default", session, &encoded, &nextVersion); err != nil {
		return false, err
	}
	// Native set_session_state fences input batches when the runtime leaves
	// running or the observed key changes.
	if next.RuntimeState != "running" || !sameOptionalString(next.ProviderSessionID, state.ProviderSessionID) {
		if err := r.closeBindingCapture(current.ID, observation.ObservedAtMs); err != nil {
			return false, err
		}
	}
	// provider_hook_command.rs:1789-1806: a starting commit associates the preset.
	err = r.associateCurrentLaunch(current.IdentityID, nil)
	return err == nil, err
}

// observeCompacted is native ClaudeObservation::propose for a compaction of
// the running key (BindingSessionState::transition) committed with
// commit_session's remembered launch state: the binding records the
// compaction and the driver state keeps its source counters and turn
// evidence (after_compaction, after_launch_start).
func (r bindingRows) observeCompacted(current *core.Binding, observation ports.LaunchActivityObservation) (bool, error) {
	session := observation.ProviderSession
	next, ok := current.Session.Transition(observation.Runtime, &session, core.LaunchTransitionCompacted, nil)
	if !ok {
		return r.refuseClaudeStart(current, observation)
	}
	var old *string
	var version *uint16
	err := r.one(`SELECT driver_state, driver_state_version FROM identity_session_preferences
		WHERE identity_id = ? AND remembered_harness = ? AND provider_session_id = ?`,
		current.IdentityID, core.DriverClaude, session).Scan(&old, &version)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	encoded, nextVersion, err := compactedClaudeDocument(old, version, observation)
	if err != nil {
		return false, err
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_start_refusal = NULL, last_transition = ?1
		WHERE id = ?2 AND runtime_state = 'running' AND last_transition IS ?3 AND runtime_pid = ?4
			AND runtime_start_identity = ?5 AND observed_provider_session_id = ?6`,
		*next.LastTransition, current.ID, current.Session.LastTransition, observation.Runtime.PID,
		observation.Runtime.StartIdentity, session))
	if err != nil || !changed {
		return false, err
	}
	ok, err = affectedOne(r.exec(`UPDATE identity_session_preferences SET driver_state = ?1, driver_state_version = ?2
		WHERE identity_id = ?3 AND remembered_harness = ?4 AND provider_session_id = ?5
			AND driver_state IS ?6 AND driver_state_version IS ?7`,
		encoded, nextVersion, current.IdentityID, core.DriverClaude, session, old, version))
	err = requiredMutation(ok, err, "Claude compaction preferences changed")
	return err == nil, err
}

// compactedClaudeDocument is native Claude driver_state for a Compacted
// start: started(model, no usage, previous consumption and activity), then
// after_launch_start with no startup readiness.
func compactedClaudeDocument(raw *string, version *uint16, observation ports.LaunchActivityObservation) (string, uint16, error) {
	document, _, valid := loadActivityDocument(raw, version)
	if !valid {
		document = make(map[string]json.RawMessage)
	}
	started, err := startedDocument(document, observation)
	if err != nil {
		return "", 0, err
	}
	previous := &decodedDriverState{}
	if raw != nil && version != nil && valid {
		if decoded := readDriverState(&core.ResumeDriverState{Version: *version, JSON: *raw}); decoded != nil {
			previous = decoded
		}
	}
	return compactedLaunchDocument(started, previous, observation.ProviderSession, observation.Runtime)
}

func (r bindingRows) stageLaunchActivity(observation ports.LaunchActivityObservation) (bool, error) {
	binding, owner, now := observation.Expected.ID, observation.Owner, observation.ObservedAtMs
	var storedDigest, status string
	var starts uint64
	var pendingPID *uint64
	var pendingStart, pendingSession, pendingTransition *string
	err := r.one(`SELECT preferences_fingerprint, created_at_ms, status, provider_pid, provider_start, provider_session,
		provider_transition FROM launch_observations
		WHERE binding_id = ?1 AND owner_pid = ?2 AND owner_start = ?3 AND driver = ?4 AND status IN ('intent', 'pending')
			AND created_at_ms <= ?5 AND expires_at_ms > ?5`, binding, owner.PID, owner.StartIdentity, core.DriverClaude, now).
		Scan(&storedDigest, &starts, &status, &pendingPID, &pendingStart, &pendingSession, &pendingTransition)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	matches, err := r.launchObservationMatchesPreferences(observation, storedDigest, starts)
	if err != nil || !matches {
		return false, err
	}
	if status == "pending" {
		// Native defer: the same staged start is already deferred; any other
		// settles the launch as a storage conflict.
		if pendingPID != nil && *pendingPID == observation.Runtime.PID && pendingStart != nil &&
			*pendingStart == observation.Runtime.StartIdentity && pendingSession != nil &&
			*pendingSession == observation.ProviderSession && pendingTransition != nil &&
			*pendingTransition == string(observation.Transition) {
			return true, nil
		}
		changed, err := r.settleProviderLaunchIntent(binding, owner, "settled", new("storage"), new("conflict"))
		return false, requiredMutation(changed, err, "Claude launch changed during a conflicting start")
	}
	encoded, version, err := launchStartDocument(nil, nil, observation)
	if err != nil {
		return false, err
	}
	return affectedOne(r.exec(`UPDATE launch_observations SET status = 'pending', provider_pid = ?1,
		provider_start = ?2, provider_session = ?3, runtime_mode = 'default', observed_at_ms = ?4,
		provider_transition = ?5, driver_state = ?6, driver_state_version = ?7, step = NULL, reason = NULL, detail = NULL
		WHERE binding_id = ?8 AND owner_pid = ?9 AND owner_start = ?10 AND driver = ?11 AND status = 'intent'
			AND preferences_fingerprint = ?12 AND created_at_ms <= ?4 AND expires_at_ms > ?4`,
		observation.Runtime.PID, observation.Runtime.StartIdentity, observation.ProviderSession, now,
		observation.Transition, encoded, version, binding, owner.PID, owner.StartIdentity, core.DriverClaude, storedDigest))
}

func (r bindingRows) launchObservationMatchesPreferences(observation ports.LaunchActivityObservation, storedDigest string, starts uint64) (bool, error) {
	digest, err := launchPreferencesFingerprint(r.records, observation.Expected.ID)
	if err != nil || digest == storedDigest {
		return err == nil, err
	}
	return r.matchingResumeObservation(observation.Expected.IdentityID, core.DriverClaude, "default", observation.ProviderSession, storedDigest, starts, true)
}

// Like native continue_awaiting_session, adoption is restricted to the
// exact launch-owned process and the same preferences under the writer.
func (r bindingRows) adoptLateLaunchSession(observation ports.LaunchActivityObservation) (bool, error) {
	binding, owner, now := observation.Expected, observation.Owner, observation.ObservedAtMs
	var err error
	matches := binding.Session.ProviderSessionID == nil
	// Native continue_awaiting_session (provider_hook_command.rs:2175-2246):
	// a running, sessionless, launch-owned binding learns its first starting
	// session from the hook alone. The caller matched the exact binding,
	// runtime and launch owner; this transaction is the binding and
	// preferences CAS. The launch row is not consulted, so a native launch's
	// row, still at intent, is continued like Go's own (GO2-23).
	if !matches {
		var stored *storedLaunchIntent
		stored, err = r.findLaunchIntent(ports.LaunchIntent{Expected: binding, Owner: owner})
		if err != nil || stored == nil || stored.driver != core.DriverClaude || stored.status != "admitted" ||
			now < stored.starts || now >= stored.expires {
			return false, err
		}
		matches, err = r.matchingResumeObservation(binding.IdentityID, core.DriverClaude, "default",
			observation.ProviderSession, stored.digest, stored.starts, true)
		if err == nil && !matches && *binding.Session.ProviderSessionID == observation.ProviderSession {
			var digest string
			digest, err = launchPreferencesFingerprint(r.records, binding.ID)
			if err == nil && digest == stored.digest {
				matches, err = r.hasPendingResumeAt(binding.IdentityID, *stored)
			}
		}
	}
	if err != nil || !matches {
		return false, err
	}

	// Native remember carries state forward within the same driver.
	var old *string
	var version *uint16
	err = r.one(`SELECT driver_state, driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness=?`, binding.IdentityID, core.DriverClaude).Scan(&old, &version)
	if err != nil && !isNoRows(err) {
		return false, err
	}
	document, previous, valid := loadActivityDocument(old, version)
	if !valid {
		return false, nil
	}
	encoded, next, err := launchStartDocument(document, previous, observation)
	if observation.Transition == core.LaunchTransitionCompacted {
		// Native name_launch admits a compaction that names the launch.
		encoded, next, err = compactedClaudeDocument(old, version, observation)
	}
	if err != nil {
		return false, err
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_start_refusal=NULL, observed_provider_session_id=?1, last_transition=?2
		WHERE id=?3 AND identity_id=?4 AND observed_provider_session_id IS ?5`,
		observation.ProviderSession, observation.Transition, binding.ID, binding.IdentityID, binding.Session.ProviderSessionID))
	if err != nil || !changed {
		return false, err
	}
	if err = r.rememberDriverSession(binding.IdentityID, core.DriverClaude, "default", observation.ProviderSession, &encoded, &next); err != nil {
		return false, err
	}
	// provider_hook_command.rs:1789-1806: a starting commit associates the preset.
	err = r.associateCurrentLaunch(binding.IdentityID, nil)
	return err == nil, err
}

// AdoptInitialSession mirrors native commit_initial_session. The caller
// supplies an independently proved process; the IMMEDIATE transaction
// checks the unchanged default binding and empty remembered selection.
func (r bindingRows) AdoptInitialSession(event ports.InitialSessionAdoption) (bool, error) {
	var mode core.ResumeRuntimeMode
	switch event.Driver {
	case core.DriverClaude:
		mode = "default"
	case core.DriverCodex:
		mode = core.ResumeRuntimeEmbedded
	default:
		return false, nil
	}
	expected := event.Expected
	if expected.Session != (core.BindingSessionState{RuntimeState: "unknown"}) ||
		!safeTime(event.ObservedAtMs) || !safeTime(event.Runtime.PID) ||
		!validStart(event.Runtime.StartIdentity) || !validStart(event.ProviderSession) {
		return false, nil
	}
	current, err := r.ReadResume(expected.IdentityID)
	if err != nil || current == nil || !matchBinding(current.PriorBinding, &expected, false) ||
		current.Fence != event.Fence || current.Selected != nil {
		return false, err
	}
	var retained bool
	err = r.one("SELECT EXISTS(SELECT 1 FROM identity_resume_records WHERE identity_id=?)",
		expected.IdentityID).Scan(&retained)
	if err != nil || retained {
		return false, err
	}
	next := core.BindingSessionState{RuntimeState: "running", LastTransition: new("started"),
		Runtime: &event.Runtime, ProviderSessionID: &event.ProviderSession}
	ok, err := r.replaceObservedSession(expected.ID, expected.Session, next, event.ObservedAtMs)
	if err != nil || !ok {
		return false, err
	}
	ok, err = r.rememberInitialSession(expected.IdentityID, event.Driver, mode, event.ProviderSession)
	return ok, requiredMutation(ok, err, "preferences changed during initial session adoption")
}

// rememberInitialSession preserves the existing preferred driver and
// nullable channel when the first remembered key is admitted.
func (r bindingRows) rememberInitialSession(id core.IdentityID, driver core.DriverName, mode core.ResumeRuntimeMode, session string) (bool, error) {
	return affectedOne(r.exec(`INSERT INTO identity_session_preferences
		(identity_id,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?,?,?,?)
		ON CONFLICT(identity_id) DO UPDATE SET remembered_harness=excluded.remembered_harness,
		runtime_mode=excluded.runtime_mode,provider_session_id=excluded.provider_session_id,
		driver_state=NULL,driver_state_version=NULL,stale_at_ms=NULL,resume_pending_at_ms=NULL`,
		id, driver, mode, session))
}

// ContinueClaudeSession applies a proved same-runtime continuation in the
// caller's write transaction. The binding and all preferences are fenced.
func (r bindingRows) ContinueClaudeSession(event ports.OwnedSessionContinuation) (bool, error) {
	return r.continueTmuxSession(event, core.DriverClaude, "default", "Claude continuation binding changed")
}

// ContinueCodexSession remembers the exact embedded runtime's next session.
func (r bindingRows) ContinueCodexSession(event ports.OwnedSessionContinuation) (bool, error) {
	if event.Runtime.PID == event.Expected.PanePID || event.Runtime.PID == event.Owner.PID {
		return false, nil
	}
	return r.continueTmuxSession(event, core.DriverCodex, core.ResumeRuntimeEmbedded, "Codex continuation binding changed")
}

func (r bindingRows) continueTmuxSession(event ports.OwnedSessionContinuation, driver core.DriverName,
	mode core.ResumeRuntimeMode, bindingChanged string,
) (bool, error) {
	expected := &event.Expected
	state := expected.Session
	if expected.Server.Host != "tmux" || state.RuntimeState != "unknown" || state.LastTransition == nil ||
		state.PlainProgram != nil || state.Runtime == nil || *state.Runtime != event.Runtime ||
		state.LaunchOwner == nil || *state.LaunchOwner != event.Owner ||
		!safeTime(event.Runtime.PID) || !validStart(event.Runtime.StartIdentity) ||
		!safeTime(event.Owner.PID) || !validStart(event.Owner.StartIdentity) ||
		!validStart(event.Session) || !safeTime(event.ObservedAtMs) {
		return false, nil
	}
	switch *state.LastTransition {
	case "cleared", "resumed", "ended":
	default:
		return false, nil
	}
	current, err := r.ReadResume(expected.IdentityID)
	if err != nil || current == nil || !matchBinding(current.PriorBinding, expected, false) ||
		current.Fence != event.PreferencesFence {
		return false, err
	}
	return r.continueOwnedSession(*expected, driver, mode, event.Session, event.ObservedAtMs, bindingChanged)
}

// continueOwnedSession implements native continue_session and remember after
// the caller's exact binding and preference checks.
func (r bindingRows) continueOwnedSession(expected core.Binding, driver core.DriverName, mode core.ResumeRuntimeMode, session string,
	observedAtMs uint64, bindingChanged string,
) (bool, error) {
	state := expected.Session
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='running',observed_provider_session_id=?,
		plain_program=NULL,runtime_start_refusal=NULL WHERE id=?`, session, expected.ID))
	if err := requiredMutation(changed, err, bindingChanged); err != nil {
		return false, err
	}
	if state.ProviderSessionID == nil || *state.ProviderSessionID != session {
		if state.ProviderSessionID != nil {
			if err := endDigestContinuation(r.records, expected.IdentityID, observedAtMs); err != nil {
				return false, err
			}
		}
		if err := r.closeBindingCapture(expected.ID, observedAtMs); err != nil {
			return false, err
		}
	}
	// Native remember does not select a preferred driver or promote its
	// retained row. Only current same-driver state carries forward.
	if err := r.retainOtherLaunchDriver(expected.IdentityID, driver); err != nil {
		return false, err
	}
	if _, err := r.exec("DELETE FROM identity_resume_records WHERE identity_id=? AND harness=?", expected.IdentityID, driver); err != nil {
		return false, err
	}
	_, err = r.exec(`INSERT INTO identity_session_preferences(identity_id,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?1,?2,?3,?4)
		ON CONFLICT(identity_id) DO UPDATE SET
			channel=CASE WHEN remembered_harness IS NULL OR remembered_harness=excluded.remembered_harness THEN channel END,
			driver_state=CASE WHEN remembered_harness=excluded.remembered_harness THEN driver_state END,
			driver_state_version=CASE WHEN remembered_harness=excluded.remembered_harness THEN driver_state_version END,
			remembered_harness=excluded.remembered_harness,runtime_mode=excluded.runtime_mode,provider_session_id=excluded.provider_session_id,
			stale_at_ms=NULL,resume_pending_at_ms=NULL`, expected.IdentityID, driver, mode, session)
	return err == nil, err
}

// The fingerprint matches the native ordered JSON arrays of stored preference
// and resume rows. Include inactive harnesses and NULL values in the fence.
func launchPreferencesFingerprint(r records, binding core.BindingID) (string, error) {
	return fingerprintPreferenceRows(r, binding,
		"SELECT p.* FROM identity_session_preferences p JOIN bindings b ON b.identity_id = p.identity_id WHERE b.id = ?")
}

// ReadCaptureSelectionFingerprint reads the selection fence in the caller's snapshot.
func (r bindingRows) ReadCaptureSelectionFingerprint(binding core.BindingID) (string, error) {
	return captureSelectionFingerprint(r.records, binding)
}

// Native queued capture allows the current remembered state to advance
// between host proof and preparation while fencing the rest of the selection.
func captureSelectionFingerprint(r records, binding core.BindingID) (string, error) {
	return fingerprintPreferenceRows(r, binding, `SELECT p.identity_id,p.preferred_harness,p.remembered_harness,
		p.runtime_mode,p.provider_session_id,p.stale_at_ms,p.resume_pending_at_ms,p.channel
		FROM identity_session_preferences p JOIN bindings b ON b.identity_id=p.identity_id WHERE b.id=?`)
}

func fingerprintPreferenceRows(r records, binding core.BindingID, current string) (string, error) {
	sources := [...]string{
		current,
		"SELECT r.* FROM identity_resume_records r JOIN bindings b ON b.identity_id = r.identity_id WHERE b.id = ? ORDER BY r.harness",
	}
	values := make([][][]any, 0, len(sources))
	for _, source := range sources {
		rows, err := fingerprintRows(r, source, binding)
		if err != nil {
			return "", err
		}
		values = append(values, rows)
	}
	encoded, err := jsonv2.Marshal(values)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

func fingerprintRows(r records, query string, id any) ([][]any, error) {
	rows, err := r.query(query, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := [][]any{}
	for rows.Next() {
		row, destinations := make([]any, len(columns)), make([]any, len(columns))
		for i := range row {
			destinations[i] = &row[i]
		}
		if err := rows.Scan(destinations...); err != nil {
			return nil, err
		}
		for _, value := range row {
			switch value.(type) {
			case nil, string, int64:
			default:
				return nil, errors.New("invalid stored launch preference value")
			}
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

type launchActivity struct {
	Session        string  `json:"session"`
	PID            uint64  `json:"pid"`
	Start          string  `json:"start"`
	State          string  `json:"state"`
	Turn           *string `json:"turn"`
	SinceMs        uint64  `json:"sinceMs"`
	LastActivityMs uint64  `json:"lastActivityMs"`
}

// reportedStartModel is the valid model a start reported (native
// driver_state::started filters with valid_model), or nil.
func reportedStartModel(observation ports.LaunchActivityObservation) *string {
	if observation.Model == nil || !validHookModel(*observation.Model) {
		return nil
	}
	return observation.Model
}

// startedDocument is native driver_state::after_start for a Claude start:
// a valid reported model becomes the remembered and the observed model,
// otherwise the previous model stays; only a resumed start keeps usage, as
// reported. Every other field of the previous document is dropped.
func startedDocument(previous map[string]json.RawMessage, observation ports.LaunchActivityObservation) (map[string]json.RawMessage, error) {
	document := make(map[string]json.RawMessage)
	if model := reportedStartModel(observation); model != nil {
		encoded, err := output.Marshal(*model)
		if err != nil {
			return nil, err
		}
		document["model"] = encoded
		if err := recordHookModel(document, *model, observation.ObservedAtMs); err != nil {
			return nil, err
		}
	} else if raw := previous["model"]; raw != nil {
		var model string
		if json.Unmarshal(raw, &model) == nil && validHookModel(model) {
			document["model"] = raw
		}
	}
	if tokens := observation.ContextTokens; tokens != nil && (observation.Transition == core.LaunchTransitionResumed ||
		observation.Transition == core.LaunchTransitionForked) && core.ValidJSSafeInteger(*tokens) && safeTime(observation.ObservedAtMs) && observation.ObservedAtMs > 0 {
		encoded, err := output.Marshal(struct {
			Tokens       uint64 `json:"tokens"`
			ObservedAtMs uint64 `json:"observedAtMs"`
		}{*tokens, observation.ObservedAtMs})
		if err != nil {
			return nil, err
		}
		document["usage"] = encoded
	}
	return document, nil
}

// launchStartDocument is native after_start then after_launch_start: the
// same process keeps its activity, a ready start begins idle, and any other
// start records that startup idle is suppressed.
func launchStartDocument(previous map[string]json.RawMessage, activity *launchActivity, observation ports.LaunchActivityObservation) (string, uint16, error) {
	document, err := startedDocument(previous, observation)
	if err != nil {
		return "", 0, err
	}
	runtime, session := observation.Runtime, observation.ProviderSession
	if activity != nil && activity.PID == runtime.PID && activity.Start == runtime.StartIdentity {
		return activityDocument(document, *activity)
	}
	if observation.InitialIdle {
		return activityDocument(document, launchActivity{
			Session: session, PID: runtime.PID, Start: runtime.StartIdentity, State: "idle",
			SinceMs: observation.ObservedAtMs, LastActivityMs: observation.ObservedAtMs,
		})
	}
	return suppressStartupIdle(document, session, runtime)
}

func suppressStartupIdle(document map[string]json.RawMessage, session string, runtime core.ProcessIncarnation) (string, uint16, error) {
	return storeLaunchActivity(document, "noStartupIdle", 6, struct {
		Session string `json:"session"`
		PID     uint64 `json:"pid"`
		Start   string `json:"start"`
	}{session, runtime.PID, runtime.StartIdentity})
}

func activityDocument(document map[string]json.RawMessage, activity launchActivity) (string, uint16, error) {
	delete(document, "noStartupIdle")
	version := uint16(3)
	if document["observed"] != nil {
		version = 5
	} else if document["consumption"] != nil {
		version = 4
	}
	return storeLaunchActivity(document, "activity", version, activity)
}

func storeLaunchActivity(document map[string]json.RawMessage, field string, version uint16, data any) (string, uint16, error) {
	encoded, err := output.Marshal(data)
	if err != nil {
		return "", 0, err
	}
	document[field] = encoded
	result, err := encodeDriverState(document)
	if err != nil {
		return "", 0, err
	}
	return result, version, nil
}

var errOversizedDriverState = errors.New("launch activity exceeds the driver state limit")

func encodeDriverState(document map[string]json.RawMessage) (string, error) {
	encoded, err := output.Marshal(document)
	if err != nil {
		return "", err
	}
	if len(encoded) > 4096 {
		return "", errOversizedDriverState
	}
	return string(encoded), nil
}

func loadActivityDocument(raw *string, version *uint16) (map[string]json.RawMessage, *launchActivity, bool) {
	document := make(map[string]json.RawMessage)
	if raw == nil {
		return document, nil, true
	}
	if version == nil || *version < 1 || *version > 6 ||
		json.Unmarshal([]byte(*raw), &document) != nil || document == nil {
		return nil, nil, false
	}
	activity := document["activity"]
	if activity == nil {
		return document, nil, true
	}
	var previous launchActivity
	if json.Unmarshal(activity, &previous) != nil {
		return nil, nil, false
	}
	return document, &previous, true
}

func (r bindingRows) observeAdmitted(observation ports.LaunchActivityObservation) (bool, error) {
	var old *string
	var version *uint16
	var pending *uint64
	err := r.one(`SELECT driver_state, driver_state_version, resume_pending_at_ms FROM identity_session_preferences
		WHERE identity_id = ? AND remembered_harness = ? AND provider_session_id = ?`,
		observation.Expected.IdentityID, core.DriverClaude, observation.ProviderSession).Scan(&old, &version, &pending)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if pending != nil {
		return r.adoptLateLaunchSession(observation)
	}
	document, previous, valid := loadActivityDocument(old, version)
	if !valid {
		return !observation.InitialIdle, nil
	}
	encoded, next, err := launchStartDocument(document, previous, observation)
	if err != nil {
		return false, err
	}
	changed, err := affectedOne(r.exec(`UPDATE identity_session_preferences SET driver_state = ?1, driver_state_version = ?2
		WHERE identity_id = ?3 AND remembered_harness = ?4 AND provider_session_id = ?5
			AND driver_state IS ?6 AND driver_state_version IS ?7`,
		encoded, next, observation.Expected.IdentityID, core.DriverClaude, observation.ProviderSession, old, version))
	if err != nil || !changed {
		return false, err
	}
	// Native commit_session clears the start refusal on every committed start.
	_, err = r.exec("UPDATE bindings SET runtime_start_refusal = NULL WHERE id = ?", observation.Expected.ID)
	return err == nil, err
}

func runtimeActivityDocument(document map[string]json.RawMessage, next *launchActivity) (string, uint16, error) {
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
			encoded, err := encodeRuntimeActivity(document)
			if !errors.Is(err, errOversizedDriverState) {
				return encoded, candidate.version, err
			}
			delete(document, candidate.field)
		}
	}
	if document["consumption"] != nil {
		encoded, err := fitDriverConsumption(document, encodeRuntimeActivity)
		if !errors.Is(err, errOversizedDriverState) {
			return encoded, 4, err
		}
		delete(document, "consumption")
	}
	encoded, err := encodeRuntimeActivity(document)
	return encoded, 3, err
}

func encodeRuntimeActivity(document map[string]json.RawMessage) (string, error) {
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

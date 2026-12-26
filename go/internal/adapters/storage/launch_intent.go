package storage

import (
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	launchMaximumLeaseMs = 24 * 60 * 60 * 1000
	launchRetainedCount  = 8
)

func (r bindingRows) ReadSessionLearning(bindingID core.BindingID, nowMs uint64) (*core.SessionLearningDisplay, error) {
	if !core.ValidJSSafeInteger(nowMs) {
		return nil, errInvalidResumeRow
	}
	var diagnostic core.SessionLearningDisplay
	var step, reason *string
	// Match native launch_observations.rs::latest. A newest row without
	// diagnostics still supersedes older rows.
	err := r.one(`SELECT driver,status,step,reason,detail FROM launch_observations
		WHERE binding_id=? AND expires_at_ms>?
		ORDER BY created_at_ms DESC,owner_pid DESC,owner_start DESC LIMIT 1`, bindingID, nowMs).
		Scan(&diagnostic.Driver, &diagnostic.Status, &step, &reason, &diagnostic.Detail)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if step == nil && reason == nil && diagnostic.Detail == nil {
		return nil, nil
	}
	if step == nil || reason == nil {
		return nil, errInvalidResumeRow
	}
	diagnostic.Step, diagnostic.Reason = *step, *reason
	return &diagnostic, nil
}

type storedLaunchIntent struct {
	driver      core.DriverName
	starts      uint64
	expires     uint64
	digest      string
	status      string
	runtimePID  *uint64
	runtimeKey  *string
	session     *string
	mode        *string
	transition  *core.LaunchTransition
	observedAt  *uint64
	driverState *string
	version     *uint16
}

func validLaunchIntent(in ports.LaunchIntent) bool {
	// Native run_command/run.rs marks the exact resume pending for every
	// resumed harness, Pi included (mark_resume_pending before the spawn).
	// A fresh Antigravity launch is prepared on any host (native
	// drivers/agy.rs prepare_launch has no host gate); its exact resume
	// stays on tmux.
	validDriver := in.Driver.Valid() || in.Driver == piDriver ||
		in.Driver == agyDriver && (in.Expected.Server.Host == "tmux" || in.Resume == nil)
	return validDriver && safeTime(in.Owner.PID) && validStart(in.Owner.StartIdentity) &&
		safeTime(in.CreatedAtMs) && safeTime(in.ExpiresAtMs) && in.ExpiresAtMs > in.CreatedAtMs &&
		in.ExpiresAtMs-in.CreatedAtMs <= launchMaximumLeaseMs
}

func (r bindingRows) findLaunchIntent(intent ports.LaunchIntent) (*storedLaunchIntent, error) {
	var stored storedLaunchIntent
	err := r.one(`SELECT driver, created_at_ms, expires_at_ms, preferences_fingerprint, status,
		provider_pid, provider_start, provider_session, runtime_mode, provider_transition, observed_at_ms,
		driver_state, driver_state_version
		FROM launch_observations WHERE binding_id = ? AND owner_pid = ? AND owner_start = ?`,
		intent.Expected.ID, intent.Owner.PID, intent.Owner.StartIdentity).
		Scan(&stored.driver, &stored.starts, &stored.expires, &stored.digest, &stored.status, &stored.runtimePID,
			&stored.runtimeKey, &stored.session, &stored.mode, &stored.transition, &stored.observedAt, &stored.driverState, &stored.version)
	return optional(&stored, err)
}

func (s storedLaunchIntent) matches(intent ports.LaunchIntent, digest string) bool {
	return s.driver == intent.Driver && s.starts == intent.CreatedAtMs && s.expires == intent.ExpiresAtMs && s.digest == digest
}

func (r bindingRows) CreateLaunchIntent(intent ports.LaunchIntent) (bool, error) {
	if !validLaunchIntent(intent) || intent.Resume != nil && (intent.Resume.PendingAtMs != nil || intent.Resume.AdmissionFence != nil) {
		return false, nil
	}
	binding, err := r.FindByIdentity(intent.Expected.IdentityID)
	// Native begin_launch_observation fences only the exact row; liveness
	// is the CLI's can_admit gate (cli/launch_admission.go).
	if err != nil || !matchBinding(binding, &intent.Expected, false) ||
		(intent.Driver == piDriver && !emptyPiLaunchBinding(*binding)) {
		return false, err
	}
	digest, err := r.launchIntentFingerprint(intent, *binding)
	if err != nil {
		return false, err
	}
	return r.insertLaunchIntent(intent, digest)
}

func (r bindingRows) insertLaunchIntent(intent ports.LaunchIntent, digest string) (bool, error) {
	bindingID := intent.Expected.ID
	if _, err := r.exec("DELETE FROM launch_observations WHERE binding_id = ? AND expires_at_ms <= ?",
		bindingID, intent.CreatedAtMs); err != nil {
		return false, err
	}
	stored, err := r.findLaunchIntent(intent)
	if err != nil {
		return false, err
	}
	if stored != nil {
		return stored.status == "intent" && stored.matches(intent, digest), nil
	}
	if _, err := r.exec(`DELETE FROM launch_observations WHERE binding_id = ?1 AND (owner_pid, owner_start) IN (
		SELECT owner_pid, owner_start FROM launch_observations WHERE binding_id = ?1
		ORDER BY created_at_ms DESC, owner_pid DESC, owner_start DESC LIMIT -1 OFFSET ?2)`,
		bindingID, launchRetainedCount-1); err != nil {
		return false, err
	}
	return affectedOne(r.exec(`INSERT INTO launch_observations (binding_id, owner_pid, owner_start, driver,
		created_at_ms, expires_at_ms, preferences_fingerprint, step, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'input', 'not_admitted')`,
		bindingID, intent.Owner.PID, intent.Owner.StartIdentity, intent.Driver, intent.CreatedAtMs, intent.ExpiresAtMs, digest))
}

func (r bindingRows) AdmitLaunch(admission ports.LaunchAdmission) (*core.Binding, error) {
	intent := admission.Intent
	runtime, now := admission.Runtime, admission.ObservedAtMs
	if !validLaunchIntent(intent) || !safeTime(runtime.PID) || !validStart(runtime.StartIdentity) ||
		now < intent.CreatedAtMs || now >= intent.ExpiresAtMs || !validLaunchChannel(admission) {
		return nil, nil
	}
	binding, err := r.FindByIdentity(intent.Expected.IdentityID)
	// Native admit_foreground fences the exact row; a stale running key is
	// the CLI's can_admit gate before launch (cli/launch_admission.go).
	if err != nil || !matchBinding(binding, &intent.Expected, false) {
		return nil, err
	}
	// Replayed process evidence cannot resurrect an already settled runtime.
	if binding.Session.Runtime != nil && *binding.Session.Runtime == runtime {
		return nil, nil
	}
	stored, err := r.findLaunchIntent(intent)
	if err != nil || stored == nil {
		return nil, err
	}
	if stored.status != "intent" && stored.status != "pending" {
		return nil, nil
	}
	digest, err := r.launchIntentFingerprint(intent, *binding)
	if err != nil {
		return nil, err
	}
	if !stored.matches(intent, digest) {
		if intent.Resume != nil {
			return nil, resumeDrift()
		}
		return nil, nil
	}

	if intent.Driver == piDriver {
		return r.admitPlainPi(admission, *binding, *stored)
	}
	if intent.Driver == agyDriver {
		return r.admitPlainAgy(admission, *binding, *stored)
	}

	transition := core.LaunchTransitionStarted
	runtimeState := "running"
	session := stored.session
	if intent.Resume != nil && intent.Resume.PendingAtMs != nil {
		session = &intent.Resume.ProviderSession
		transition = core.LaunchTransitionResumed
	}
	if admission.LeaseSession != "" {
		if session != nil && *session != admission.LeaseSession {
			return nil, nil
		}
		if intent.Resume != nil {
			if intent.Resume.ProviderSession != admission.LeaseSession {
				return nil, resumeDrift()
			}
			transition = core.LaunchTransitionResumed
		}
		session = &admission.LeaseSession
	}
	if stored.status == "pending" && !matchesPendingLaunch(*stored, runtime) {
		return nil, nil
	}
	status := "admitted"
	var step, reason, owed *string
	if admission.Observed == ports.LaunchStopped {
		// Native record_stopped_launch (binding/session.rs:329-358) keeps
		// the admitted key (the resumed session, never a staged one,
		// admission.rs:168) and the owner for duplicate refusal, Unknown and
		// without delivery. The observation is Admitted when the key learned
		// a session, else Settled as a storage conflict (admission.rs:272-293).
		runtimeState = "unknown"
		if intent.Resume == nil || intent.Resume.PendingAtMs == nil {
			session = nil
		}
		// admission.rs:147-166: a staged session that names another thread
		// than the admitted key settles the launch as a conflict, unadmitted.
		if stored.status == "pending" && session != nil && *stored.session != *session {
			ok, err := r.settleProviderLaunchIntent(binding.ID, intent.Owner, "settled", new("storage"), new("conflict"))
			return nil, requiredMutation(ok, err, "launch intent changed during stopped admission")
		}
		if session == nil {
			status, step, reason = "settled", new("storage"), new("conflict")
		}
	} else if admission.Observed == ports.LaunchExited {
		// Native record_launched_exit retains the exact incarnation, without
		// learning a staged session or admitting it for live delivery.
		if stored.observedAt != nil && *stored.observedAt > now {
			return nil, nil
		}
		// A Codex lease keys the exit on the thread it proved (admitted_key);
		// that learned key is Admitted, an unlearned one Settled LaunchEnded
		// (admission.rs:272-293).
		transition, runtimeState = launchTransitionEnded, "ended"
		if admission.LeaseSession == "" {
			session = nil
			status, step, reason = "settled", new("storage"), new("launch_ended")
		}
	} else if stored.status == "pending" {
		// Native admission learns the staged session whatever it is
		// (preferences_match only); a resumed hook may name another thread.
		session = stored.session
		if err := r.rememberLaunch(binding.IdentityID, intent.Driver, *stored); err != nil {
			return nil, err
		}
		transition = *stored.transition
		owed = stored.owedStartText()
		if transition == launchTransitionEnded {
			runtimeState = "unknown"
		}
	}
	nextDigest := digest
	if admission.Channel == nil && intent.Resume != nil && intent.Resume.PendingAtMs != nil && stored.status == "intent" {
		nextDigest, err = r.reselectResumeDriver(intent, digest)
		if err != nil {
			return nil, err
		}
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state = ?, last_transition = ?,
		runtime_pid = ?, runtime_start_identity = ?, observed_provider_session_id = ?,
		launch_owner_pid = ?, launch_owner_start_identity = ?, start_text_owed = ?,
		runtime_start_refusal = CASE WHEN ? THEN runtime_start_refusal END, plain_program = NULL
		WHERE id = ? AND identity_id = ?`, runtimeState, transition, runtime.PID, runtime.StartIdentity, session,
		intent.Owner.PID, intent.Owner.StartIdentity, owed, admission.Observed != ports.LaunchLive, binding.ID, binding.IdentityID))
	if err != nil || !changed {
		return nil, requiredMutation(changed, err, "binding changed during launch admission")
	}
	// Like native set_session_state, a terminal observation or a launch
	// that replaces an earlier incarnation ends that run's continuation.
	if runtimeState != "running" || binding.Session.Runtime != nil {
		if err := endDigestContinuation(r.records, binding.IdentityID, now); err != nil {
			return nil, err
		}
	}
	// Native set_session_state closes open captures when the new state is
	// not Running or the key changed (bindings.rs:274-288): every admission
	// here keys a new child.
	{
		if _, err := r.exec("UPDATE capture_batches SET closed_ms = MAX(created_ms, ?1) WHERE binding_id = ?2 AND closed_ms IS NULL",
			now, binding.ID); err != nil {
			return nil, err
		}
	}
	if admission.Channel != nil {
		nextDigest, err = r.selectLaunchChannel(*binding, intent, *admission.Channel)
		if err != nil {
			return nil, err
		}
	} else if admission.Observed != ports.LaunchLive {
		// Native remember_driver (admission.rs:246-247, :312-323), fresh or
		// resumed, after staged learning is dropped (:168).
		channel, err := r.launchedChannel(binding.IdentityID, intent.Driver)
		if err != nil {
			return nil, err
		}
		if err := r.selectRememberedDriver(binding.IdentityID, intent.Driver, channel); err != nil {
			return nil, err
		}
		if nextDigest, err = launchPreferencesFingerprint(r.records, binding.ID); err != nil {
			return nil, err
		}
	}
	// Learning changed these preferences under the original fence. Preserve
	// the successor fence for subsequent exact Codex lifecycle observations.
	if admission.Observed == ports.LaunchLive && stored.status == "pending" && intent.Driver == core.DriverCodex {
		nextDigest, err = launchPreferencesFingerprint(r.records, binding.ID)
		if err != nil {
			return nil, err
		}
	}
	changed, err = affectedOne(r.exec(`UPDATE launch_observations SET status = ?7,
		provider_pid = NULL, provider_start = NULL, provider_session = NULL, provider_transition = NULL,
		runtime_mode = NULL, observed_at_ms = NULL, driver_state = NULL, driver_state_version = NULL,
		step = ?8, reason = ?9, detail = NULL, preferences_fingerprint = ?6
		WHERE binding_id = ?1 AND owner_pid = ?2 AND owner_start = ?3
		  AND status = ?4 AND preferences_fingerprint = ?5`, binding.ID, intent.Owner.PID, intent.Owner.StartIdentity,
		stored.status, digest, nextDigest, status, step, reason))
	if err != nil || !changed {
		return nil, requiredMutation(changed, err, "launch intent changed during runtime admission")
	}
	// run.rs:900-912: the admitted session takes this launch's preset. A
	// stopped or exited key is associated after admission by the CLI
	// (AssociateAdmittedLaunchPreset, run.rs:941-953), so a preset failure
	// cannot roll back its exact ownership.
	if session != nil && admission.Observed == ports.LaunchLive {
		if err := r.associateCurrentLaunch(binding.IdentityID, session); err != nil {
			return nil, err
		}
	}
	return r.FindByIdentity(binding.IdentityID)
}

// A first SessionStart can capture the pre-launch binding, then enter
// the writer after AdmitLaunch. Accept only the exact running successor
// that admission could have produced for this owner and child. A named
// successor must still be awaiting confirmation of this same resume.
func (r bindingRows) matchesRacingAdmission(current *core.Binding, captured core.Binding,
	owner, child core.ProcessIncarnation, driver core.DriverName, session string, observedAt uint64,
) (bool, error) {
	prior := captured.Session
	if current == nil || prior.LaunchOwner != nil && *prior.LaunchOwner == owner ||
		prior.Runtime != nil && *prior.Runtime == child {
		return false, nil
	}
	next := captured
	next.Session = core.BindingSessionState{RuntimeState: "running", Runtime: &child, LaunchOwner: &owner, LastTransition: new("started")}
	resuming := current.Session.ProviderSessionID != nil
	if resuming {
		next.Session.LastTransition = new("resumed")
		next.Session.ProviderSessionID = &session
	}
	if !matchBinding(current, &next, false) {
		return false, nil
	}
	admitted := "admitted"
	if driver == piDriver {
		admitted = "intent" // keepPiLateIntent leaves it for this start to settle.
	}
	launch, err := r.findLaunchIntent(ports.LaunchIntent{Expected: captured, Owner: owner})
	if err != nil || launch == nil || launch.driver != driver || launch.status != admitted ||
		observedAt < launch.starts || observedAt >= launch.expires {
		return false, err
	}
	digest, err := launchPreferencesFingerprint(r.records, captured.ID)
	if err != nil || digest != launch.digest {
		return false, err
	}
	if resuming {
		return r.hasPendingResumeAt(captured.IdentityID, *launch)
	}
	return true, nil
}

// Native SessionPreferences::launched clears the previous driver's channel
// when the remembered driver takes over. The original intent authorized this
// exact preference write, so pin its successor before admitting the runtime.
func (r bindingRows) reselectResumeDriver(intent ports.LaunchIntent, original string) (string, error) {
	id, driver := intent.Expected.IdentityID, intent.Driver
	preferred, err := r.ReadPreferredDriver(id)
	if err != nil || preferred != nil && *preferred == driver {
		return original, err
	}
	expected := intent.Resume
	fence, err := r.projectResumeAdmissionFence(*expected)
	if err != nil {
		return "", err
	}
	if expected.AdmissionFence == nil || *expected.AdmissionFence != fence {
		return "", resumeDrift()
	}
	changed, err := affectedOne(r.exec(`UPDATE identity_session_preferences SET preferred_harness=?1, channel=NULL
		WHERE identity_id=?2 AND remembered_harness=?1 AND preferred_harness IS NOT ?1`, driver, id))
	if err := requiredMutation(changed, err, "remembered driver changed during resume admission"); err != nil {
		return "", err
	}
	return launchPreferencesFingerprint(r.records, intent.Expected.ID)
}

func validLaunchChannel(admission ports.LaunchAdmission) bool {
	// Stopped holds no lease: a channel proves its lease only from a running
	// foreground, so the CLI keeps channel launches on the live loop.
	if admission.Observed > ports.LaunchStopped || admission.Observed == ports.LaunchStopped &&
		(admission.Intent.Driver == agyDriver || admission.Intent.Driver == piDriver || admission.LeaseSession != "") {
		return false
	}
	lease := admission.LeaseSession
	if admission.Intent.Driver == agyDriver {
		if resume := admission.Intent.Resume; resume != nil {
			return lease == "" && admission.Observed == ports.LaunchLive && (resume.Channel == nil || !*resume.Channel) &&
				(admission.Channel == nil || !*admission.Channel && resume.Channel != nil)
		}
		return lease == "" && admission.Channel != nil && !*admission.Channel
	}
	if admission.Intent.Driver == piDriver {
		// A Pi channel enrolls through its extension; it never holds a lease
		// session. A fresh Pi child may have exited before admission.
		return lease == "" && (admission.Observed == ports.LaunchLive ||
			admission.Observed == ports.LaunchExited && admission.Intent.Resume == nil)
	}
	if admission.Observed == ports.LaunchExited {
		driver := admission.Intent.Driver
		if admission.Intent.Resume != nil || driver != core.DriverClaude && driver != core.DriverCodex {
			return false
		}
		if lease == "" && admission.Channel != nil && !*admission.Channel {
			return true
		}
		// A fresh Codex lease, with the channel it enrolled
		// (remember_channel.then(enrolled), run.rs:918): keyed on the thread it
		// proved, or, when its proof failed, without a lease session but with
		// that enrolled channel (run.rs:900-918 still admits it).
		if driver != core.DriverCodex {
			return false
		}
		if lease == "" {
			return admission.Channel != nil && *admission.Channel
		}
		return (admission.Channel == nil || *admission.Channel) &&
			core.ValidUUID(lease) && lease != "00000000-0000-0000-0000-000000000000"
	}
	if resume := admission.Intent.Resume; resume != nil && resume.PendingAtMs != nil && resume.Channel != nil {
		// Native run.rs remember_channel: an explicit flag records exactly the
		// policy this resume prepared; a flagless resume records nothing.
		if admission.Channel != nil && *admission.Channel != *resume.Channel {
			return false
		}
		// A Codex channel proves its lease on the exact resumed thread.
		if admission.Intent.Driver == core.DriverCodex &&
			(*resume.Channel != (lease != "") || lease != "" && lease != resume.ProviderSession) {
			return false
		}
	}
	if lease == "" && admission.Channel == nil {
		return true
	}
	if admission.Intent.Driver == core.DriverClaude {
		return lease == ""
	}
	// A fresh, live Codex lease whose proof failed is still admitted with
	// the channel it enrolled and no lease session (run.rs:900-918). A resume
	// proves its lease on the exact resumed thread above; a stopped child
	// holds no channel (the CLI keeps channel launches off that admission).
	return admission.Intent.Driver == core.DriverCodex &&
		(lease == "" || core.ValidUUID(lease) && lease != "00000000-0000-0000-0000-000000000000") &&
		(admission.Channel == nil || !*admission.Channel || lease != "" ||
			admission.Intent.Resume == nil && admission.Observed == ports.LaunchLive)
}

// Like native SessionPreferences::launched and set_launch_preferences, select
// the driver under the original intent fence and advance that fence only for
// this admission's own preference write. A lease can never create a resume row.
func (r bindingRows) selectLaunchChannel(binding core.Binding, intent ports.LaunchIntent, channel bool) (string, error) {
	id := binding.IdentityID
	if err := r.selectRememberedDriver(id, intent.Driver, &channel); err != nil {
		return "", err
	}
	// Native advance_preferences: one fingerprint, fresh or resume.
	return launchPreferencesFingerprint(r.records, binding.ID)
}

// launchedChannel is the channel native SessionPreferences::launched
// (binding/session.rs:208-232) leaves when driver is launched: the current
// channel only while driver stays preferred, and a retained record's own
// channel when that record is promoted to remembered.
func (r bindingRows) launchedChannel(id core.IdentityID, driver core.DriverName) (*bool, error) {
	var preferred, remembered sql.NullString
	var current *bool
	err := r.one(`SELECT preferred_harness, remembered_harness, channel FROM identity_session_preferences
		WHERE identity_id = ?`, id).Scan(&preferred, &remembered, &current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var channel *bool
	if preferred.Valid && preferred.String == string(driver) {
		channel = current
	}
	if !remembered.Valid || remembered.String != string(driver) {
		var retained *bool
		err := r.one(`SELECT channel FROM identity_resume_records WHERE identity_id = ? AND harness = ?`, id, driver).
			Scan(&retained)
		if err == nil {
			channel = retained
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return channel, nil
}

func (r bindingRows) selectRememberedDriver(id core.IdentityID, driver core.DriverName, channel *bool) error {
	if err := r.retainOtherLaunchDriver(id, driver); err != nil {
		return err
	}
	if _, err := r.exec(`INSERT INTO identity_session_preferences
		(identity_id, preferred_harness, channel, remembered_harness, runtime_mode, provider_session_id,
		 driver_state, driver_state_version, stale_at_ms, resume_pending_at_ms)
		SELECT ?1, ?2, ?3, retained.harness, retained.runtime_mode, retained.provider_session_id,
		       retained.driver_state, retained.driver_state_version, retained.stale_at_ms, retained.resume_pending_at_ms
		FROM identities LEFT JOIN identity_resume_records retained ON retained.identity_id=?1 AND retained.harness=?2
		WHERE identities.id=?1
		ON CONFLICT(identity_id) DO UPDATE SET preferred_harness = excluded.preferred_harness,
			channel = excluded.channel,
			remembered_harness = CASE WHEN remembered_harness = ?2 THEN remembered_harness ELSE excluded.remembered_harness END,
			runtime_mode = CASE WHEN remembered_harness = ?2 THEN runtime_mode ELSE excluded.runtime_mode END,
			provider_session_id = CASE WHEN remembered_harness = ?2 THEN provider_session_id ELSE excluded.provider_session_id END,
			driver_state = CASE WHEN remembered_harness = ?2 THEN driver_state ELSE excluded.driver_state END,
			driver_state_version = CASE WHEN remembered_harness = ?2 THEN driver_state_version ELSE excluded.driver_state_version END,
			stale_at_ms = CASE WHEN remembered_harness = ?2 THEN stale_at_ms ELSE excluded.stale_at_ms END,
			resume_pending_at_ms = CASE WHEN remembered_harness = ?2 THEN resume_pending_at_ms ELSE excluded.resume_pending_at_ms END`,
		id, driver, channel); err != nil {
		return err
	}
	_, err := r.exec("DELETE FROM identity_resume_records WHERE identity_id=? AND harness=?", id, driver)
	return err
}

func (r bindingRows) keepLateLaunchIntent(admission ports.LaunchAdmission, binding core.Binding, channel *bool) error {
	if err := r.selectRememberedDriver(binding.IdentityID, admission.Intent.Driver, channel); err != nil {
		return err
	}
	digest, err := launchPreferencesFingerprint(r.records, binding.ID)
	if err != nil {
		return err
	}
	owner := admission.Intent.Owner
	ok, err := affectedOne(r.exec(`UPDATE launch_observations SET preferences_fingerprint=?
		WHERE binding_id=? AND owner_pid=? AND owner_start=? AND status='intent'`, digest, binding.ID, owner.PID, owner.StartIdentity))
	return requiredMutation(ok, err, "provider intent changed during foreground preference selection")
}

func (r bindingRows) settleProviderLaunchIntent(binding core.BindingID, owner core.ProcessIncarnation, status string, step, reason *string) (bool, error) {
	return affectedOne(r.exec(`UPDATE launch_observations SET status=?,step=?,reason=?,detail=NULL,
		provider_pid=NULL,provider_start=NULL,provider_session=NULL,runtime_mode=NULL,provider_transition=NULL,
		observed_at_ms=NULL,driver_state=NULL,driver_state_version=NULL
		WHERE binding_id=? AND owner_pid=? AND owner_start=?`, status, step, reason, binding, owner.PID, owner.StartIdentity))
}

func matchesPendingLaunch(stored storedLaunchIntent, runtime core.ProcessIncarnation) bool {
	if stored.driver == agyDriver {
		return matchesAgyPending(stored, runtime)
	}
	if stored.mode == nil || (stored.driver != core.DriverClaude || *stored.mode == "") &&
		(stored.driver != core.DriverCodex || *stored.mode != string(core.ResumeRuntimeEmbedded)) {
		return false
	}
	return stored.runtimePID != nil && *stored.runtimePID == runtime.PID &&
		stored.runtimeKey != nil && *stored.runtimeKey == runtime.StartIdentity &&
		stored.session != nil && validStart(*stored.session) &&
		stored.observedAt != nil && *stored.observedAt >= stored.starts && *stored.observedAt < stored.expires &&
		stored.transition != nil && (*stored.transition == core.LaunchTransitionStarted ||
		*stored.transition == core.LaunchTransitionResumed ||
		stored.driver == core.DriverCodex && codexLifecycleKind(core.CodexHookKind(*stored.transition)))
}

// Remember the admitted session while retaining a previous driver independently.
func (r bindingRows) rememberLaunch(identity core.IdentityID, driver core.DriverName, stored storedLaunchIntent) error {
	if stored.session == nil || stored.mode == nil {
		return errors.New("pending launch is missing its session")
	}
	return r.rememberDriverSession(identity, driver, *stored.mode, *stored.session, stored.driverState, stored.version)
}

func (r bindingRows) rememberDriverSession(identity core.IdentityID, driver core.DriverName, mode, session string, document *string, version *uint16) error {
	if err := r.retainOtherLaunchDriver(identity, driver); err != nil {
		return err
	}
	if _, err := r.exec("DELETE FROM identity_resume_records WHERE identity_id = ? AND harness = ?", identity, driver); err != nil {
		return err
	}
	_, err := r.exec(`INSERT INTO identity_session_preferences (identity_id, preferred_harness, remembered_harness,
		runtime_mode, provider_session_id, driver_state, driver_state_version)
		VALUES (?1, ?2, ?2, ?3, ?4, ?5, ?6)
		ON CONFLICT(identity_id) DO UPDATE SET
			channel = CASE WHEN preferred_harness = excluded.preferred_harness
				AND (remembered_harness IS NULL OR remembered_harness = excluded.remembered_harness) THEN channel END,
			preferred_harness = excluded.preferred_harness, remembered_harness = excluded.remembered_harness,
			runtime_mode = excluded.runtime_mode, provider_session_id = excluded.provider_session_id,
			driver_state = excluded.driver_state, driver_state_version = excluded.driver_state_version,
			stale_at_ms = NULL, resume_pending_at_ms = NULL`, identity, driver, mode, session, document, version)
	return err
}

func (r bindingRows) retainOtherLaunchDriver(identity core.IdentityID, driver core.DriverName) error {
	_, err := r.exec(`INSERT INTO identity_resume_records (identity_id, harness, runtime_mode, provider_session_id,
		driver_state, driver_state_version, stale_at_ms, resume_pending_at_ms, channel)
		SELECT identity_id, remembered_harness, runtime_mode, provider_session_id, driver_state, driver_state_version,
			stale_at_ms, resume_pending_at_ms, CASE WHEN preferred_harness = remembered_harness THEN channel END
		FROM identity_session_preferences WHERE identity_id = ?1 AND remembered_harness IS NOT NULL AND remembered_harness <> ?2
		ON CONFLICT (identity_id, harness) DO UPDATE SET runtime_mode = excluded.runtime_mode,
			provider_session_id = excluded.provider_session_id, driver_state = excluded.driver_state,
			driver_state_version = excluded.driver_state_version, stale_at_ms = excluded.stale_at_ms,
			resume_pending_at_ms = excluded.resume_pending_at_ms, channel = excluded.channel`, identity, driver)
	return err
}

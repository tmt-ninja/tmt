package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func emptyPiLaunchBinding(binding core.Binding) bool {
	return binding.Session.Runtime == nil && binding.Session.LaunchOwner == nil && binding.Session.PlainProgram == nil
}

// The caller has proved exact principal ancestry before supplying Owner.
func (r bindingRows) exactPiHookIntent(event ports.PiHookObservation) (*storedLaunchIntent, error) {
	intent, err := r.findLaunchIntent(ports.LaunchIntent{Expected: event.Expected, Owner: *event.Owner})
	if err != nil || intent == nil || intent.driver != piDriver ||
		event.ObservedAtMs < intent.starts || event.ObservedAtMs >= intent.expires ||
		event.PreferencesFingerprint != intent.digest {
		return nil, err
	}
	digest, err := launchPreferencesFingerprint(r.records, event.Expected.ID)
	if err != nil || digest != intent.digest {
		return nil, err
	}
	return intent, nil
}

func (r bindingRows) stagePiHook(event ports.PiHookObservation) (bool, error) {
	if event.Runtime.PID == event.Expected.PanePID || event.Runtime.PID == event.Owner.PID {
		return false, nil
	}
	intent, err := r.exactPiHookIntent(event)
	if err != nil || intent == nil {
		return false, err
	}
	if intent.status == "pending" {
		return r.repeatPiPending(event, *intent)
	}
	if intent.status != "intent" || event.Kind == core.PiHookEnded {
		return false, nil
	}
	prefs, err := r.piStartupPreferences(event.Expected.IdentityID)
	if err != nil {
		return false, err
	}
	var previous *decodedDriverState
	if prefs.remembered != nil && *prefs.remembered == piDriver {
		previous = prefs.state
	}
	state, err := piStartDocument(event, previous, true)
	if err != nil {
		return false, err
	}
	return affectedOne(r.exec(`UPDATE launch_observations SET status='pending',provider_pid=?,provider_start=?,
		provider_session=?,runtime_mode='default',observed_at_ms=?,provider_transition=?,driver_state=?,driver_state_version=?,
		step='storage',reason='not_admitted',detail=NULL WHERE binding_id=? AND owner_pid=? AND owner_start=?`,
		event.Runtime.PID, event.Runtime.StartIdentity, event.Session, event.ObservedAtMs, event.Kind,
		state.JSON, state.Version, event.Expected.ID, event.Owner.PID, event.Owner.StartIdentity))
}

func (r bindingRows) repeatPiPending(event ports.PiHookObservation, intent storedLaunchIntent) (bool, error) {
	exact := matchesPiPending(intent, event.Runtime) && *intent.session == event.Session
	if event.Kind == core.PiHookEnded {
		if !exact {
			return false, nil
		}
		if *intent.transition == launchTransitionEnded {
			return true, nil
		}
		return affectedOne(r.exec(`UPDATE launch_observations SET provider_transition='ended',step='storage',
			reason='launch_ended',detail=NULL WHERE binding_id=? AND owner_pid=? AND owner_start=?`,
			event.Expected.ID, event.Owner.PID, event.Owner.StartIdentity))
	}
	if exact && string(*intent.transition) == string(event.Kind) {
		return true, nil
	}
	changed, err := r.settleProviderLaunchIntent(event.Expected.ID, *event.Owner, "settled", new("storage"), new("conflict"))
	return false, requiredMutation(changed, err, "Pi intent changed during conflicting startup")
}

func matchesPiPending(intent storedLaunchIntent, runtime core.ProcessIncarnation) bool {
	return intent.mode != nil && *intent.mode == "default" && intent.runtimePID != nil &&
		*intent.runtimePID == runtime.PID && intent.runtimeKey != nil && *intent.runtimeKey == runtime.StartIdentity &&
		intent.transition != nil && core.PiHookKind(*intent.transition).Valid() &&
		intent.session != nil && validStart(*intent.session) && intent.observedAt != nil &&
		*intent.observedAt >= intent.starts && *intent.observedAt < intent.expires
}

// Native admission learns pending Pi only when the exact live foreground is
// proved. Without a pending start, leave the intent usable for late startup.
func (r bindingRows) admitPlainPi(admission ports.LaunchAdmission, binding core.Binding, stored storedLaunchIntent) (*core.Binding, error) {
	runtime, owner := admission.Runtime, admission.Intent.Owner
	// Native run_command/admission.rs admit_foreground: an exact resume keys
	// the remembered provider session (admitted_key) and records Resumed
	// (admit_launched) on the binding the earlier run left behind.
	resume := admission.Intent.Resume
	resuming := resume != nil && resume.PendingAtMs != nil
	if resuming {
		// A stale running key passed the CLI's can_admit gate before launch.
		if resume.Driver != piDriver {
			return nil, nil
		}
		if stored.session != nil && *stored.session != resume.ProviderSession {
			return nil, resumeDrift()
		}
	} else if !emptyPiLaunchBinding(binding) {
		return nil, nil
	}
	if runtime.PID == owner.PID || runtime.PID == binding.PanePID {
		return nil, nil
	}
	if stored.status == "pending" && (!matchesPiPending(stored, runtime) || *stored.observedAt > admission.ObservedAtMs) {
		ok, err := r.settleProviderLaunchIntent(binding.ID, owner, "settled", new("storage"), new("conflict"))
		return nil, requiredMutation(ok, err, "Pi intent changed during foreground conflict")
	}
	if admission.Observed == ports.LaunchExited {
		return r.recordPiExit(admission, binding)
	}
	state, transition := "running", core.PiHookStarted
	session := stored.session
	if resuming {
		transition, session = core.PiHookResumed, &resume.ProviderSession
	}
	if stored.status == "pending" && *stored.transition == launchTransitionEnded {
		state, transition = "unknown", core.PiHookEnded
	}
	ok, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state=?,last_transition=?,runtime_pid=?,
		runtime_start_identity=?,observed_provider_session_id=?,launch_owner_pid=?,launch_owner_start_identity=?,
		runtime_start_refusal=NULL,plain_program=NULL,start_text_owed=? WHERE id=?`, state, transition, runtime.PID,
		runtime.StartIdentity, session, owner.PID, owner.StartIdentity, stored.owedStartText(), binding.ID))
	if err := requiredMutation(ok, err, "binding changed during Pi foreground admission"); err != nil {
		return nil, err
	}
	if err := r.closeBindingCapture(binding.ID, admission.ObservedAtMs); err != nil {
		return nil, err
	}
	if state != "running" {
		if err := endDigestContinuation(r.records, binding.IdentityID, admission.ObservedAtMs); err != nil {
			return nil, err
		}
	}
	if stored.session != nil {
		if err := r.admitPiPending(admission, binding, stored); err != nil {
			return nil, err
		}
	} else if err := r.keepPiLateIntent(admission, binding); err != nil {
		return nil, err
	}
	// run.rs:900-912: the admitted session takes this launch's preset.
	if session != nil {
		if err := r.associateCurrentLaunch(binding.IdentityID, session); err != nil {
			return nil, err
		}
	}
	return r.FindByIdentity(binding.IdentityID)
}

// recordPiExit is admit_foreground for a fresh Pi child that exited before
// admission (admission.rs:168-174): Pi's default lifecycle client_exit is
// record_launched_exit (runtime/lifecycle.rs:695-703, binding/session.rs:
// 363-387), which keys the child without a session, keeps the owner and the
// start refusal, and ends it. Staged learning is dropped (:168), the
// unlearned observation settles as LaunchEnded (:279-293), the driver is
// remembered (:246-247) and an explicit channel choice recorded (:294-298).
// No preset is associated: the key has no session.
func (r bindingRows) recordPiExit(admission ports.LaunchAdmission, binding core.Binding) (*core.Binding, error) {
	runtime, owner := admission.Runtime, admission.Intent.Owner
	ok, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='ended',last_transition='ended',runtime_pid=?,
		runtime_start_identity=?,observed_provider_session_id=NULL,launch_owner_pid=?,launch_owner_start_identity=?,
		plain_program=NULL,start_text_owed=NULL WHERE id=?`, runtime.PID, runtime.StartIdentity, owner.PID, owner.StartIdentity, binding.ID))
	if err := requiredMutation(ok, err, "binding changed during Pi exit admission"); err != nil {
		return nil, err
	}
	if err := r.closeBindingCapture(binding.ID, admission.ObservedAtMs); err != nil {
		return nil, err
	}
	if err := endDigestContinuation(r.records, binding.IdentityID, admission.ObservedAtMs); err != nil {
		return nil, err
	}
	ok, err = r.settleProviderLaunchIntent(binding.ID, owner, "settled", new("storage"), new("launch_ended"))
	if err := requiredMutation(ok, err, "Pi intent changed during exit admission"); err != nil {
		return nil, err
	}
	channel, err := r.launchedChannel(binding.IdentityID, piDriver)
	if err != nil {
		return nil, err
	}
	if admission.Channel != nil {
		channel = admission.Channel
	}
	if err := r.selectRememberedDriver(binding.IdentityID, piDriver, channel); err != nil {
		return nil, err
	}
	return r.FindByIdentity(binding.IdentityID)
}

func (r bindingRows) admitPiPending(admission ports.LaunchAdmission, binding core.Binding, stored storedLaunchIntent) error {
	prefs, err := r.piStartupPreferences(binding.IdentityID)
	if err != nil {
		return err
	}
	channel := prefs.channel
	if admission.Channel != nil {
		channel = admission.Channel
	}
	var state *core.ResumeDriverState
	if stored.driverState != nil && stored.version != nil {
		state = &core.ResumeDriverState{Version: *stored.version, JSON: *stored.driverState}
	}
	if err := r.writePiSession(binding.IdentityID, *stored.session, state, channel); err != nil {
		return err
	}
	ok, err := r.settleProviderLaunchIntent(binding.ID, admission.Intent.Owner, "admitted", nil, nil)
	return requiredMutation(ok, err, "Pi pending intent changed during foreground admission")
}

func (r bindingRows) keepPiLateIntent(admission ports.LaunchAdmission, binding core.Binding) error {
	prefs, err := r.piStartupPreferences(binding.IdentityID)
	if err != nil {
		return err
	}
	channel := prefs.channel
	if admission.Channel != nil {
		channel = admission.Channel
	}
	return r.keepLateLaunchIntent(admission, binding, channel)
}

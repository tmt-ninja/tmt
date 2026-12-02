package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native session_learning::defer stages only the proved owned child. Native
// Agy has no initial readiness signal, so the document contains no Idle claim.
func (r bindingRows) observeManagedAgyStartup(event ports.AgyStartupObservation, digest string) (bool, error) {
	binding, owner := event.Target.Binding, *event.Owner
	if !safeTime(owner.PID) || !validStart(owner.StartIdentity) || owner.PID == event.Runtime.PID {
		return false, nil
	}
	session := binding.Session
	foreground := session.RuntimeState == "running" && session.LaunchOwner != nil && *session.LaunchOwner == owner &&
		session.Runtime != nil && *session.Runtime == event.Runtime && session.PlainProgram == nil
	named := foreground && session.ProviderSessionID != nil
	if named && (event.FirstPreInvocation || *session.ProviderSessionID != event.Session) {
		return false, nil
	}
	intent, err := r.findLaunchIntent(ports.LaunchIntent{Expected: binding, Owner: owner})
	// Native defers only before foreground admission. The live, exact
	// owner and named child are already admitted, even if the old row
	// expired, its preferences advanced, or the row was pruned.
	if err != nil || !named && (intent == nil || intent.driver != agyDriver || intent.digest != digest ||
		event.ObservedAtMs < intent.starts || event.ObservedAtMs >= intent.expires) {
		return false, err
	}
	early := session.RuntimeState != "running" && (session.Runtime == nil || *session.Runtime != event.Runtime)
	if early && event.FirstPreInvocation {
		return false, nil
	}
	if early && intent.status == "pending" {
		if matchesAgyPending(*intent, event.Runtime) && *intent.session == event.Session {
			return true, nil
		}
		ok, err := r.settleProviderLaunchIntent(binding.ID, owner, "settled", new("storage"), new("conflict"))
		return false, requiredMutation(ok, err, "Antigravity intent changed during startup conflict")
	}
	if !named && (intent.status != "intent" || !early && (!foreground || session.ProviderSessionID != nil ||
		session.LastTransition == nil || *session.LastTransition != string(core.LaunchTransitionStarted))) {
		return false, nil
	}
	prefs, err := r.readResumeSelection(core.Identity{ID: binding.IdentityID})
	if err != nil {
		return false, err
	}
	var previous *decodedDriverState
	var selection *core.ResumeSnapshot
	if prior := prefs.Selected; prior != nil && prior.Driver == agyDriver {
		previous = readDriverState(prior.State)
	} else if named {
		// Native refused_start bypasses driver mismatch for this exact
		// owner and key when Agy is already the preferred driver.
		preferredAgy := prefs.PreferredDriver != nil && *prefs.PreferredDriver == agyDriver
		if !preferredAgy && (prior != nil || prefs.PreferredDriver != nil) {
			return false, nil
		}
		selection, err = r.readResumeDriverChoice(prefs.Identity, agyDriver)
		if err != nil {
			return false, err
		}
		if selection.Selected != nil {
			previous = readDriverState(selection.Selected.State)
		}
	}
	state, version, err := agyStartDocument(event, previous, true)
	if err != nil {
		return false, err
	}
	if early {
		return affectedOne(r.exec(`UPDATE launch_observations SET status='pending',provider_pid=?,provider_start=?,
			provider_session=?,runtime_mode='default',observed_at_ms=?,provider_transition='started',
			driver_state=?,driver_state_version=?,step='storage',reason='not_admitted',detail=NULL
			WHERE binding_id=? AND owner_pid=? AND owner_start=?`, event.Runtime.PID,
			event.Runtime.StartIdentity, event.Session, event.ObservedAtMs, state, version, binding.ID, owner.PID, owner.StartIdentity))
	}
	transition := core.LaunchTransitionStarted
	if event.FirstPreInvocation {
		transition = core.LaunchTransitionResumed
	}
	ok, err := affectedOne(r.exec(`UPDATE bindings SET observed_provider_session_id=?,last_transition=?,
		runtime_start_refusal=NULL WHERE id=?`, event.Session, transition, binding.ID))
	if err := requiredMutation(ok, err, "Antigravity foreground changed during session learning"); err != nil {
		return false, err
	}
	if !named {
		if err := r.closeBindingCapture(binding.ID, event.ObservedAtMs); err != nil {
			return false, err
		}
	}
	if selection != nil {
		if err := r.selectRememberedDriver(binding.IdentityID, agyDriver, selection.PreferredChannel); err != nil {
			return false, err
		}
	}
	if err := r.rememberDriverSession(binding.IdentityID, agyDriver, "default", event.Session, state, version); err != nil {
		return false, err
	}
	if err := r.AssociateLaunchPreset(binding.IdentityID, binding.ID, owner, nil); err != nil {
		return false, err
	}
	if intent == nil {
		return true, nil
	}
	settled, err := r.settleProviderLaunchIntent(binding.ID, owner, "admitted", nil, nil)
	return settled, requiredMutation(settled, err, "Antigravity intent changed during session learning")
}

// ContinueAgySession mirrors native continue_awaiting_session. The callback
// proves the endpoint and both live processes before entering this writer.
func (r bindingRows) ContinueAgySession(event ports.AgySessionContinuation) (bool, error) {
	expected := &event.Target.Binding
	state := expected.Session
	if (expected.Server.Host != "tmux" && expected.Server.Host != "pty") || state.RuntimeState != "unknown" || state.LastTransition == nil ||
		state.Runtime == nil || *state.Runtime != event.Runtime || state.LaunchOwner == nil || *state.LaunchOwner != event.Owner ||
		event.Runtime.PID == expected.PanePID || event.Runtime.PID == event.Owner.PID ||
		!safeTime(event.Owner.PID) || !validStart(event.Owner.StartIdentity) ||
		!safeTime(event.Runtime.PID) || !validStart(event.Runtime.StartIdentity) ||
		!validStart(event.Session) || !safeTime(event.ObservedAtMs) {
		return false, nil
	}
	switch *state.LastTransition {
	case "cleared", "resumed", "ended":
	default:
		return false, nil
	}

	current, err := r.FindByIdentity(expected.IdentityID)
	if err != nil || !matchBinding(current, expected, false) {
		return false, err
	}
	fingerprint, err := launchPreferencesFingerprint(r.records, expected.ID)
	if err != nil || fingerprint != event.Target.PreferencesFingerprint {
		return false, err
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='running',observed_provider_session_id=?,
		plain_program=NULL,runtime_start_refusal=NULL WHERE id=?`, event.Session, expected.ID))
	if err := requiredMutation(changed, err, "Antigravity continuation binding changed"); err != nil {
		return false, err
	}
	if state.ProviderSessionID == nil || *state.ProviderSessionID != event.Session {
		if state.ProviderSessionID != nil {
			if err := endDigestContinuation(r.records, expected.IdentityID, event.ObservedAtMs); err != nil {
				return false, err
			}
		}
		if err := r.closeBindingCapture(expected.ID, event.ObservedAtMs); err != nil {
			return false, err
		}
	}
	// Native remember does not select a preferred driver or promote its
	// retained row. Only current same-driver state carries forward.
	if err := r.retainOtherLaunchDriver(expected.IdentityID, agyDriver); err != nil {
		return false, err
	}
	if _, err := r.exec("DELETE FROM identity_resume_records WHERE identity_id=? AND harness='agy'", expected.IdentityID); err != nil {
		return false, err
	}
	_, err = r.exec(`INSERT INTO identity_session_preferences(identity_id,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?,'agy','default',?)
		ON CONFLICT(identity_id) DO UPDATE SET
			channel=CASE WHEN remembered_harness IS NULL OR remembered_harness='agy' THEN channel END,
			driver_state=CASE WHEN remembered_harness='agy' THEN driver_state END,
			driver_state_version=CASE WHEN remembered_harness='agy' THEN driver_state_version END,
			remembered_harness='agy',runtime_mode='default',provider_session_id=excluded.provider_session_id,
			stale_at_ms=NULL,resume_pending_at_ms=NULL`, expected.IdentityID, event.Session)
	return err == nil, err
}

func matchesAgyPending(intent storedLaunchIntent, child core.ProcessIncarnation) bool {
	return intent.mode != nil && *intent.mode == "default" &&
		intent.runtimePID != nil && *intent.runtimePID == child.PID &&
		intent.runtimeKey != nil && *intent.runtimeKey == child.StartIdentity &&
		intent.session != nil && validStart(*intent.session) &&
		intent.transition != nil && *intent.transition == core.LaunchTransitionStarted &&
		intent.observedAt != nil && *intent.observedAt >= intent.starts && *intent.observedAt < intent.expires
}

// Native admit_foreground keeps an intent live when the running child has
// not reported a session yet. An already reaped launch cannot learn pending data.
func (r bindingRows) admitPlainAgy(admission ports.LaunchAdmission, binding core.Binding, stored storedLaunchIntent) (*core.Binding, error) {
	intent := admission.Intent
	child, owner := admission.Runtime, intent.Owner
	if child.PID == owner.PID || child.PID == binding.PanePID {
		return nil, nil
	}
	pending, resume := stored.status == "pending", intent.Resume
	if pending && (!matchesAgyPending(stored, child) || *stored.observedAt > admission.ObservedAtMs ||
		resume != nil && *stored.session != resume.ProviderSession) {
		ok, err := r.settleProviderLaunchIntent(binding.ID, owner, "settled", new("storage"), new("conflict"))
		return nil, requiredMutation(ok, err, "Antigravity intent changed during foreground conflict")
	}
	state, transition, session := "running", "started", stored.session
	if resume != nil {
		transition, session = "resumed", &resume.ProviderSession
	}
	if admission.AlreadyExited {
		state, transition, session = "ended", "ended", nil
	}
	ok, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state=?,last_transition=?,runtime_pid=?,
		runtime_start_identity=?,observed_provider_session_id=?,launch_owner_pid=?,launch_owner_start_identity=?,
		runtime_start_refusal=CASE WHEN ? THEN runtime_start_refusal END,plain_program=NULL WHERE id=?`,
		state, transition, child.PID, child.StartIdentity, session, owner.PID, owner.StartIdentity, admission.AlreadyExited, binding.ID))
	if err := requiredMutation(ok, err, "Antigravity binding changed during foreground admission"); err != nil {
		return nil, err
	}
	if binding.Session.Runtime != nil || admission.AlreadyExited {
		if err := endDigestContinuation(r.records, binding.IdentityID, admission.ObservedAtMs); err != nil {
			return nil, err
		}
	}
	if !admission.AlreadyExited {
		if err := r.closeBindingCapture(binding.ID, admission.ObservedAtMs); err != nil {
			return nil, err
		}
	}
	switch {
	case resume != nil:
		if err := r.admitAgyResume(admission, binding, stored, pending); err != nil {
			return nil, err
		}
	case admission.AlreadyExited:
		if err := r.selectRememberedDriver(binding.IdentityID, agyDriver, admission.Channel); err != nil {
			return nil, err
		}
		ok, err := r.settleProviderLaunchIntent(binding.ID, owner, "settled", new("storage"), new("launch_ended"))
		if err := requiredMutation(ok, err, "Antigravity intent changed during reaped admission"); err != nil {
			return nil, err
		}
	case session != nil:
		if err := r.rememberLaunch(binding.IdentityID, agyDriver, stored); err != nil {
			return nil, err
		}
		if err := r.selectRememberedDriver(binding.IdentityID, agyDriver, admission.Channel); err != nil {
			return nil, err
		}
		ok, err := r.settleProviderLaunchIntent(binding.ID, owner, "admitted", nil, nil)
		if err := requiredMutation(ok, err, "Antigravity intent changed during foreground learning"); err != nil {
			return nil, err
		}
	default:
		if err := r.keepLateLaunchIntent(admission, binding, admission.Channel); err != nil {
			return nil, err
		}
	}
	return r.FindByIdentity(binding.IdentityID)
}

// Native admit_foreground admits the retained resumed key before SessionStart
// confirms it. Only a pending startup observation can clear pending here.
func (r bindingRows) admitAgyResume(admission ports.LaunchAdmission, binding core.Binding, stored storedLaunchIntent, pending bool) error {
	intent := admission.Intent
	if pending {
		if err := r.rememberLaunch(binding.IdentityID, agyDriver, stored); err != nil {
			return err
		}
		// Native admission.rs records an explicit channel choice after
		// learning staged startup, without advancing the settled hash.
		if admission.Channel != nil {
			if err := r.selectRememberedDriver(binding.IdentityID, agyDriver, admission.Channel); err != nil {
				return err
			}
		}
	} else {
		var digest string
		var err error
		if admission.Channel != nil {
			digest, err = r.selectLaunchChannel(binding, intent, *admission.Channel)
		} else {
			digest, err = r.reselectResumeDriver(intent, stored.digest)
		}
		if err != nil {
			return err
		}
		if digest != stored.digest {
			ok, err := affectedOne(r.exec(`UPDATE launch_observations SET preferences_fingerprint=?
				WHERE binding_id=? AND owner_pid=? AND owner_start=? AND preferences_fingerprint=?`,
				digest, binding.ID, intent.Owner.PID, intent.Owner.StartIdentity, stored.digest))
			if err := requiredMutation(ok, err, "Antigravity resume preferences changed during admission"); err != nil {
				return err
			}
		}
	}
	ok, err := r.settleProviderLaunchIntent(binding.ID, intent.Owner, "admitted", nil, nil)
	if err := requiredMutation(ok, err, "Antigravity resume intent changed during foreground admission"); err != nil {
		return err
	}
	return r.AssociateLaunchPreset(binding.IdentityID, binding.ID, intent.Owner, &intent.Resume.ProviderSession)
}

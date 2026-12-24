package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"reflect"
)

// AdmitPlainLaunch is native admission.rs admit_foreground without a driver
// claim. Native creates no launch observation for such a launch, so the
// session as read is the only fence. The transitions follow native
// BindingSessionState admit_launched, record_launched_exit (NoLifecycle's
// client_exit) and record_stopped_launch, each followed by plain_program.
func (r bindingRows) AdmitPlainLaunch(admission ports.PlainAdmission) (*core.Binding, error) {
	owner, runtime := admission.Owner, admission.Runtime
	if admission.Outcome < ports.PlainRunning || admission.Outcome > ports.PlainStopped ||
		!safeTime(admission.ObservedAtMs) || !safeTime(owner.PID) || !validStart(owner.StartIdentity) ||
		!safeTime(runtime.PID) || !validStart(runtime.StartIdentity) ||
		admission.PlainProgram != nil && *admission.PlainProgram == "" {
		return nil, nil
	}
	current, err := r.FindByIdentity(admission.Expected.IdentityID)
	if err != nil || !matchBinding(current, &admission.Expected, false) && !hookKeyedChild(current, admission.Expected, runtime) {
		return nil, err
	}
	old := current.Session
	sameChild := old.Runtime != nil && *old.Runtime == runtime
	otherOwner := old.LaunchOwner != nil && *old.LaunchOwner != owner
	// Native admitted_key (run_command/channel.rs:324-344): a key a start
	// hook already recorded on this child is kept with its provider
	// session; a new key carries none.
	var session *string
	if sameChild {
		session = old.ProviderSessionID
	}
	ended := old.RuntimeState == "ended"
	state, transition := "running", string(core.LaunchTransitionStarted)
	keepRefusal := false
	switch admission.Outcome {
	case ports.PlainRunning:
		if sameChild && (otherOwner || ended) {
			return nil, nil
		}
		// admit_launched keeps a known provider end of the same key.
		if sameChild && old.RuntimeState == "unknown" && old.LastTransition != nil && *old.LastTransition == "ended" {
			state, transition = old.RuntimeState, *old.LastTransition
		}
	case ports.PlainExited:
		if sameChild && otherOwner {
			return nil, nil
		}
		state, transition, keepRefusal = "ended", "ended", true
	case ports.PlainStopped:
		if sameChild && (ended || otherOwner) {
			return nil, nil
		}
		state, keepRefusal = "unknown", true
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state = ?, last_transition = ?,
		runtime_pid = ?, runtime_start_identity = ?, observed_provider_session_id = ?,
		launch_owner_pid = ?, launch_owner_start_identity = ?,
		runtime_start_refusal = CASE WHEN ? THEN runtime_start_refusal END, plain_program = ?,
		start_text_owed = CASE WHEN start_text_owed IS ? THEN start_text_owed END
		WHERE id = ? AND identity_id = ?`, state, transition, runtime.PID, runtime.StartIdentity, session,
		owner.PID, owner.StartIdentity, keepRefusal, admission.PlainProgram, session, current.ID, current.IdentityID))
	if err != nil || !changed {
		return nil, requiredMutation(changed, err, "binding changed during plain launch admission")
	}
	// Native set_session_state (storage/bindings/session.rs:458-473): a
	// terminal state or a replaced run ends that run's continuation; the
	// binding writer (bindings.rs:280-285) closes open captures for a
	// terminal state or a changed key. A start hook's exact key on this
	// child is the same run.
	sameKey := sameChild && sameOptionalString(old.ProviderSessionID, session)
	replaced := old.Runtime != nil && (!sameChild || old.ProviderSessionID != nil && !sameOptionalString(old.ProviderSessionID, session))
	if state != "running" || replaced {
		if err := endDigestContinuation(r.records, current.IdentityID, admission.ObservedAtMs); err != nil {
			return nil, err
		}
	}
	if state != "running" || !sameKey {
		if _, err := r.exec("UPDATE capture_batches SET closed_ms = MAX(created_ms, ?1) WHERE binding_id = ?2 AND closed_ms IS NULL",
			admission.ObservedAtMs, current.ID); err != nil {
			return nil, err
		}
	}
	return r.FindByIdentity(current.IdentityID)
}

// hookKeyedChild is native admit_foreground's claim check
// (run_command/admission.rs, channel.rs:199-204): the claimed binding
// still holds the pane, and a start hook that raced this admission keyed
// its session on this exact child.
func hookKeyedChild(current *core.Binding, expected core.Binding, child core.ProcessIncarnation) bool {
	// Only a hook's own admission: it keyed a session and holds no owner.
	if current == nil || current.Session.Runtime == nil || *current.Session.Runtime != child ||
		current.Session.ProviderSessionID == nil || current.Session.LaunchOwner != nil {
		return false
	}
	claimed, held := expected, *current
	claimed.Session, held.Session = core.BindingSessionState{}, core.BindingSessionState{}
	return reflect.DeepEqual(claimed, held)
}

package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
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
	if err != nil || !matchBinding(current, &admission.Expected, false) {
		return nil, err
	}
	old := current.Session
	sameChild := old.Runtime != nil && *old.Runtime == runtime
	otherOwner := old.LaunchOwner != nil && *old.LaunchOwner != owner
	// The new key carries no provider session, so a recorded one differs.
	otherSession := old.ProviderSessionID != nil
	ended := old.RuntimeState == "ended"
	state, transition := "running", string(core.LaunchTransitionStarted)
	keepRefusal := false
	switch admission.Outcome {
	case ports.PlainRunning:
		turnover := old.RuntimeState == "unknown" && old.LastTransition != nil && *old.LastTransition == "ended" && sameChild
		if sameChild && (otherOwner || ended || otherSession && !turnover) {
			return nil, nil
		}
		// admit_launched keeps a known provider end of the same key.
		if sameChild && !otherSession && old.RuntimeState == "unknown" && old.LastTransition != nil && *old.LastTransition == "ended" {
			state, transition = old.RuntimeState, *old.LastTransition
		}
	case ports.PlainExited:
		if sameChild && (otherOwner || otherSession) {
			return nil, nil
		}
		state, transition, keepRefusal = "ended", "ended", true
	case ports.PlainStopped:
		if sameChild && (ended || otherOwner || otherSession) {
			return nil, nil
		}
		state, keepRefusal = "unknown", true
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state = ?, last_transition = ?,
		runtime_pid = ?, runtime_start_identity = ?, observed_provider_session_id = NULL,
		launch_owner_pid = ?, launch_owner_start_identity = ?,
		runtime_start_refusal = CASE WHEN ? THEN runtime_start_refusal END, plain_program = ?
		WHERE id = ? AND identity_id = ?`, state, transition, runtime.PID, runtime.StartIdentity,
		owner.PID, owner.StartIdentity, keepRefusal, admission.PlainProgram, current.ID, current.IdentityID))
	if err != nil || !changed {
		return nil, requiredMutation(changed, err, "binding changed during plain launch admission")
	}
	// Like native set_session_state, a terminal observation or a launch
	// that replaces an earlier incarnation ends that run's continuation.
	if state != "running" || old.Runtime != nil {
		if err := endDigestContinuation(r.records, current.IdentityID, admission.ObservedAtMs); err != nil {
			return nil, err
		}
	}
	// As in AdmitLaunch, a new runtime closes the binding's open captures.
	if admission.Outcome != ports.PlainExited {
		if _, err := r.exec("UPDATE capture_batches SET closed_ms = MAX(created_ms, ?1) WHERE binding_id = ?2 AND closed_ms IS NULL",
			admission.ObservedAtMs, current.ID); err != nil {
			return nil, err
		}
	}
	return r.FindByIdentity(current.IdentityID)
}

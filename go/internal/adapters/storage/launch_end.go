package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (r bindingRows) EndLaunch(end ports.LaunchEnd) (bool, error) {
	if !safeTime(end.ObservedAtMs) || !safeTime(end.Owner.PID) || !validStart(end.Owner.StartIdentity) ||
		!safeTime(end.Runtime.PID) || !validStart(end.Runtime.StartIdentity) {
		return false, nil
	}
	current, err := r.FindByIdentity(end.Expected.IdentityID)
	if err != nil || !matchBinding(current, &end.Expected, false) {
		return false, err
	}
	session := current.Session
	if session.RuntimeState == "ended" || session.LaunchOwner == nil || *session.LaunchOwner != end.Owner ||
		session.Runtime == nil || *session.Runtime != end.Runtime {
		return false, nil
	}
	intent, err := r.findLaunchIntent(ports.LaunchIntent{Expected: *current, Owner: end.Owner})
	if err != nil {
		return false, err
	}
	if intent != nil && intent.driver == core.DriverCodex && session.PlainProgram == nil && session.ProviderSessionID != nil {
		var shared bool
		err := r.one(`SELECT EXISTS(SELECT 1 FROM identity_session_preferences WHERE identity_id=?
			AND remembered_harness=? AND runtime_mode=? AND provider_session_id=?)`,
			current.IdentityID, core.DriverCodex, core.ResumeRuntimeShared, *session.ProviderSessionID).Scan(&shared)
		if err != nil {
			return false, err
		}
		if shared {
			return r.disconnectCodexClient(*current, end, intent.status)
		}
	}
	providerEnded := session.RuntimeState == "unknown" && session.ProviderSessionID != nil &&
		session.LastTransition != nil && *session.LastTransition == string(launchTransitionEnded)
	if session.RuntimeState != "running" && !providerEnded {
		return false, nil
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state = 'ended', last_transition = 'ended', plain_program = NULL
		WHERE id = ? AND identity_id = ? AND runtime_state = ?
			AND launch_owner_pid = ? AND launch_owner_start_identity = ?
			AND runtime_pid = ? AND runtime_start_identity = ?`,
		current.ID, current.IdentityID, session.RuntimeState, end.Owner.PID, end.Owner.StartIdentity, end.Runtime.PID, end.Runtime.StartIdentity))
	if err != nil || !changed {
		return false, err
	}
	_, err = r.exec(`UPDATE capture_batches SET closed_ms = MAX(created_ms, ?)
		WHERE identity_id = ? AND binding_id = ? AND runtime_pid = ? AND runtime_start = ?
			AND session_id IS ? AND closed_ms IS NULL`,
		end.ObservedAtMs, current.IdentityID, current.ID, end.Runtime.PID, end.Runtime.StartIdentity, session.ProviderSessionID)
	if err != nil {
		return false, err
	}
	if err := endDigestContinuation(r.records, current.IdentityID, end.ObservedAtMs); err != nil {
		return false, err
	}
	// Native finish_records settles the exact managed Agy observation even
	// when the foreground never reported a provider session.
	if intent == nil || intent.driver != agyDriver || intent.status == "settled" {
		return true, nil
	}
	var step, reason *string
	if intent.status != "admitted" {
		step, reason = new("storage"), new("launch_ended")
	}
	changed, err = r.settleProviderLaunchIntent(current.ID, end.Owner, "settled", step, reason)
	return changed, requiredMutation(changed, err, "Antigravity intent changed while ending foreground")
}

// Native run_command/run.rs::finish selects drivers/codex.rs::disconnected
// before ending a child. Only the state changes, and set_session_state closes
// the binding's input batches. The launch observation still settles.
func (r bindingRows) disconnectCodexClient(binding core.Binding, end ports.LaunchEnd, launchStatus string) (bool, error) {
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='unknown' WHERE id=?`, binding.ID))
	if err != nil || !changed {
		return false, err
	}
	if err := r.closeBindingCapture(binding.ID, end.ObservedAtMs); err != nil {
		return false, err
	}
	if launchStatus == "settled" {
		return true, nil
	}
	var step, reason *string
	if launchStatus != "admitted" {
		step, reason = new("storage"), new("launch_ended")
	}
	changed, err = r.settleProviderLaunchIntent(binding.ID, end.Owner, "settled", step, reason)
	return changed, requiredMutation(changed, err, "Codex intent changed while disconnecting foreground")
}

func (r bindingRows) FindStartingLaunch(bindingID core.BindingID, nowMs uint64) (*core.ProcessIncarnation, error) {
	var owner core.ProcessIncarnation
	err := r.one(`SELECT owner_pid, owner_start FROM launch_observations
		WHERE binding_id=? AND status IN ('intent','pending') AND expires_at_ms>?
		ORDER BY created_at_ms DESC,owner_pid DESC,owner_start DESC LIMIT 1`, bindingID, nowMs).
		Scan(&owner.PID, &owner.StartIdentity)
	return optional(&owner, err)
}

func (r bindingRows) CanClosePane(expected core.Binding, observedAtMs uint64) (bool, error) {
	if !safeTime(observedAtMs) || expected.Session.RuntimeState != "ended" {
		return false, nil
	}
	current, err := r.FindByIdentity(expected.IdentityID)
	if err != nil || !matchBinding(current, &expected, false) {
		return false, err
	}
	var pending bool
	err = r.one(`SELECT EXISTS(SELECT 1 FROM launch_observations
		WHERE binding_id = ? AND status IN ('intent', 'pending') AND expires_at_ms > ?)`,
		current.ID, observedAtMs).Scan(&pending)
	return err == nil && !pending, err
}

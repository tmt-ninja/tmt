package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (r bindingRows) observeCodexTurnStart(event ports.CodexHookObservation, fence string) (bool, error) {
	independent := event.Owner == (core.ProcessIncarnation{})
	binding, session := event.Expected, event.Expected.Session
	if session.RuntimeState != "running" || session.ProviderSessionID == nil ||
		*session.ProviderSessionID != event.Session {
		return false, nil
	}
	var raw *string
	var version *uint16
	err := r.one(`SELECT driver_state,driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness=? AND provider_session_id=? AND (? OR runtime_mode='embedded')`,
		binding.IdentityID, core.DriverCodex, event.Session, !independent).Scan(&raw, &version)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if independent && event.Turn == "" {
		return true, nil
	}
	if raw != nil && (version == nil || readDriverState(&core.ResumeDriverState{Version: *version, JSON: *raw}) == nil) {
		return false, nil
	}
	// The reading is admitted before the turn start and written after it: a
	// declined or unchanged turn has written nothing.
	usage, err := stagePromptUsage(event.Usage, core.DriverCodex, event.Session)
	if err != nil {
		return false, err
	}
	raw, version = usage.state(raw, version)
	document, previous, valid := loadActivityDocument(raw, version)
	if !valid {
		return false, nil
	}
	if previous != nil && previous.Session == event.Session && previous.PID == event.Runtime.PID &&
		previous.Start == event.Runtime.StartIdentity &&
		(event.ObservedAtMs < previous.LastActivityMs || equalOptionalText(previous.Turn, &event.Turn)) {
		// Native has context for a verified current prompt even when
		// Activity::observe leaves the turn unchanged.
		return independent, nil
	}
	if err := recordHookModel(document, event.Model, event.ObservedAtMs); err != nil {
		return false, err
	}
	encoded, next, err := activityDocument(document, launchActivity{
		Session: event.Session, PID: event.Runtime.PID, Start: event.Runtime.StartIdentity,
		State: "working", Turn: &event.Turn, SinceMs: event.ObservedAtMs, LastActivityMs: event.ObservedAtMs,
	})
	if err != nil {
		return false, err
	}
	if _, err := r.exec(`UPDATE identity_session_preferences SET driver_state=?,driver_state_version=?
		WHERE identity_id=? AND remembered_harness=? AND provider_session_id=?`,
		encoded, next, binding.IdentityID, core.DriverCodex, event.Session); err != nil {
		return false, err
	}
	read, err := usage.record(r.records, binding, core.DriverCodex, event.Session)
	if err != nil {
		return false, err
	}
	if err := recordPromptBoundary(r.records, promptBoundary{
		binding: binding, driver: core.DriverCodex, runtime: event.Runtime, session: event.Session, turn: &event.Turn, now: event.ObservedAtMs,
		read: read,
	}, event.Prompt, event.KeepOwner); err != nil {
		return false, err
	}
	if independent {
		return true, nil
	}
	err = refreshCodexActivityFence(r.records, binding.ID, event.Owner, fence)
	return err == nil, err
}

// The capture writer can advance a launch fence only if it owned the exact
// preferences before the update. Independent preference changes stay fenced.
func codexCaptureFence(r records, c *core.HookPendingCapture) (*core.ProcessIncarnation, string, error) {
	binding, err := r.Bindings().FindByIdentity(c.Identity)
	if err != nil || binding == nil || binding.Session.LaunchOwner == nil {
		return nil, "", err
	}
	owner := binding.Session.LaunchOwner
	launch, err := (bindingRows{r}).findLaunchIntent(ports.LaunchIntent{Expected: *binding, Owner: *owner})
	if err != nil || launch == nil || launch.driver != core.DriverCodex || launch.status != "admitted" {
		return nil, "", err
	}
	current, err := launchPreferencesFingerprint(r, binding.ID)
	if err != nil || current != launch.digest {
		return nil, "", err
	}
	return owner, current, nil
}

func refreshCodexActivityFence(r records, binding core.BindingID, owner core.ProcessIncarnation, previous string) error {
	digest, err := launchPreferencesFingerprint(r, binding)
	if err != nil {
		return err
	}
	ok, err := affectedOne(r.exec(`UPDATE launch_observations SET preferences_fingerprint=?
		WHERE binding_id=? AND owner_pid=? AND owner_start=? AND status='admitted'
		AND driver=? AND preferences_fingerprint=?`, digest, binding, owner.PID, owner.StartIdentity, core.DriverCodex, previous))
	return requiredMutation(ok, err, "launch changed during Codex activity observation")
}

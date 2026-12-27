package storage

import (
	"crypto/sha1"
	"encoding/json"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (r bindingRows) observeCodexTurnStart(event ports.CodexHookObservation, fence string, starts uint64) (bool, error) {
	independent := event.Owner == (core.ProcessIncarnation{})
	binding, session := event.Expected, event.Expected.Session
	if session.RuntimeState != "running" || session.ProviderSessionID == nil ||
		*session.ProviderSessionID != event.Session {
		return false, nil
	}
	var raw *string
	var version *uint16
	err := r.one(`SELECT driver_state,driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness=? AND provider_session_id=? AND runtime_mode=?
 AND (? OR (stale_at_ms IS NULL AND (resume_pending_at_ms IS NULL OR resume_pending_at_ms<=?)
 AND (channel IS NULL OR channel=?)))`,
		binding.IdentityID, core.DriverCodex, event.Session, event.Mode, independent, starts, event.Mode == core.ResumeRuntimeShared).Scan(&raw, &version)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// An open managed batch is bound to its original selection. Never
	// authorize its replacement after channel or retained-session drift.
	if !independent && fence == "" {
		var open bool
		if err := r.one(`SELECT EXISTS(SELECT 1 FROM capture_batches WHERE binding_id=? AND driver='codex' AND runtime_pid=? AND runtime_start=? AND session_id=? AND closed_ms IS NULL)`, binding.ID, event.Runtime.PID, event.Runtime.StartIdentity, event.Session).Scan(&open); err != nil {
			return false, err
		}
		if open {
			matches, err := codexPromptSelectionMatches(r.records, binding.ID, event.Runtime, event.Session, nil)
			if err != nil || !matches {
				return false, err
			}
		}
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
	if event.RunnerInput {
		// The runner learns the input after turn/started. Fill only its still
		// open batch. A hook that got there first keeps its own inputs.
		if independent || event.Mode != core.ResumeRuntimeEmbedded || event.Prompt == nil || *event.Prompt == "" ||
			previous == nil || previous.State != "working" || previous.Session != event.Session || previous.PID != event.Runtime.PID ||
			previous.Start != event.Runtime.StartIdentity || event.ObservedAtMs < previous.LastActivityMs || !equalOptionalText(previous.Turn, &event.Turn) {
			return false, nil
		}
		var batch string
		err := r.one(`SELECT id FROM capture_batches b WHERE identity_id=? AND binding_id=? AND driver='codex'
 AND runtime_pid=? AND runtime_start=? AND session_id=? AND provider_turn=? AND closed_ms IS NULL
 AND NOT EXISTS (SELECT 1 FROM capture_entries e WHERE e.batch_id=b.id AND e.kind='input')`,
			binding.IdentityID, binding.ID, event.Runtime.PID, event.Runtime.StartIdentity, event.Session, event.Turn).Scan(&batch)
		if isNoRows(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		matches, err := codexPromptSelectionMatches(r.records, binding.ID, event.Runtime, event.Session, &batch)
		if err != nil || !matches {
			return false, err
		}
		err = recordPromptInBatch(r.records, promptBoundary{binding: binding, driver: core.DriverCodex, runtime: event.Runtime, session: event.Session, turn: &event.Turn, now: event.ObservedAtMs}, event.Prompt, nil, batch)
		return err == nil, err
	}
	if previous != nil && previous.Session == event.Session && previous.PID == event.Runtime.PID &&
		previous.Start == event.Runtime.StartIdentity &&
		(event.ObservedAtMs < previous.LastActivityMs || equalOptionalText(previous.Turn, &event.Turn)) {
		// Native has context for a verified current prompt even when
		// Activity::observe leaves the turn unchanged. A message that joined
		// the turn is still answered by its end.
		if event.Prompt == nil || event.ObservedAtMs < previous.LastActivityMs {
			return true, nil
		}
		_, err := joinRunningTurn(r.records, promptBoundary{
			binding: binding, session: event.Session, turn: &event.Turn, now: event.ObservedAtMs, running: previous,
		}, *event.Prompt)
		return err == nil, err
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
	if independent || fence == "" {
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

// A managed Codex batch ID commits to the prompt's selection. A mismatch
// means the selection changed or the batch predates this proof. UUIDv5 uses
// the URL namespace and a versioned JSON array so fields cannot run together.
// SHA-1 is the UUIDv5 name algorithm, not a substitute for runtime admission.
func codexBatchID(r records, binding core.BindingID, runtime core.ProcessIncarnation, session string, turn *string, created uint64) (string, error) {
	selection, err := captureSelectionFingerprint(r, binding)
	if err != nil {
		return "", err
	}
	name, err := json.Marshal([]any{"tmt/codex/capture/v1", selection, binding, session, runtime.PID, runtime.StartIdentity, turn, created})
	if err != nil {
		return "", err
	}
	namespace := []byte{0x6b, 0xa7, 0xb8, 0x11, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8}
	id := sha1.Sum(append(namespace, name...))
	id[6] = (id[6] & 0x0f) | 0x50
	id[8] = (id[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:16]), nil
}

func codexPromptSelectionMatches(r records, binding core.BindingID, runtime core.ProcessIncarnation, session string, batch *string) (bool, error) {
	var stored string
	var turn *string
	var created uint64
	err := r.one(`SELECT id,provider_turn,created_ms FROM capture_batches
  WHERE binding_id=?1 AND driver='codex' AND runtime_pid=?2 AND runtime_start=?3 AND session_id=?4
    AND ((?5 IS NULL AND closed_ms IS NULL) OR id=?5)`, binding, runtime.PID, runtime.StartIdentity, session, batch).Scan(&stored, &turn, &created)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	expected, err := codexBatchID(r, binding, runtime, session, turn, created)
	return err == nil && stored == expected, err
}

package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const openDigestContinuation = `identity_id=?1 AND projection='full' AND opportunity='turn_boundary'
	AND state IN ('delivered','uncertain') AND confirmed_at_ms IS NULL`

func (s *Storage) DigestIdleBinding(ctx context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
	var fence *core.DigestLaunchFence
	err := s.transact(ctx, true, func(r records) error {
		var err error
		fence, err = readDigestIdleBinding(r, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return fence, nil
}

// A pending resume records provider learning, which can lag foreground
// admission indefinitely. It is not itself proof of a live session. Require
// the current binding's admitted owner and the same remembered thread. A new
// pending mark fences an older admission. Native launchers may create the
// observation slightly after the mark, so their timestamps need not be equal.
func admittedDigestResume(r records, id core.IdentityID) (bool, error) {
	var admitted bool
	err := r.one(`SELECT EXISTS(
		SELECT 1 FROM bindings b
		JOIN identity_session_preferences p ON p.identity_id=b.identity_id
		JOIN launch_observations l ON l.binding_id=b.id AND l.owner_pid=b.launch_owner_pid AND l.owner_start=b.launch_owner_start_identity
		WHERE b.identity_id=? AND b.transport='tmux' AND b.runtime_state='running'
		AND b.observed_provider_session_id=p.provider_session_id AND p.stale_at_ms IS NULL
		AND p.remembered_harness IN ('codex','agy') AND l.driver=p.remembered_harness
		AND l.status='admitted' AND l.created_at_ms>=p.resume_pending_at_ms)`, id).Scan(&admitted)
	return admitted, err
}

// DigestLiveBinding returns a candidate for the guarded flush. Host,
// process and pane proof are still required before claiming and sending.
func (s *Storage) DigestLiveBinding(ctx context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
	var fence *core.DigestLaunchFence
	err := s.transact(ctx, true, func(r records) error {
		snapshot, err := r.Bindings().ReadResume(id)
		if err != nil || snapshot == nil || snapshot.PriorBinding == nil || snapshot.Selected == nil {
			return err
		}
		b, remembered := snapshot.PriorBinding, snapshot.Selected
		if remembered.StaleAtMs != nil || b.Session.ProviderSessionID == nil || *b.Session.ProviderSessionID != remembered.ProviderSession {
			return nil
		}
		if remembered.PendingAtMs != nil {
			if ok, err := admittedDigestResume(r, id); err != nil || !ok {
				return err
			}
		}
		fence = &core.DigestLaunchFence{Expected: *b, Driver: remembered.Driver, ProviderSession: remembered.ProviderSession}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return fence, nil
}

// DigestFirstTurnBinding proves the launch before the first turn.
// Screen evidence and live host proof are still required to deliver.
func (s *Storage) DigestFirstTurnBinding(ctx context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
	var fence *core.DigestLaunchFence
	err := s.transact(ctx, true, func(r records) error {
		var err error
		fence, err = readDigestFirstTurnBinding(r, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return fence, nil
}

func readDigestFirstTurnBinding(r records, id core.IdentityID) (*core.DigestLaunchFence, error) {
	recipient, err := digestRecipientEvidence(r, id)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil || recipient.binding == nil || recipient.driver == nil {
		return nil, err
	}
	session := recipient.binding.Session
	if session.RuntimeState != "running" || session.Runtime == nil || session.LaunchOwner == nil || session.PlainProgram != nil ||
		session.StartRefusal != nil {
		return nil, nil
	}
	driver := *recipient.driver
	if session.ProviderSessionID == nil && recipient.rememberedSession == nil {
		// The running binding pins the foreground process. agy and Pi keep
		// their matching intent for a late hook (keepLateLaunchIntent).
		status := "admitted"
		switch driver {
		case core.DriverClaude, core.DriverCodex:
		case core.DriverAgy, "pi":
			status = "intent"
		default:
			return nil, nil
		}
		var admitted bool
		err := r.one(`SELECT EXISTS(SELECT 1 FROM launch_observations
     WHERE binding_id=?2 AND owner_pid=?3 AND owner_start=?4 AND driver=?5 AND status=?6)
     AND NOT EXISTS(SELECT 1 FROM focus_checklists WHERE `+openDigestContinuation+")",
			id, recipient.binding.ID, session.LaunchOwner.PID, session.LaunchOwner.StartIdentity, driver, status).Scan(&admitted)
		if err != nil || !admitted {
			return nil, err
		}
		return &core.DigestLaunchFence{Expected: *recipient.binding, Driver: driver, BeforeFirstTurn: true}, nil
	}
	if (driver != core.DriverCodex && driver != core.DriverClaude) || session.ProviderSessionID == nil || recipient.rememberedSession == nil ||
		*session.ProviderSessionID != *recipient.rememberedSession {
		return nil, nil
	}
	// Any report of this process, also one that cannot be read, ends the start.
	if recipient.rawState != nil {
		if recipient.stateVersion == nil ||
			readDriverState(&core.ResumeDriverState{Version: *recipient.stateVersion, JSON: string(recipient.rawState)}) == nil {
			return nil, nil
		}
		if a := recipient.state.Activity; a != nil && a.PID == session.Runtime.PID && a.Start == session.Runtime.StartIdentity {
			return nil, nil
		}
	}
	// A fresh Codex session can report its ID before the first turn.
	fresh := driver == core.DriverCodex && session.LastTransition != nil && *session.LastTransition == string(core.LaunchTransitionStarted)
	var admitted, open bool
	if err := r.one(`SELECT EXISTS(SELECT 1 FROM launch_observations l
		JOIN identity_session_preferences p ON p.identity_id=?1
		WHERE l.binding_id=?2 AND l.owner_pid=?3 AND l.owner_start=?4 AND l.driver=p.remembered_harness AND l.status='admitted'
		AND p.stale_at_ms IS NULL AND (l.created_at_ms>=p.resume_pending_at_ms OR (?5 AND p.resume_pending_at_ms IS NULL))),
		EXISTS(SELECT 1 FROM focus_checklists WHERE `+openDigestContinuation+")",
		id, recipient.binding.ID, session.LaunchOwner.PID, session.LaunchOwner.StartIdentity, fresh).Scan(&admitted, &open); err != nil || !admitted || open {
		return nil, err
	}
	return &core.DigestLaunchFence{Expected: *recipient.binding, Driver: driver,
		ProviderSession: *session.ProviderSessionID, BeforeFirstTurn: true}, nil
}

func readDigestIdleBinding(r records, id core.IdentityID) (*core.DigestLaunchFence, error) {
	recipient, err := digestRecipientEvidence(r, id)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	binding := recipient.binding
	if binding == nil || binding.Session.Runtime == nil || binding.Session.PlainProgram != nil {
		return nil, nil
	}
	session := binding.Session
	driver, activity := recipient.savedIdleActivity()
	tmuxLaunchProof := binding.Server.Host == "tmux" && driver != "pi"
	if tmuxLaunchProof {
		if !recipient.currentUsage {
			if ok, err := admittedDigestResume(r, id); err != nil || !ok {
				return nil, err
			}
		}
		if session.RuntimeState != "running" {
			return nil, nil
		}
	} else if session.RuntimeState != "running" && session.RuntimeState != "ended" &&
		!(session.RuntimeState == "unknown" && session.LastTransition != nil && *session.LastTransition == "ended") {
		return nil, nil
	}
	if activity == nil {
		return nil, nil
	}
	var open bool
	if err := r.one("SELECT EXISTS(SELECT 1 FROM focus_checklists WHERE "+openDigestContinuation+")", id).Scan(&open); err != nil || open {
		return nil, err
	}
	return &core.DigestLaunchFence{Expected: *binding, Driver: driver, ProviderSession: activity.Session}, nil
}

// Activity must match the exact process even when a resumed launch is
// admitted. A prior incarnation's idle report never authorizes delivery.
func (d digestRecipient) savedIdleActivity() (core.DriverName, *launchActivity) {
	driver := d.rememberedDriver
	tmuxLaunchProof := d.binding.Server.Host == "tmux" && (driver == nil || *driver != "pi")
	if tmuxLaunchProof {
		driver = d.driver
	}
	if !supportsDigestIdleDriver(driver, d.stateVersion) {
		return "", nil
	}
	var activity *launchActivity
	if tmuxLaunchProof {
		activity = d.activity()
	} else if state := readDriverState(&core.ResumeDriverState{Version: *d.stateVersion, JSON: string(d.rawState)}); state != nil {
		activity = state.activity
	}
	if activity == nil || core.DigestPhase(activity.State) != core.DigestPhaseIdle ||
		!d.matchesSession(activity.Session, activity.PID, activity.Start) {
		return "", nil
	}
	return *driver, activity
}

func (d digestRecipient) supportsDigestIdle() bool {
	return supportsDigestIdleDriver(d.driver, d.stateVersion)
}

func supportsDigestIdleDriver(driver *core.DriverName, version *uint16) bool {
	if driver == nil || version == nil || *version < 3 || *version > 6 {
		return false
	}
	switch *driver {
	case core.DriverClaude, core.DriverCodex, "agy", "pi":
		return true
	default:
		return false
	}
}

func endDigestContinuation(r records, id core.IdentityID, nowMs uint64) error {
	_, err := r.exec("UPDATE focus_checklists SET confirmed_at_ms=?2 WHERE "+openDigestContinuation, id, nowMs)
	return err
}

// ObserveDigestPrompt records a verified main-session Claude turn start and
// confirms any open Digest continuation in the same writer.
func (r bindingRows) ObserveDigestPrompt(p ports.DigestPromptObservation) (bool, error) {
	independent := p.Owner == (core.ProcessIncarnation{})
	if !safeTime(p.ObservedAtMs) || !independent && (!safeTime(p.Owner.PID) || !validStart(p.Owner.StartIdentity)) ||
		!safeTime(p.Runtime.PID) || !validStart(p.Runtime.StartIdentity) || !validStart(p.ProviderSession) {
		return false, nil
	}
	current, err := r.FindByIdentity(p.Expected.IdentityID)
	if err != nil || !matchBinding(current, &p.Expected, false) {
		return false, err
	}
	session := current.Session
	ownerMatches := independent && independentHookHost(current) && session.LaunchOwner == nil ||
		!independent && session.LaunchOwner != nil && *session.LaunchOwner == p.Owner
	if session.RuntimeState != "running" || session.PlainProgram != nil || !ownerMatches ||
		session.Runtime == nil || *session.Runtime != p.Runtime ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != p.ProviderSession {
		return false, nil
	}
	var old *string
	var version *uint16
	err = r.one(`SELECT driver_state,driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness=? AND provider_session_id=? AND (? OR runtime_mode='default')`,
		current.IdentityID, core.DriverClaude, p.ProviderSession, !independent).Scan(&old, &version)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// The reading is admitted before the prompt and written after it: a
	// declined prompt has written nothing.
	usage, err := stagePromptUsage(p.Usage, core.DriverClaude, p.ProviderSession)
	if err != nil {
		return false, err
	}
	old, version = usage.state(old, version)
	document, previous, valid := loadActivityDocument(old, version)
	if !valid || previous != nil && previous.Session == p.ProviderSession &&
		previous.PID == p.Runtime.PID && previous.Start == p.Runtime.StartIdentity &&
		p.ObservedAtMs < previous.LastActivityMs {
		return false, nil
	}
	// Claude supplies no turn ID. Native Activity::observe treats each
	// verified prompt as a new Working turn, including when Stop was missed.
	encoded, next, err := activityDocument(document, launchActivity{
		Session: p.ProviderSession, PID: p.Runtime.PID, Start: p.Runtime.StartIdentity, State: "working",
		SinceMs: p.ObservedAtMs, LastActivityMs: p.ObservedAtMs,
	})
	if err != nil {
		return false, err
	}
	changed, err := affectedOne(r.exec(`UPDATE identity_session_preferences SET driver_state=?,driver_state_version=?
		WHERE identity_id=? AND remembered_harness=? AND provider_session_id=?`,
		encoded, next, current.IdentityID, core.DriverClaude, p.ProviderSession))
	if err != nil || !changed {
		return false, err
	}
	read, err := usage.record(r.records, *current, core.DriverClaude, p.ProviderSession)
	if err != nil {
		return false, err
	}
	err = recordPromptBoundary(r.records, promptBoundary{
		binding: *current, driver: core.DriverClaude, runtime: p.Runtime, session: p.ProviderSession, now: p.ObservedAtMs,
		running: previous, read: read,
	}, p.Prompt, p.KeepOwner)
	return err == nil, err
}

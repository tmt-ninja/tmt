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
		if session.RuntimeState != "running" {
			return nil, nil
		}
	} else if session.RuntimeState != "running" && session.RuntimeState != "ended" &&
		!(session.RuntimeState == "unknown" && session.LastTransition != nil && *session.LastTransition == "ended") {
		return nil, nil
	}
	if activity == nil || (tmuxLaunchProof && driver != core.DriverAgy && session.LaunchOwner == nil) {
		return nil, nil
	}
	var open bool
	if err := r.one("SELECT EXISTS(SELECT 1 FROM focus_checklists WHERE "+openDigestContinuation+")", id).Scan(&open); err != nil || open {
		return nil, err
	}
	return &core.DigestLaunchFence{Expected: *binding, Driver: driver, ProviderSession: activity.Session}, nil
}

// Native idle_entry uses remembered activity independently of the usage
// freshness flags. Keep the existing tmux reader's admission separate.
func (d digestRecipient) savedIdleActivity() (core.DriverName, *launchActivity) {
	driver := d.rememberedDriver
	tmuxLaunchProof := d.binding.Server.Host == "tmux" && (driver == nil || *driver != "pi")
	if tmuxLaunchProof {
		driver = d.driver
		if !d.currentUsage {
			return "", nil
		}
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
		read: read,
	}, p.Prompt, p.KeepOwner)
	return err == nil, err
}

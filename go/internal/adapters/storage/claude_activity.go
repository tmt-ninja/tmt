package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ObserveClaudeActivity records a verified main-session Claude approval
// prompt or tool finish (native provider_hook_command.rs
// commit_main_event_turn_with over tmt-core binding/session/activity.rs
// Activity::observe :84-124, :344-369).
//
// The gate is ObserveDigestPrompt's: the exact binding, a running session of
// this owner (none for an independent caller), runtime and provider session,
// and its saved preferences. Behind it the activity is written only for an
// admitted transition: an approval prompt takes Working to Waiting, a tool
// finish takes Waiting to Working, and a verified empty input line after an
// idle notification takes Waiting to Idle. Both timestamps are set to now. No previous
// activity, an idle one, another session or process, a clock behind the last
// activity or a stored turn (Claude names none for these events) admits
// nothing, and a repeated signal leaves the document alone.
//
// The returned period is the form's attribution, not admission (native
// :2917-2934): the Waiting period this event leaves, or, when nothing was
// written, the stored document's Waiting period whatever made the
// transition decline. A tool finish returns none.
func (r bindingRows) ObserveClaudeActivity(event ports.ClaudeActivityObservation) (*uint64, bool, error) {
	independent := event.Owner == (core.ProcessIncarnation{})
	if event.Kind != ports.ClaudeApprovalPrompt && event.Kind != ports.ClaudeToolFinished && event.Kind != ports.ClaudeIdlePrompt ||
		!safeTime(event.ObservedAtMs) || !independent && (!safeTime(event.Owner.PID) || !validStart(event.Owner.StartIdentity)) ||
		!safeTime(event.Runtime.PID) || !validStart(event.Runtime.StartIdentity) || !validStart(event.ProviderSession) {
		return nil, false, nil
	}
	current, err := r.FindByIdentity(event.Expected.IdentityID)
	if err != nil || !matchBinding(current, &event.Expected, false) {
		return nil, false, err
	}
	session := current.Session
	// An independent caller's host is a tmux pane or an approved external
	// host's pane, as for its start and its prompt (independentHookHost).
	ownerMatches := independent && independentHookHost(current) && session.LaunchOwner == nil ||
		!independent && session.LaunchOwner != nil && *session.LaunchOwner == event.Owner
	if session.RuntimeState != "running" || session.PlainProgram != nil || !ownerMatches ||
		session.Runtime == nil || *session.Runtime != event.Runtime ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != event.ProviderSession {
		return nil, false, nil
	}
	var old *string
	var version *uint16
	err = r.one(`SELECT driver_state,driver_state_version FROM identity_session_preferences
		WHERE identity_id=? AND remembered_harness=? AND provider_session_id=? AND (? OR runtime_mode='default')`,
		current.IdentityID, core.DriverClaude, event.ProviderSession, !independent).Scan(&old, &version)
	if isNoRows(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	// From here the event is this session's: native names the server
	// whether a transition is admitted or not. A stored document that
	// cannot be read is no activity there (driver_state.rs after_activity
	// :566, Document::read or the default), which admits neither event.
	document, previous, valid := loadActivityDocument(old, version)
	if !valid || previous == nil {
		return nil, true, nil
	}
	approval := event.Kind == ports.ClaudeApprovalPrompt
	// The stored Waiting period, by phase alone.
	var fallback *uint64
	if approval && previous.State == "waiting" {
		since := previous.SinceMs
		fallback = &since
	}
	from, to := "waiting", "working"
	if approval {
		from, to = "working", "waiting"
	}
	now := event.ObservedAtMs
	if event.Kind == ports.ClaudeIdlePrompt {
		// The observation must follow the question it would close.
		if now <= previous.LastActivityMs {
			return nil, true, nil
		}
		to = "idle"
	}
	if previous.State != from || previous.Turn != nil || previous.Session != event.ProviderSession ||
		previous.PID != event.Runtime.PID || previous.Start != event.Runtime.StartIdentity || now < previous.LastActivityMs {
		return fallback, true, nil
	}
	// Native after_activity sets the activity on the decoded document and
	// writes it (driver_state.rs :558-577): startup-idle suppression and the
	// other optional evidence stay beside it.
	encoded, next, err := runtimeActivityDocument(document, &launchActivity{
		Session: event.ProviderSession, PID: event.Runtime.PID, Start: event.Runtime.StartIdentity, State: to,
		SinceMs: now, LastActivityMs: now,
	})
	if err != nil {
		return nil, false, err
	}
	changed, err := affectedOne(r.exec(`UPDATE identity_session_preferences SET driver_state=?,driver_state_version=?
		WHERE identity_id=? AND remembered_harness=? AND provider_session_id=?`,
		encoded, next, current.IdentityID, core.DriverClaude, event.ProviderSession))
	// An admitted transition whose write is not committed fails the hook
	// on native (provider_hook_command.rs :2957-2959).
	if err := requiredMutation(changed, err, "Claude preferences changed during activity"); err != nil {
		return nil, false, err
	}
	if !approval {
		return nil, true, nil
	}
	return &now, true, nil
}

// HasWaitingClaudeToolSession is native's read-only shortcut for a finished
// tool (provider_hook_command.rs :2484-2507): whether the stored activity of
// this provider session is Waiting. It is never caller admission: a stale
// miss leaves the activity for the next event, and a hit still needs the
// whole live verification and the fenced write.
func HasWaitingClaudeToolSession(ctx context.Context, root home.Root, session string) bool {
	waiting := false
	err := withCurrentReadOnlyDatabase(ctx, root, "Claude tool activity", callerContextWaitMs, func(r records) error {
		_, activity, err := readToolActivity(r, core.DriverClaude, session)
		// Native :2499-2506 tests the phase and the activity's own session.
		waiting = activity != nil && activity.State == "waiting" && activity.Session == session
		return err
	})
	return err == nil && waiting
}

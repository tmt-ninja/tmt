package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// CommitIndependentSession is native provider_hook_command.rs commit_session
// (:2360-2430) for an ownerless independent start (launch None,
// fence_preferences true), shared by every driver's caller-session
// observation: the exact binding and preferences fence, the proposed state
// over the exact stored one, then launched and remember for the started
// session with the driver's post-start state.
func (r bindingRows) CommitIndependentSession(event ports.IndependentSessionCommit) (bool, error) {
	expected, next := event.Expected, event.Next
	state := expected.Session
	if event.Refusal != nil {
		if state.LaunchOwner != nil || !event.Driver.HasNativeResumeRuntime() {
			return false, nil
		}
		current, err := r.ReadResume(expected.IdentityID)
		if err != nil || current == nil || current.Fence != event.Fence || !matchBinding(current.PriorBinding, &expected, false) {
			return false, err
		}
		return r.recordStartRefusal(&expected, event.Driver, event.ProviderSession, *event.Refusal, event.ObservedAtMs)
	}
	// A plain program is not a session: the first agent in its own verified
	// process replaces it (refused_start, provider_hook_command.rs:2097-2106),
	// and admit clears plain_program and keeps the launch owner of that same
	// process in the same CAS (binding/session.rs admit).
	replacesPlain := state.PlainProgram != nil && state.Runtime != nil && next.Runtime != nil &&
		*state.Runtime == *next.Runtime && sameOptionalIncarnation(next.LaunchOwner, state.LaunchOwner)
	if !replacesPlain && (state.LaunchOwner != nil || state.PlainProgram != nil || next.LaunchOwner != nil) ||
		next.PlainProgram != nil || next.RuntimeState != "running" || next.LastTransition == nil || next.Runtime == nil ||
		next.ProviderSessionID == nil || *next.ProviderSessionID != event.ProviderSession ||
		!validStart(event.ProviderSession) || !safeTime(next.Runtime.PID) || !validStart(next.Runtime.StartIdentity) ||
		!safeTime(event.ObservedAtMs) || !independentSessionMode(event.Driver, event.Mode) || !event.Driver.HasNativeResumeRuntime() {
		return false, nil
	}
	current, err := r.ReadResume(expected.IdentityID)
	if err != nil || current == nil || current.Fence != event.Fence || !matchBinding(current.PriorBinding, &expected, false) {
		return false, err
	}
	// The driver's state follows only its own remembered session; a new
	// session starts from none (native remember then driver_state).
	var previous *core.ResumeDriverState
	if selected := current.Selected; selected != nil && selected.Driver == event.Driver &&
		selected.ProviderSession == event.ProviderSession {
		previous = selected.State
	}
	var encoded *string
	var version *uint16
	if next.LaunchOwner == nil {
		encoded, version, err = independentStartDocument(previous, event.Model, event.ObservedAtMs)
	} else {
		// commit_session takes event.launch_state when the admitted key keeps
		// its owner (provider_hook_command.rs:2420-2424), not fresh here:
		// driver_state.rs:386-418 keeps same-process activity or suppresses
		// startup idle for the new exact session and runtime; unreadable prior
		// activity counts as absent.
		var raw *string
		var stored *uint16
		if previous != nil {
			raw, stored = &previous.JSON, &previous.Version
		}
		document, activity, valid := loadActivityDocument(raw, stored)
		if !valid {
			document, activity = nil, nil
		}
		var launched string
		var launchedVersion uint16
		launched, launchedVersion, err = launchStartDocument(document, activity, ports.LaunchActivityObservation{
			Runtime: *next.Runtime, ProviderSession: event.ProviderSession, Transition: core.LaunchTransitionStarted,
			ObservedAtMs: event.ObservedAtMs, Model: event.Model,
		})
		encoded, version = &launched, &launchedVersion
	}
	if err != nil {
		return false, err
	}
	changed, err := r.replaceObservedSession(expected.ID, state, next, event.ObservedAtMs)
	if err != nil || !changed {
		return false, err
	}
	if _, err := r.exec("UPDATE bindings SET runtime_start_refusal=NULL WHERE id=?", expected.ID); err != nil {
		return false, err
	}
	if replacesPlain {
		// The same CAS clears the plain program, fenced on the owner admit kept.
		cleared, err := affectedOne(r.exec(`UPDATE bindings SET plain_program=NULL WHERE id=? AND plain_program=?
			AND launch_owner_pid IS ? AND launch_owner_start_identity IS ?`, expected.ID, *state.PlainProgram,
			runtimePID(state.LaunchOwner), runtimeStart(state.LaunchOwner)))
		if err != nil || !cleared {
			return false, requiredMutation(cleared, err, "plain program changed during its replacement")
		}
	}
	err = r.rememberDriverSession(expected.IdentityID, event.Driver, string(event.Mode), event.ProviderSession, encoded, version)
	return err == nil, err
}

// independentSessionMode is each driver's native lifecycle.mode for an
// independent host: Codex embedded, every other driver MODE_DEFAULT.
func independentSessionMode(driver core.DriverName, mode core.ResumeRuntimeMode) bool {
	if driver == core.DriverCodex {
		return mode == core.ResumeRuntimeEmbedded
	}
	return mode == core.ResumeRuntimeDefault
}

// FenceUnconfirmedRuntime is native run_command/run.rs can_admit's Unknown
// branch (:567-590): the exact binding row with the same recorded process
// and launch owner; a running state becomes unknown, any other state is kept.
func (r bindingRows) FenceUnconfirmedRuntime(expected core.Binding) (*core.Binding, error) {
	current, err := r.FindByIdentity(expected.IdentityID)
	if err != nil || current == nil || current.ID != expected.ID || expected.Session.Runtime == nil ||
		current.Session.Runtime == nil || *current.Session.Runtime != *expected.Session.Runtime ||
		!sameOptionalIncarnation(current.Session.LaunchOwner, expected.Session.LaunchOwner) {
		return nil, err
	}
	if current.Session.RuntimeState != "running" {
		return current, nil
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='unknown'
		WHERE id=? AND runtime_state='running' AND runtime_pid=? AND runtime_start_identity=?`,
		current.ID, current.Session.Runtime.PID, current.Session.Runtime.StartIdentity))
	if err != nil || !changed {
		return nil, err
	}
	return r.FindByIdentity(expected.IdentityID)
}

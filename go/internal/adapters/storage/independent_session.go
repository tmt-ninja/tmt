package storage

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// CommitIndependentSession is native provider_hook_command.rs commit_session
// (:2360-2430) for an ownerless caller start (launch None,
// fence_preferences true), shared by every driver's caller-session
// observation: the exact binding and preferences fence, the proposed state
// over the exact stored one, then launched and remember for the started
// session with the driver's post-start state.
func (r bindingRows) CommitIndependentSession(event ports.IndependentSessionCommit) (bool, error) {
	expected, next := event.Expected, event.Next
	state := expected.Session
	if event.Refusal != nil {
		// record_start_refusal is diagnostic only, whoever owns the binding.
		if !event.Driver.HasNativeResumeRuntime() {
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
	// Another process admitted on a finished launch's binding drops the
	// launch owner (binding/session.rs admit keeps it only for the same
	// process); the caller proved the launch's process gone or ended.
	replacesLaunch := state.LaunchOwner != nil && state.PlainProgram == nil && state.Runtime != nil &&
		next.Runtime != nil && *state.Runtime != *next.Runtime && next.LaunchOwner == nil
	if !replacesPlain && !replacesLaunch && (state.LaunchOwner != nil || state.PlainProgram != nil || next.LaunchOwner != nil) ||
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
	transition := core.LaunchTransition(*next.LastTransition)
	selected := current.Selected
	ownerlessKey := (state.LaunchOwner == nil || replacesLaunch) && state.PlainProgram == nil && state.Runtime != nil &&
		state.ProviderSessionID != nil
	keepsProcess := ownerlessKey && *state.Runtime == *next.Runtime
	matchesRememberedKey := ownerlessKey && selected != nil &&
		selected.Driver == event.Driver && selected.ProviderSession == *state.ProviderSessionID
	matchesOldKey := keepsProcess && matchesRememberedKey && current.PreferredDriver != nil && *current.PreferredDriver == event.Driver
	matchesOld := matchesOldKey && selected.Mode == event.Mode
	// Shared attribution supplies the new Codex mode. Native keys the
	// proposal on the thread and incarnation, independent of the saved mode.
	sharedCodex := event.Driver == core.DriverCodex && event.Mode == core.ResumeRuntimeShared
	if sharedCodex && transition != core.LaunchTransitionCompacted {
		if transition != core.LaunchTransitionStarted && transition != core.LaunchTransitionCleared &&
			transition != core.LaunchTransitionResumed && transition != core.LaunchTransitionForked ||
			state.LaunchOwner != nil || state.PlainProgram != nil ||
			state.Runtime == nil || state.ProviderSessionID == nil || *state.ProviderSessionID != event.ProviderSession ||
			selected == nil || selected.Driver != core.DriverCodex || selected.ProviderSession != event.ProviderSession {
			return false, nil
		}
		if *state.Runtime == *next.Runtime {
			// Native drivers/codex.rs:199–242 never revives an Ended runtime.
			if state.RuntimeState == "ended" {
				return false, nil
			}
		} else if transition == core.LaunchTransitionCleared {
			// The caller proves Gone before moving. Clear requires the
			// same incarnation (binding/session.rs:476–499).
			return false, nil
		}
	}
	// A compacted start changes only the transition on an exact live key.
	if transition == core.LaunchTransitionCompacted {
		matchesCompaction := matchesOldKey && (sharedCodex || selected.Mode == event.Mode)
		if !independentHookHost(&expected) || event.Driver != core.DriverClaude && event.Driver != core.DriverCodex ||
			state.RuntimeState != "running" || !matchesCompaction || selected.ProviderSession != event.ProviderSession {
			return false, nil
		}
	}

	// Native remembers the same harness across a same-process Clear or Resume,
	// even when a prior prompt admitted the old key without a preference.
	embeddedCodexKey := matchesRememberedKey && event.Driver == core.DriverCodex &&
		event.Mode == core.ResumeRuntimeEmbedded && selected.Mode == event.Mode
	runningCodexSwitch := embeddedCodexKey && keepsProcess && state.RuntimeState == "running" &&
		(transition == core.LaunchTransitionCleared || transition == core.LaunchTransitionResumed)
	replacedCodex := embeddedCodexKey && !keepsProcess &&
		(transition == core.LaunchTransitionStarted || transition == core.LaunchTransitionResumed || transition == core.LaunchTransitionForked)
	var previous *core.ResumeDriverState
	if selected != nil && selected.Driver == event.Driver && selected.ProviderSession == event.ProviderSession ||
		(runningCodexSwitch || replacedCodex) && readDriverState(selected.State) != nil {
		previous = selected.State
	} else if matchesOld && state.RuntimeState == "unknown" && state.LastTransition != nil &&
		((transition == core.LaunchTransitionStarted || transition == core.LaunchTransitionResumed) &&
			*state.LastTransition == string(core.LaunchTransitionEnded) ||
			// A clear start after its own clear end (matchesOld is the same process).
			transition == core.LaunchTransitionCleared && *state.LastTransition == string(core.LaunchTransitionCleared)) {
		// Native SessionPreferences::remember keeps the prior same-harness state
		// across a session change. after_start keeps its valid model only.
		// The exact old key, mode and transition are the caller's turnover
		// fence; native's state-retention rule itself only compares harness.
		if readDriverState(selected.State) != nil {
			previous = selected.State
		}
	} else if (transition == core.LaunchTransitionStarted || transition == core.LaunchTransitionResumed) &&
		event.Mode != core.ResumeRuntimeShared && state == (core.BindingSessionState{RuntimeState: "unknown"}) &&
		selected != nil && selected.Driver == event.Driver && readDriverState(selected.State) != nil {
		// A start on a keyless binding re-remembers the same harness even
		// when its thread differs (binding/session.rs:150–178).
		previous = selected.State
	}
	var encoded *string
	var version *uint16
	switch {
	case transition == core.LaunchTransitionCompacted:
		encoded, version, err = independentCompactionDocument(previous, event)
	case next.LaunchOwner == nil:
		encoded, version, err = independentStartDocument(previous, event.Model, event.ObservedAtMs)
	default:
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
	if replacesLaunch {
		// The same CAS drops the finished launch's owner, fenced on that owner.
		cleared, err := affectedOne(r.exec(`UPDATE bindings SET launch_owner_pid=NULL, launch_owner_start_identity=NULL
			WHERE id=? AND launch_owner_pid=? AND launch_owner_start_identity=?`, expected.ID,
			state.LaunchOwner.PID, state.LaunchOwner.StartIdentity))
		if err != nil || !cleared {
			return false, requiredMutation(cleared, err, "launch owner changed during its replacement")
		}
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

// independentCompactionDocument is native driver_state::after_compaction
// without after_launch_start: preserve the validated activity and consumption
// of this conversation, but do not start idle or carry old usage or observed model.
func independentCompactionDocument(previous *core.ResumeDriverState, event ports.IndependentSessionCommit) (*string, *uint16, error) {
	decoded := readDriverState(previous)
	var prior map[string]json.RawMessage
	if decoded != nil {
		prior, _, _ = loadActivityDocument(&previous.JSON, &previous.Version)
	}
	document, err := startedDocument(prior, ports.LaunchActivityObservation{Model: event.Model, ObservedAtMs: event.ObservedAtMs})
	if err != nil {
		return nil, nil, err
	}
	if decoded != nil {
		if decoded.activity != nil {
			activity, err := output.Marshal(decoded.activity)
			if err != nil {
				return nil, nil, err
			}
			document["activity"] = activity
		}
		if decoded.consumption != nil {
			document["consumption"] = json.RawMessage(decoded.consumption)
		}
	}

	for _, optional := range []struct {
		field   string
		version uint16
	}{{"observed", 5}, {"consumption", 4}} {
		if document[optional.field] != nil {
			encoded, err := encodeIndependentCompaction(document)
			if optional.field == "consumption" && errors.Is(err, errOversizedDriverState) {
				encoded, err = fitDriverConsumption(document, encodeIndependentCompaction)
			}
			if !errors.Is(err, errOversizedDriverState) {
				return &encoded, &optional.version, err
			}
			delete(document, optional.field)
		}
	}
	if len(document) == 0 {
		return nil, nil, nil
	}
	version := uint16(1)
	if document["activity"] != nil {
		version = 3
	}
	encoded, err := encodeIndependentCompaction(document)
	return &encoded, &version, err
}

func encodeIndependentCompaction(document map[string]json.RawMessage) (string, error) {
	data, err := jsonv2.Marshal(struct {
		Model       json.RawMessage `json:"model,omitempty"`
		Activity    json.RawMessage `json:"activity,omitempty"`
		Observed    json.RawMessage `json:"observed,omitempty"`
		Consumption json.RawMessage `json:"consumption,omitempty"`
	}{document["model"], document["activity"], document["observed"], document["consumption"]})
	if len(data) > 4096 {
		return "", errOversizedDriverState
	}
	return string(data), err
}

// independentSessionMode is each driver's native lifecycle mode. Only Codex
// has a shared variant, whose ownerless transitions are separately fenced.
func independentSessionMode(driver core.DriverName, mode core.ResumeRuntimeMode) bool {
	if driver == core.DriverCodex {
		return mode == core.ResumeRuntimeEmbedded || mode == core.ResumeRuntimeShared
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

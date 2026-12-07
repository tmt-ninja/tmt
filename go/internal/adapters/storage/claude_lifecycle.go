package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ObserveIndependentClaudeStart records after_start for an already learned
// ownerless key (native provider_hook_command.rs commit_session).
func (r bindingRows) ObserveIndependentClaudeStart(event ports.IndependentClaudeStart) (bool, error) {
	expected, runtime, session := event.Expected, event.Runtime, event.ProviderSession
	state := expected.Session
	if !independentHookHost(&expected) || state.LaunchOwner != nil || state.PlainProgram != nil ||
		state.RuntimeState != "running" || state.Runtime == nil || *state.Runtime != runtime ||
		state.ProviderSessionID == nil || *state.ProviderSessionID != session || !validStart(session) ||
		runtime.PID == 0 || !safeTime(runtime.PID) || !validStart(runtime.StartIdentity) || !safeTime(event.ObservedAtMs) {
		return false, nil
	}
	current, err := r.ReadResume(expected.IdentityID)
	if err != nil || current == nil || current.Fence != event.Fence || !matchBinding(current.PriorBinding, &expected, false) {
		return false, err
	}
	selected := current.Selected
	if selected == nil || selected.Driver != core.DriverClaude || selected.Mode != "default" || selected.ProviderSession != session {
		return false, nil
	}
	encoded, nextVersion, err := independentStartDocument(selected.State, event.Model, event.ObservedAtMs)
	if err != nil {
		return false, err
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET last_transition='started',runtime_start_refusal=NULL
		WHERE id=? AND runtime_state='running' AND last_transition IS ? AND runtime_pid=? AND runtime_start_identity=?
		AND observed_provider_session_id=? AND launch_owner_pid IS NULL`, expected.ID, state.LastTransition,
		runtime.PID, runtime.StartIdentity, session))
	if err != nil || !changed {
		return false, err
	}
	// Native provider_hook_command.rs::commit_session calls launched then
	// remember for every accepted start, including this same-key ownerless
	// case. launched selects Claude and clears another driver's channel;
	// remember resets stale and pending stamps (binding/session.rs).
	err = r.rememberDriverSession(expected.IdentityID, core.DriverClaude, "default", session, encoded, nextVersion)
	return err == nil, err
}

func independentStartDocument(state *core.ResumeDriverState, model *string, observedAtMs uint64) (*string, *uint16, error) {
	var raw *string
	var version *uint16
	if state != nil {
		raw, version = &state.JSON, &state.Version
	}
	previous, _, _ := loadActivityDocument(raw, version)
	document, err := startedDocument(previous, ports.LaunchActivityObservation{
		Model: model, ObservedAtMs: observedAtMs, Transition: core.LaunchTransitionStarted,
	})
	if err != nil {
		return nil, nil, err
	}
	var encoded *string
	var nextVersion *uint16
	// Native runtime/driver_state.rs::Document::write selects no document
	// for empty state, MODEL_STATE_VERSION (1) for a kept model alone, or
	// OBSERVED_STATE_VERSION (5) for the model reported by this start.
	if len(document) > 0 {
		value, err := encodeDriverState(document)
		if err != nil {
			return nil, nil, err
		}
		encoded, nextVersion = &value, new(uint16(1))
		if document["observed"] != nil {
			*nextVersion = 5
		}
	}
	return encoded, nextVersion, nil
}

// ObserveClaudeLifecycle is native commit_session plus set_session_state
// (provider_hook_command.rs, storage/bindings/session.rs) for a Claude
// lifecycle proposal: the whole binding must still be the one the hook read,
// one compare-and-set replaces the session columns, and an open capture batch
// closes when the runtime leaves running or the observed key changes
// (bindings.rs set_session_state). An identical update still counts as one
// committed row, as SQLite reports it.
func (r bindingRows) ObserveClaudeLifecycle(event ports.ClaudeLifecycleObservation) (bool, error) {
	next, old := event.Next, event.Expected.Session
	if !safeTime(event.ObservedAtMs) || next.Runtime == nil || !validStart(next.Runtime.StartIdentity) ||
		next.LastTransition == nil || next.RuntimeState != "running" && next.RuntimeState != "unknown" {
		return false, nil
	}
	current, err := r.FindByIdentity(event.Expected.IdentityID)
	if err != nil || !matchBinding(current, &event.Expected, false) {
		return false, err
	}
	return r.replaceObservedSession(event.Expected.ID, old, next, event.ObservedAtMs)
}

// replaceObservedSession applies the verified session key to the exact
// binding and closes any capture batch belonging to the previous key.
func (r bindingRows) replaceObservedSession(binding core.BindingID, old, next core.BindingSessionState, observedAtMs uint64) (bool, error) {
	ok, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state=?, last_transition=?, runtime_pid=?,
		runtime_start_identity=?, observed_provider_session_id=?
		WHERE id=? AND runtime_state=? AND last_transition IS ? AND runtime_pid IS ? AND runtime_start_identity IS ?
			AND observed_provider_session_id IS ?
			AND EXISTS (SELECT 1 FROM identities i WHERE i.id = bindings.identity_id AND i.retired_at_ms IS NULL)`,
		next.RuntimeState, *next.LastTransition, next.Runtime.PID, next.Runtime.StartIdentity, next.ProviderSessionID,
		binding, old.RuntimeState, old.LastTransition, runtimePID(old.Runtime), runtimeStart(old.Runtime),
		old.ProviderSessionID))
	if err != nil || !ok {
		return false, err
	}
	keyChanged := old.Runtime == nil || *old.Runtime != *next.Runtime || !sameOptionalString(old.ProviderSessionID, next.ProviderSessionID)
	if next.RuntimeState != "running" || keyChanged {
		if err := r.closeBindingCapture(binding, observedAtMs); err != nil {
			return false, err
		}
	}
	return true, nil
}

func runtimePID(value *core.ProcessIncarnation) any {
	if value == nil {
		return nil
	}
	return value.PID
}

func runtimeStart(value *core.ProcessIncarnation) any {
	if value == nil {
		return nil
	}
	return value.StartIdentity
}

func sameOptionalString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

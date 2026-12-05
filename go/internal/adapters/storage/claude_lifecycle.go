package storage

import (
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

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

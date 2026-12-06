package storage

import "github.com/tmt-ninja/tmt/go/internal/core"

// RecoverClaudeRuntime applies the named talk recovery transition under the
// same writer that compares the old binding and closes its capture batch.
// Process and pane evidence are gathered before opening this transaction.
func (r bindingRows) RecoverClaudeRuntime(identity core.Identity, expected core.Binding, replacement core.ProcessIncarnation, observedAtMs uint64) (*core.Binding, error) {
	old := expected.Session
	if expected.Server.Host != "tmux" || identity.ID != expected.IdentityID || expected.PaneIncarnation == nil ||
		old.Runtime == nil || old.PlainProgram != nil || replacement == *old.Runtime ||
		replacement.PID == 0 || !safeTime(replacement.PID) || !validStart(replacement.StartIdentity) || !safeTime(observedAtMs) ||
		replacement.PID == expected.PanePID && replacement.StartIdentity != *expected.PaneIncarnation {
		return nil, nil
	}
	currentIdentity, err := (identityRows{r.records}).FindByID(identity.ID)
	if err != nil || currentIdentity == nil || *currentIdentity != identity {
		return nil, err
	}
	current, err := r.FindByIdentity(identity.ID)
	if err != nil || !matchBinding(current, &expected, false) {
		return nil, err
	}
	preferred, err := r.ReadPreferredDriver(identity.ID)
	if err != nil || preferred == nil || *preferred != core.DriverClaude {
		return nil, err
	}

	changed, err := affectedOne(r.exec(`UPDATE bindings
		SET runtime_state='running', last_transition='started', runtime_pid=?, runtime_start_identity=?,
			observed_provider_session_id=NULL, launch_owner_pid=NULL, launch_owner_start_identity=NULL,
			runtime_start_refusal=NULL, plain_program=NULL
		WHERE id=?`, replacement.PID, replacement.StartIdentity, expected.ID))
	if err != nil || !changed {
		return nil, err
	}
	if err := r.closeBindingCapture(expected.ID, observedAtMs); err != nil {
		return nil, err
	}
	current.Session = core.BindingSessionState{
		RuntimeState:   "running",
		LastTransition: new("started"),
		Runtime:        &replacement,
	}
	return current, nil
}

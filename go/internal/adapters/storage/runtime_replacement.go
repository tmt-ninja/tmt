package storage

import "github.com/tmt-ninja/tmt/go/internal/core"

// RecoverRuntime applies the named talk recovery transition (native
// delivery.rs recover: session.admit Started for the preferred harness's
// replacement) under the same writer that compares the old binding and closes
// its capture batch. Process and pane evidence are gathered before opening
// this transaction.
func (r bindingRows) RecoverRuntime(identity core.Identity, expected core.Binding, driver core.DriverName, replacement core.ProcessIncarnation, observedAtMs uint64) (*core.Binding, error) {
	old := expected.Session
	// Native session.admit(Started, Alive) admits over no key or a plain
	// program (clearing it), never the recorded incarnation itself.
	// The recorded runtime is a process on this machine whatever host shows
	// its pane: native's recover has no host condition (delivery.rs
	// :274-334).
	if identity.ID != expected.IdentityID || expected.PaneIncarnation == nil ||
		old.Runtime != nil && replacement == *old.Runtime ||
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
	if err != nil || preferred == nil || *preferred != driver {
		return nil, err
	}

	changed, err := affectedOne(r.exec(`UPDATE bindings
		SET runtime_state='running', last_transition='started', runtime_pid=?, runtime_start_identity=?,
			observed_provider_session_id=NULL, launch_owner_pid=NULL, launch_owner_start_identity=NULL,
			runtime_start_refusal=NULL, plain_program=NULL, start_text_owed=NULL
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

// RecordRuntimeLost is native BindingSessionState::record_runtime_lost and
// delivery.rs recover's captured entry CAS. The caller has proved this exact
// runtime gone. An already-ended row still has to pass the same comparison.
func (r bindingRows) RecordRuntimeLost(identity core.Identity, expected core.Binding, observedAtMs uint64) (*core.Binding, error) {
	key := expected.Session.Runtime
	if identity.ID != expected.IdentityID || expected.PaneIncarnation == nil ||
		key == nil || !safeTime(key.PID) || !validStart(key.StartIdentity) || !safeTime(observedAtMs) {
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
	if current.Session.RuntimeState == "ended" {
		return current, nil
	}
	changed, err := affectedOne(r.exec(`UPDATE bindings SET runtime_state='ended', last_transition='ended' WHERE id=?`, current.ID))
	if err != nil || !changed {
		return nil, err
	}
	if err := r.closeBindingCapture(current.ID, observedAtMs); err != nil {
		return nil, err
	}
	current.Session.RuntimeState = "ended"
	current.Session.LastTransition = new("ended")
	return current, nil
}

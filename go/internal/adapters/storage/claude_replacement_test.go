package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestRecoverClaudeRuntimeFencesAndClosesOldCapture(t *testing.T) {
	store := bindingFixture(t)
	published := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?,'claude','claude','default','old-session')`, published.IdentityID)
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='started',runtime_pid=42,
		runtime_start_identity='old-start',observed_provider_session_id='old-session',launch_owner_pid=7,
		launch_owner_start_identity='owner-start'`)
	editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		SELECT 'open',identity_id,id,'claude','old-session',42,'old-start',100 FROM bindings`)
	before := readClaudeLifecycleBinding(t, store, published.IdentityID)
	var identity *core.Identity
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		identity, err = tx.Identities().FindByID(before.IdentityID)
		return err
	}); err != nil || identity == nil {
		t.Fatalf("read identity: %v", err)
	}

	replacement := core.ProcessIncarnation{PID: 43, StartIdentity: "new-start"}
	recover := func(identity core.Identity, expected core.Binding, proposed core.ProcessIncarnation, want bool) *core.Binding {
		t.Helper()
		var committed *core.Binding
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			var err error
			committed, err = tx.Bindings().RecoverClaudeRuntime(identity, expected, proposed, 800)
			requireBindingChange(t, committed != nil, err, want)
			return err
		})
		return committed
	}

	staleBinding := before
	staleBinding.PaneIncarnation = new("changed-pane")
	recover(*identity, staleBinding, replacement, false)
	staleIdentity := *identity
	staleIdentity.Name = "Old name"
	recover(staleIdentity, before, replacement, false)
	recover(*identity, before, *before.Session.Runtime, false)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness='codex' WHERE identity_id=?", identity.ID)
	recover(*identity, before, replacement, false)
	if current := readClaudeLifecycleBinding(t, store, identity.ID); !matchBinding(&current, &before, false) {
		t.Fatalf("refusals changed binding: %+v", current)
	}
	var closed *uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='open'").Scan(&closed); err != nil || closed != nil {
		t.Fatalf("refusals closed capture: %v (%v)", closed, err)
	}

	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness='claude' WHERE identity_id=?", identity.ID)
	committed := recover(*identity, before, replacement, true)
	want := before
	want.Session = core.BindingSessionState{RuntimeState: "running", LastTransition: new("started"), Runtime: &replacement}
	current := readClaudeLifecycleBinding(t, store, identity.ID)
	if !matchBinding(committed, &want, false) || !matchBinding(&current, &want, false) {
		t.Fatalf("committed session = %+v, stored session = %+v", committed.Session, current.Session)
	}
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='open'").Scan(&closed); err != nil || closed == nil || *closed != 800 {
		t.Fatalf("capture close = %v (%v)", closed, err)
	}
	snapshot := resumeFixtureSnapshot(t, store, identity.ID)
	if snapshot.Selected == nil || snapshot.Selected.ProviderSession != "old-session" || snapshot.Selected.Driver != core.DriverClaude ||
		snapshot.PreferredDriver == nil || *snapshot.PreferredDriver != core.DriverClaude {
		t.Fatalf("recovery changed remembered preferences: %+v", snapshot)
	}
	recover(*identity, before, replacement, false)
}

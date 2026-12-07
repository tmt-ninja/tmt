package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestRecoverRuntimeFencesAndClosesOldCapture(t *testing.T) {
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex, "pi", core.DriverAgy} {
		t.Run(string(driver), func(t *testing.T) { recoverRuntimeFixture(t, driver) })
	}
}

func recoverRuntimeFixture(t *testing.T, driver core.DriverName) {
	store := bindingFixture(t)
	published := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?,?,?,'default','old-session')`, published.IdentityID, driver, driver)
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='started',runtime_pid=42,
		runtime_start_identity='old-start',observed_provider_session_id='old-session',launch_owner_pid=7,
		launch_owner_start_identity='owner-start'`)
	editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		SELECT 'open',identity_id,id,?,'old-session',42,'old-start',100 FROM bindings`, driver)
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
			committed, err = tx.Bindings().RecoverRuntime(identity, expected, driver, proposed, 800)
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
	other := core.DriverCodex
	if driver == other {
		other = core.DriverClaude
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness=? WHERE identity_id=?", other, identity.ID)
	recover(*identity, before, replacement, false)
	if current := readClaudeLifecycleBinding(t, store, identity.ID); !matchBinding(&current, &before, false) {
		t.Fatalf("refusals changed binding: %+v", current)
	}
	var closed *uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='open'").Scan(&closed); err != nil || closed != nil {
		t.Fatalf("refusals closed capture: %v (%v)", closed, err)
	}

	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness=? WHERE identity_id=?", driver, identity.ID)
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
	if snapshot.Selected == nil || snapshot.Selected.ProviderSession != "old-session" || snapshot.Selected.Driver != driver ||
		snapshot.PreferredDriver == nil || *snapshot.PreferredDriver != driver {
		t.Fatalf("recovery changed remembered preferences: %+v", snapshot)
	}
	recover(*identity, before, replacement, false)
}

// Native session.admit(Started, Alive) also admits a replacement over a binding
// with no recorded runtime or a plain program, clearing the program.
func TestRecoverRuntimeAdmitsOverNoRuntimeOrAPlainProgram(t *testing.T) {
	for _, plain := range []bool{false, true} {
		t.Run(map[bool]string{false: "no runtime", true: "plain program"}[plain], func(t *testing.T) {
			store := bindingFixture(t)
			published := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences
				(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
				VALUES (?,'pi',NULL,NULL,NULL)`, published.IdentityID)
			if plain {
				editResumeFixture(t, store, `UPDATE bindings SET plain_program='vim'`)
			}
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
			var committed *core.Binding
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				var err error
				committed, err = tx.Bindings().RecoverRuntime(*identity, before, "pi", replacement, 800)
				requireBindingChange(t, committed != nil, err, true)
				return err
			})
			current := readClaudeLifecycleBinding(t, store, identity.ID)
			if current.Session.PlainProgram != nil || current.Session.Runtime == nil || *current.Session.Runtime != replacement ||
				current.Session.RuntimeState != "running" {
				t.Fatalf("stored session = %+v", current.Session)
			}
		})
	}
}

func TestRecordRuntimeLostPreservesKeyAndOwnerUnderExactBinding(t *testing.T) {
	store := bindingFixture(t)
	published := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='unknown',last_transition='ended',runtime_pid=42,
		runtime_start_identity='old-start',observed_provider_session_id='old-session',launch_owner_pid=7,
		launch_owner_start_identity='owner-start'`)
	editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		SELECT 'open',identity_id,id,'codex','old-session',42,'old-start',100 FROM bindings`)
	before := readClaudeLifecycleBinding(t, store, published.IdentityID)
	var identity *core.Identity
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		identity, err = tx.Identities().FindByID(before.IdentityID)
		return err
	}); err != nil || identity == nil {
		t.Fatalf("read identity: %v", err)
	}

	record := func(identity core.Identity, expected core.Binding, want bool) *core.Binding {
		t.Helper()
		var committed *core.Binding
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			var err error
			committed, err = tx.Bindings().RecordRuntimeLost(identity, expected, 800)
			requireBindingChange(t, committed != nil, err, want)
			return err
		})
		return committed
	}
	staleIdentity := *identity
	staleIdentity.Name = "Old name"
	record(staleIdentity, before, false)
	stalePane := before
	stalePane.PaneIncarnation = new("old-pane")
	record(*identity, stalePane, false)
	staleSession := before
	staleSession.Session.ProviderSessionID = new("other-session")
	record(*identity, staleSession, false)

	var closed *uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='open'").Scan(&closed); err != nil || closed != nil {
		t.Fatalf("refusals closed capture: %v (%v)", closed, err)
	}
	committed := record(*identity, before, true)
	want := before
	want.Session.RuntimeState = "ended"
	current := readClaudeLifecycleBinding(t, store, identity.ID)
	if !matchBinding(committed, &want, false) || !matchBinding(&current, &want, false) {
		t.Fatalf("lost runtime changed key or owner: returned %+v, stored %+v", committed.Session, current.Session)
	}
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='open'").Scan(&closed); err != nil || closed == nil || *closed != 800 {
		t.Fatalf("exact loss did not close capture: %v (%v)", closed, err)
	}
	record(*identity, before, false)
}

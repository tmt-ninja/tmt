package storage

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestEndLaunchRefusesSupersededRuntimeAndSettlesOnlyExactCapture(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	ctx := t.Context()
	recordRuntime := func(pid uint64, start string) core.Binding {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET runtime_state='running',last_transition='started',
			runtime_pid=?,runtime_start_identity=?,observed_provider_session_id='session',
			launch_owner_pid=600,launch_owner_start_identity='owner' WHERE id=?`, pid, start, binding.ID); err != nil {
			t.Fatal(err)
		}
		var current *core.Binding
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			current, err = tx.Bindings().FindByIdentity(bindingOwnerID)
			return err
		}); err != nil || current == nil {
			t.Fatalf("fixture binding = %+v, %v", current, err)
		}
		return *current
	}
	old := recordRuntime(601, "old-runtime")
	current := recordRuntime(601, "new-runtime") // PID reuse with a different incarnation.
	if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
		VALUES (?,'claude','claude','default','session',1)`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	for id, owner := range map[string]core.IdentityID{"matching": bindingOwnerID, "unrelated": bindingOtherID} {
		if _, err := store.db.ExecContext(ctx, `INSERT INTO capture_batches
			(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
			VALUES (?,?,?,'claude','session',601,'new-runtime',2900)`, id, owner, binding.ID); err != nil {
			t.Fatal(err)
		}
	}
	end := ports.LaunchEnd{
		Expected: old, Owner: *old.Session.LaunchOwner, Runtime: *old.Session.Runtime, ObservedAtMs: 3000,
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().EndLaunch(end)
		requireBindingChange(t, ok, err, false)
		found, err := tx.Bindings().FindByIdentity(bindingOwnerID)
		if err != nil || !matchBinding(found, &current, false) {
			t.Fatalf("stale end changed the newer binding: %+v, %v", found, err)
		}
		return nil
	})
	var before *uint64
	if err := store.db.QueryRowContext(ctx, "SELECT closed_ms FROM capture_batches WHERE id='matching'").Scan(&before); err != nil || before != nil {
		t.Fatalf("stale end closed current capture: %v, %v", before, err)
	}
	end.Expected, end.Owner, end.Runtime = current, *current.Session.LaunchOwner, *current.Session.Runtime
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().EndLaunch(end)
		requireBindingChange(t, ok, err, true)
		ok, err = tx.Bindings().EndLaunch(end)
		requireBindingChange(t, ok, err, false)
		ended, err := tx.Bindings().FindByIdentity(bindingOwnerID)
		if err != nil || ended == nil || ended.Session.RuntimeState != "ended" ||
			ended.Session.LastTransition == nil || *ended.Session.LastTransition != "ended" ||
			ended.Session.ProviderSessionID == nil || *ended.Session.ProviderSessionID != "session" {
			t.Fatalf("ended binding = %+v, %v", ended, err)
		}
		ok, err = tx.Bindings().CreateLaunchIntent(ports.LaunchIntent{
			Expected: *ended, Owner: core.ProcessIncarnation{PID: 700, StartIdentity: "next-owner"},
			Driver: core.DriverClaude, CreatedAtMs: 3100, ExpiresAtMs: 4100,
		})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	var matching, unrelated *uint64
	if err := store.db.QueryRowContext(ctx, `SELECT
		(SELECT closed_ms FROM capture_batches WHERE id='matching'),
		(SELECT closed_ms FROM capture_batches WHERE id='unrelated')`).Scan(&matching, &unrelated); err != nil || matching == nil || *matching != 3000 || unrelated != nil {
		t.Fatalf("matching and unrelated close times = %v and %v, %v", matching, unrelated, err)
	}
	var remembered string
	var channel bool
	if err := store.db.QueryRowContext(ctx, "SELECT provider_session_id,channel FROM identity_session_preferences WHERE identity_id=?",
		bindingOwnerID).Scan(&remembered, &channel); err != nil || remembered != "session" || !channel {
		t.Fatalf("end changed session preferences: %q, %t, %v", remembered, channel, err)
	}
}

func TestEndLaunchDisconnectsOnlyTheExactSharedCodexThread(t *testing.T) {
	for _, tc := range []struct {
		name, launchDriver, driver, mode, remembered, initial, wantState, wantTransition string
		wantWrite                                                                        bool
	}{
		{"exact shared thread", "codex", "codex", "shared", "thread", "running", "unknown", "resumed", true},
		{"embedded", "codex", "codex", "embedded", "thread", "running", "ended", "ended", true},
		{"other thread", "codex", "codex", "shared", "other", "running", "ended", "ended", true},
		{"other remembered provider", "codex", "claude", "shared", "thread", "running", "ended", "ended", true},
		{"other launch provider", "claude", "codex", "shared", "thread", "running", "ended", "ended", true},
		{"already ended", "codex", "codex", "shared", "thread", "ended", "ended", "resumed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parallelStorageFixture(t)
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			ctx := t.Context()
			seed := func(query string, args ...any) {
				t.Helper()
				if _, err := store.db.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			seed(`UPDATE bindings SET runtime_state=?,last_transition='resumed',runtime_pid=601,runtime_start_identity='child',
				observed_provider_session_id='thread',launch_owner_pid=600,launch_owner_start_identity='owner' WHERE id=?`, tc.initial, binding.ID)
			seed(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
				VALUES(?,?,?,?,?)`, binding.IdentityID, tc.driver, tc.driver, tc.mode, tc.remembered)
			seed(`INSERT INTO launch_observations(binding_id,preferences_fingerprint,owner_pid,owner_start,driver,
				created_at_ms,expires_at_ms,status) VALUES(?,?,600,'owner',?,1000,4000,'admitted')`,
				binding.ID, strings.Repeat("0", 64), tc.launchDriver)
			seed(`INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
				VALUES('batch',?,?,'codex','thread',601,'child',2000)`, binding.IdentityID, binding.ID)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				before, err := repo.ReadResume(binding.IdentityID)
				if err != nil || before == nil || before.PriorBinding == nil {
					t.Fatalf("read launch snapshot: %+v, %v", before, err)
				}
				expected := *before.PriorBinding
				end := ports.LaunchEnd{Expected: expected, Owner: *expected.Session.LaunchOwner, Runtime: *expected.Session.Runtime, ObservedAtMs: 2500}
				stale := end
				stale.Runtime.StartIdentity = "reused-pid"
				changed, err := repo.EndLaunch(stale)
				requireBindingChange(t, changed, err, false)
				changed, err = repo.EndLaunch(end)
				requireBindingChange(t, changed, err, tc.wantWrite)
				after, err := repo.ReadResume(binding.IdentityID)
				if err != nil || after == nil || after.PriorBinding == nil {
					t.Fatalf("read settled launch snapshot: %+v, %v", after, err)
				}
				expected.Session.RuntimeState, expected.Session.LastTransition = tc.wantState, &tc.wantTransition
				if !matchBinding(after.PriorBinding, &expected, false) ||
					after.Selected == nil || after.Selected.Driver != core.DriverName(tc.driver) ||
					after.Selected.Mode != core.ResumeRuntimeMode(tc.mode) || after.Selected.ProviderSession != tc.remembered {
					t.Fatalf("settled state = %q, binding = %+v, selection = %+v; want %+v and the same remembered selection",
						after.PriorBinding.Session.RuntimeState, after.PriorBinding, after.Selected, expected)
				}
				return nil
			})
			if tc.wantState == "unknown" {
				var closed *uint64
				var status string
				err := store.db.QueryRowContext(ctx, `SELECT (SELECT closed_ms FROM capture_batches WHERE id='batch'),
					(SELECT status FROM launch_observations WHERE binding_id=? AND owner_pid=600)`, binding.ID).Scan(&closed, &status)
				if err != nil || closed == nil || *closed != 2500 || status != "settled" {
					t.Fatalf("disconnected input and observation: closed=%v status=%q (%v)", closed, status, err)
				}
			}
		})
	}
}

func TestCanClosePaneRequiresExactEndedBindingWithoutLiveLaunch(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	ctx := t.Context()
	check := func(expected core.Binding, at uint64, want bool) {
		t.Helper()
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().CanClosePane(expected, at)
			requireBindingChange(t, ok, err, want)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(binding, 3000, false)

	var ended *core.Binding
	if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET runtime_state='ended',last_transition='ended',
		runtime_pid=601,runtime_start_identity='old-runtime',launch_owner_pid=600,launch_owner_start_identity='old-owner'
		WHERE id=?`, binding.ID); err != nil {
		t.Fatal(err)
	}
	var closedRepo ports.BindingRepo
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		closedRepo = tx.Bindings()
		var err error
		ended, err = closedRepo.FindByIdentity(bindingOwnerID)
		return err
	}); err != nil || ended == nil {
		t.Fatalf("settled binding = %+v, %v", ended, err)
	}
	if ok, err := closedRepo.CanClosePane(*ended, 3000); ok || err == nil {
		t.Fatalf("closed SQLite transaction admitted close = %t, %v", ok, err)
	}

	check(*ended, 3000, true)
	check(*ended, 0, false)
	check(*ended, core.MaxJSSafeInteger+1, false)
	wrong := *ended
	reused := *wrong.Session.Runtime
	reused.StartIdentity = "reused-runtime"
	wrong.Session.Runtime = &reused
	check(wrong, 3000, false)

	intent := ports.LaunchIntent{
		Expected: *ended, Owner: core.ProcessIncarnation{PID: 700, StartIdentity: "new-owner"},
		Driver: core.DriverClaude, CreatedAtMs: 3100, ExpiresAtMs: 4100,
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CreateLaunchIntent(intent)
		requireBindingChange(t, ok, err, true)
		return err
	})
	check(*ended, 3200, false)
	starting := func(at uint64) (owner *core.ProcessIncarnation) {
		t.Helper()
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			owner, err = tx.Bindings().FindStartingLaunch(binding.ID, at)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return owner
	}
	if owner := starting(3200); owner == nil || *owner != intent.Owner {
		t.Fatalf("start under way = %+v, want %+v", owner, intent.Owner)
	}
	if owner := starting(4100); owner != nil {
		t.Fatalf("an expired start is still under way: %+v", owner)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().ObserveLaunchActivity(ports.LaunchActivityObservation{
			Expected: *ended, Owner: intent.Owner, Runtime: core.ProcessIncarnation{PID: 701, StartIdentity: "new-runtime"},
			ProviderSession: "new-session", Transition: core.LaunchTransitionStarted, ObservedAtMs: 3300,
		})
		requireBindingChange(t, ok, err, true)
		return err
	})
	if _, err := store.db.ExecContext(ctx, "UPDATE launch_observations SET preferences_fingerprint=? WHERE binding_id=?",
		strings.Repeat("0", 64), binding.ID); err != nil {
		t.Fatal(err)
	}
	check(*ended, 4099, false)
	check(*ended, 4100, true)
}

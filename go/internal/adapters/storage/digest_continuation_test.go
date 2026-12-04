package storage

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func handOverDigestContinuation(t *testing.T, store *Storage, id core.DigestChecklistID, token core.DigestAttemptToken, state core.DigestState) {
	t.Helper()
	if _, err := store.db.ExecContext(t.Context(), `INSERT INTO focus_checklists
		(id,identity_id,attempt_token,through_sequence,state,created_at_ms,opportunity,sealed_count,settled_at_ms)
		VALUES (?,?,?,1,?,1000,'turn_boundary',1,1000)`, id, bindingOwnerID, token, state); err != nil {
		t.Fatal(err)
	}
}

func assertDigestContinuation(t *testing.T, store *Storage, wantOpen bool) {
	t.Helper()
	var open bool
	if err := store.db.QueryRowContext(t.Context(),
		"SELECT EXISTS(SELECT 1 FROM focus_checklists WHERE "+openDigestContinuation+")", bindingOwnerID).
		Scan(&open); err != nil || open != wantOpen {
		t.Fatalf("open Stop continuation = %t, %v, want %t", open, err, wantOpen)
	}
}

func currentDigestBinding(t *testing.T, store *Storage) core.Binding {
	t.Helper()
	var binding *core.Binding
	err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		binding, err = tx.Bindings().FindByIdentity(bindingOwnerID)
		return err
	})
	if err != nil || binding == nil {
		t.Fatalf("current binding = %+v, %v", binding, err)
	}
	return *binding
}

// Ports the replacement and detach assertions of the native
// a_stop_continuation_ends_with_the_provider_run_that_started_it.
func TestDigestContinuationEndsWithBindingReplacementOrDetach(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	if _, err := store.db.ExecContext(t.Context(), `UPDATE bindings SET runtime_state='running',last_transition='started',
		runtime_pid=500,runtime_start_identity='start-a',observed_provider_session_id='session-a'
		WHERE id=?`, binding.ID); err != nil {
		t.Fatal(err)
	}
	binding = currentDigestBinding(t, store)
	handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
	assertDigestContinuation(t, store, true)

	reservation := reservationFixture(bindingID2, bindingOwnerID, "%2")
	reservation.OldBindingID = &binding.ID
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().Reserve(reservation, &binding)
		requireBindingChange(t, ok, err, true)
		ok, err = tx.Bindings().Detach(binding, 2050)
		requireBindingChange(t, ok, err, false)
		return nil
	})
	assertDigestContinuation(t, store, true)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		replacement, err := tx.Bindings().Activate(reservation, &binding, 2100)
		if err != nil || replacement == nil || replacement.ID != bindingID2 {
			t.Fatalf("binding replacement = %+v, %v", replacement, err)
		}
		binding = *replacement
		return nil
	})
	assertDigestContinuation(t, store, false)

	handOverDigestContinuation(t, store, digestTestNext, digestTestNextToken, core.DigestStateDelivered)
	assertDigestContinuation(t, store, true)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().Detach(binding, 2200)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	assertDigestContinuation(t, store, false)
	for _, test := range []struct {
		id        core.DigestChecklistID
		confirmed uint64
	}{
		{digestTestChecklist, 2100},
		{digestTestNext, 2200},
	} {
		var actual uint64
		if err := store.db.QueryRowContext(t.Context(), "SELECT confirmed_at_ms FROM focus_checklists WHERE id=?", test.id).
			Scan(&actual); err != nil || actual != test.confirmed {
			t.Fatalf("continuation %s confirmation = %d, %v", test.id, actual, err)
		}
	}
}

func TestDigestContinuationEndsOnlyWhenReplacementRuntimeIsAdmitted(t *testing.T) {
	// Native a_stop_continuation_ends_with_the_provider_run_that_started_it
	// covers the next admitted process when the previous run cannot finish.
	store, intent, next := codexHookFixture(t)
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='unknown',last_transition='ended',
		runtime_pid=500,runtime_start_identity='previous-child',observed_provider_session_id='previous-thread',
		launch_owner_pid=501,launch_owner_start_identity='previous-owner' WHERE id=?`, intent.Expected.ID)
	intent.Expected = currentDigestBinding(t, store)
	createCodexHookIntent(t, store, intent)
	handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateUncertain)
	if got := admitCodexFixture(t, store, intent, *intent.Expected.Session.Runtime); got != nil {
		t.Fatalf("replayed old runtime admitted: %+v", got)
	}
	assertDigestContinuation(t, store, true)
	got := admitCodexFixture(t, store, intent, next.Runtime)
	if got == nil || got.Session.Runtime == nil || *got.Session.Runtime != next.Runtime {
		t.Fatalf("replacement runtime was not admitted: %+v", got)
	}
	assertDigestContinuation(t, store, false)
	var confirmed uint64
	err := store.db.QueryRowContext(t.Context(), "SELECT confirmed_at_ms FROM focus_checklists WHERE id=?", digestTestChecklist).Scan(&confirmed)
	if err != nil || confirmed != 2800 {
		t.Fatalf("replacement continuation confirmation = %d, %v", confirmed, err)
	}
}

// The row assertions follow native continue_session and SessionPreferences::remember.
// The native Agy pair uses the same production mutation for its own driver.
func TestClaudeContinuationFencesExactOwnedSessionAndPreferences(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, mutation string
		oldSession     *string
		nextSession    string
		wantCommit     bool
		foreignCurrent bool
		wantError      bool
	}{
		{name: "same session keeps capture and continuation", oldSession: new("old"), nextSession: "old", wantCommit: true},
		{name: "new session closes capture and continuation", oldSession: new("old"), nextSession: "next", wantCommit: true},
		{name: "first known session only closes capture", nextSession: "next", wantCommit: true},
		{name: "prior driver retained without selecting Claude", oldSession: new("old"), nextSession: "next", wantCommit: true, foreignCurrent: true},
		{name: "binding drift", mutation: "UPDATE bindings SET pane_incarnation='replaced'"},
		{name: "owner drift", mutation: "UPDATE bindings SET launch_owner_start_identity='reused'"},
		{name: "current preference drift", mutation: "UPDATE identity_session_preferences SET channel=0"},
		{name: "retained preference drift", mutation: "UPDATE identity_resume_records SET channel=1"},
		{name: "preferences error rolls back state and both closures", oldSession: new("old"), wantError: true,
			mutation: `CREATE TRIGGER fail_claude_continuation BEFORE UPDATE ON identity_session_preferences
				BEGIN SELECT RAISE(ABORT,'fixture: remember failed'); END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := piHookFixture(t)
			editResumeFixture(t, store, `UPDATE bindings SET runtime_state='unknown',last_transition='cleared',
				runtime_pid=120,runtime_start_identity='claude-child',observed_provider_session_id=?,
				launch_owner_pid=42,launch_owner_start_identity='owner'`, tc.oldSession)
			currentDriver := core.DriverClaude
			if tc.foreignCurrent {
				currentDriver = core.DriverCodex
			}
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
				runtime_mode,provider_session_id,driver_state_version,driver_state,stale_at_ms,resume_pending_at_ms,channel)
				VALUES (?,'codex',?,'default','remembered',1,'{"model":"fixture"}',10,20,1)`, bindingOwnerID, currentDriver)
			editResumeFixture(t, store, `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id,channel)
				VALUES (?,'agy','default','retained',0)`, bindingOwnerID)
			editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
				VALUES ('prior',?,?,'claude','old',120,'claude-child',100)`, bindingOwnerID, bindingID1)
			handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
			var snapshot *core.ResumeSnapshot
			if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				snapshot, err = tx.Bindings().ReadResume(bindingOwnerID)
				return err
			}); err != nil || snapshot == nil || snapshot.PriorBinding == nil {
				t.Fatalf("continuation snapshot = %+v, %v", snapshot, err)
			}
			if tc.mutation != "" {
				editResumeFixture(t, store, tc.mutation)
			}
			before := agyStartupRows(t, store)
			event := ports.ClaudeSessionContinuation{Expected: *snapshot.PriorBinding, PreferencesFence: snapshot.Fence,
				Owner: *snapshot.PriorBinding.Session.LaunchOwner, Runtime: *snapshot.PriorBinding.Session.Runtime,
				Session: "next", ObservedAtMs: 10_000}
			if tc.nextSession != "" {
				event.Session = tc.nextSession
			}
			err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				got, err := tx.Bindings().ContinueClaudeSession(event)
				if got != tc.wantCommit {
					t.Errorf("continued = %t, want %t", got, tc.wantCommit)
				}
				return err
			})
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), "fixture: remember failed") {
					t.Fatalf("continuation write error = %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			keyChanged := tc.oldSession == nil || *tc.oldSession != event.Session
			var closed *uint64
			if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='prior'").Scan(&closed); err != nil {
				t.Fatal(err)
			}
			if wantClosed := tc.wantCommit && keyChanged; (closed != nil) != wantClosed || closed != nil && *closed != event.ObservedAtMs {
				t.Fatalf("capture close = %v, want closed %t at %d", closed, wantClosed, event.ObservedAtMs)
			}
			assertDigestContinuation(t, store, !tc.wantCommit || !keyChanged || tc.oldSession == nil)
			if !tc.wantCommit {
				if agyStartupRows(t, store) != before {
					t.Fatal("refused continuation changed binding or preferences")
				}
				return
			}
			want := event.Expected
			want.Session.RuntimeState, want.Session.ProviderSessionID = "running", &event.Session
			if got := currentDigestBinding(t, store); !reflect.DeepEqual(got, want) {
				t.Fatalf("continued binding = %+v, want %+v", got, want)
			}
			var current, retained string
			if err := store.db.QueryRowContext(t.Context(), `SELECT json_array(preferred_harness,channel,remembered_harness,
				runtime_mode,provider_session_id,json(driver_state),driver_state_version,stale_at_ms,resume_pending_at_ms)
				FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).Scan(&current); err != nil {
				t.Fatal(err)
			}
			if err := store.db.QueryRowContext(t.Context(), `SELECT json_group_array(json_array(harness,provider_session_id,channel))
				FROM (SELECT harness,provider_session_id,channel FROM identity_resume_records WHERE identity_id=? ORDER BY harness)`,
				bindingOwnerID).Scan(&retained); err != nil {
				t.Fatal(err)
			}
			wantCurrent := `["codex",1,"claude","default","` + event.Session + `",{"model":"fixture"},1,null,null]`
			wantRetained := `[["agy","retained",0]]`
			if tc.foreignCurrent {
				wantCurrent = `["codex",null,"claude","default","next",null,null,null,null]`
				wantRetained = `[["agy","retained",0],["codex","remembered",1]]`
			}
			if current != wantCurrent || retained != wantRetained {
				t.Fatalf("preferences = %s / %s, want %s / %s", current, retained, wantCurrent, wantRetained)
			}
		})
	}
}

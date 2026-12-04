package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native drivers/claude/tests.rs a_compact_start_names_a_running_launch_owned_unnamed_key
// (held clear before its end, late end keeps it awaiting) and
// clear_keeps_the_binding_runtime_and_stale_end_cannot_end_the_new_session
// (the end then the start renames the key on the same runtime), through Go's
// Claude start writer and end writer.
func TestClaudeClearSwitchHoldsThenRenamesTheRunningKeyLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	published := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running', last_transition='started',
		runtime_pid=777, runtime_start_identity='runtime', observed_provider_session_id='current',
		launch_owner_pid=666, launch_owner_start_identity='owner'`)
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,driver_state_version,driver_state) VALUES (?,'claude','claude','default','current',1,'{"model":"claude-old"}')`,
		bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		SELECT 'open',identity_id,id,'claude','current',777,'runtime',100 FROM bindings`)
	runtime := core.ProcessIncarnation{PID: 777, StartIdentity: "runtime"}
	start := func(transition core.LaunchTransition, session string, want bool) core.Binding {
		t.Helper()
		expected := readClaudeLifecycleBinding(t, store, published.IdentityID)
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().ObserveLaunchActivity(ports.LaunchActivityObservation{
				Expected: expected, Owner: core.ProcessIncarnation{PID: 666, StartIdentity: "owner"}, Runtime: runtime,
				ProviderSession: session, Transition: transition, ObservedAtMs: 2600,
			})
			requireBindingChange(t, ok, err, want)
			return nil
		})
		return readClaudeLifecycleBinding(t, store, published.IdentityID)
	}
	remembered := func() string {
		t.Helper()
		var session string
		if err := store.db.QueryRowContext(t.Context(), `SELECT provider_session_id FROM identity_session_preferences
			WHERE identity_id=?`, bindingOwnerID).Scan(&session); err != nil {
			t.Fatal(err)
		}
		return session
	}

	// A clear of the same conversation is a plain transition.
	same := start(core.LaunchTransitionCleared, "current", true)
	if s := same.Session; s.RuntimeState != "running" || *s.LastTransition != "cleared" || *s.ProviderSessionID != "current" {
		t.Fatalf("same-conversation clear = %+v", s)
	}
	// A clear to another conversation before its end is held: the key stays
	// and input waits for the next session.
	held := start(core.LaunchTransitionCleared, "next", true)
	if s := held.Session; s.RuntimeState != "unknown" || *s.LastTransition != "cleared" || *s.ProviderSessionID != "current" {
		t.Fatalf("held clear = %+v", s)
	}
	if remembered() != "next" {
		t.Fatalf("held clear remembered %q", remembered())
	}
	var closed *uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='open'").Scan(&closed); err != nil || closed == nil {
		t.Fatalf("held clear left the batch open: %v, %v", closed, err)
	}
	// The late end of the old conversation keeps it awaiting.
	current := "current"
	ended, ok := held.Session.Transition(runtime, &current, core.LaunchTransitionCleared, nil)
	if !ok {
		t.Fatal("late clear end refused")
	}
	ended.RuntimeState = "unknown"
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().ObserveClaudeLifecycle(ports.ClaudeLifecycleObservation{Expected: held, Next: ended, ObservedAtMs: 2700})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	// A resume is not the matching start of a clear; the matching clear start
	// renames the key on the same runtime.
	start(core.LaunchTransitionResumed, "next", false)
	renamed := start(core.LaunchTransitionCleared, "next", true)
	if s := renamed.Session; s.RuntimeState != "running" || *s.LastTransition != "cleared" ||
		*s.ProviderSessionID != "next" || *s.Runtime != runtime {
		t.Fatalf("renamed key = %+v", s)
	}
	// After a provider end, a clear start waits for the admission step.
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='unknown', last_transition='ended'`)
	start(core.LaunchTransitionCleared, "later", false)
	// A clear never names an unnamed launch.
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running', last_transition='started', observed_provider_session_id=NULL`)
	start(core.LaunchTransitionCleared, "later", false)
}

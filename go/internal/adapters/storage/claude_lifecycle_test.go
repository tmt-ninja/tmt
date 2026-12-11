package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func readClaudeLifecycleBinding(t *testing.T, store *Storage, identity core.IdentityID) core.Binding {
	t.Helper()
	var binding *core.Binding
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		binding, err = tx.Bindings().FindByIdentity(identity)
		return err
	}); err != nil || binding == nil {
		t.Fatalf("binding = %+v: %v", binding, err)
	}
	return *binding
}

func observeClaudeLifecycleFixture(t *testing.T, store *Storage, event ports.ClaudeLifecycleObservation, want bool) {
	t.Helper()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().ObserveClaudeLifecycle(event)
		requireBindingChange(t, ok, err, want)
		return nil
	})
}

// Native commit_session and set_session_state for a Claude end: the whole
// binding fences the write, one CAS replaces the session, an open capture
// batch closes once the runtime leaves running, and a repeated end of the
// same key on the unknown runtime commits again (provider_hook_command.rs
// 2305-2390, storage/bindings/session.rs 381-445, bindings.rs 274-288).
func TestClaudeLifecycleCommitsNativeEndsUnderTheWholeBindingFence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	published := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running', last_transition='started', runtime_pid=42,
		runtime_start_identity='start-A', observed_provider_session_id='old-session', launch_owner_pid=7,
		launch_owner_start_identity='owner'`)
	editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		SELECT 'open',identity_id,id,'claude','old-session',42,'start-A',100 FROM bindings`)
	running := readClaudeLifecycleBinding(t, store, published.IdentityID)
	process := core.ProcessIncarnation{PID: 42, StartIdentity: "start-A"}
	session := "old-session"
	next, ok := running.Session.Transition(process, &session, core.LaunchTransitionEnded, nil)
	if !ok {
		t.Fatal("fixture end proposal refused")
	}

	stale := running
	stale.PanePID++
	observeClaudeLifecycleFixture(t, store, ports.ClaudeLifecycleObservation{Expected: stale, Next: next, ObservedAtMs: 500}, false)
	if got := readClaudeLifecycleBinding(t, store, published.IdentityID); got.Session.RuntimeState != "running" {
		t.Fatalf("a stale binding wrote %+v", got.Session)
	}

	observeClaudeLifecycleFixture(t, store, ports.ClaudeLifecycleObservation{Expected: running, Next: next, ObservedAtMs: 500}, true)
	ended := readClaudeLifecycleBinding(t, store, published.IdentityID)
	if s := ended.Session; s.RuntimeState != "unknown" || *s.LastTransition != "ended" || *s.Runtime != process ||
		*s.ProviderSessionID != "old-session" || *s.LaunchOwner != (core.ProcessIncarnation{PID: 7, StartIdentity: "owner"}) {
		t.Fatalf("ended session = %+v", s)
	}
	var closed *uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='open'").Scan(&closed); err != nil ||
		closed == nil || *closed != 500 {
		t.Fatalf("capture batch closed = %v, %v", closed, err)
	}

	again, ok := ended.Session.Transition(process, &session, core.LaunchTransitionEnded, nil)
	if !ok {
		t.Fatal("repeated end proposal refused")
	}
	observeClaudeLifecycleFixture(t, store, ports.ClaudeLifecycleObservation{Expected: ended, Next: again, ObservedAtMs: 600}, true)
	// The superseded read can no longer commit.
	observeClaudeLifecycleFixture(t, store, ports.ClaudeLifecycleObservation{Expected: running, Next: next, ObservedAtMs: 700}, false)
}

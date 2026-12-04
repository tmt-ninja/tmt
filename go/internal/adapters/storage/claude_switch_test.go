package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type claudeStartFixture struct {
	t        *testing.T
	store    *Storage
	identity core.IdentityID
	runtime  core.ProcessIncarnation
}

func newClaudeStartFixture(t *testing.T) claudeStartFixture {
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
	return claudeStartFixture{t: t, store: store, identity: published.IdentityID,
		runtime: core.ProcessIncarnation{PID: 777, StartIdentity: "runtime"}}
}

func (f claudeStartFixture) binding() core.Binding {
	f.t.Helper()
	return readClaudeLifecycleBinding(f.t, f.store, f.identity)
}

// start observes one launch-owned start of the fixture process against a
// fresh read, like a hook capture, and returns the binding afterwards.
func (f claudeStartFixture) start(transition core.LaunchTransition, session string, want bool) core.Binding {
	f.t.Helper()
	expected := f.binding()
	var ok bool
	writeBindingTest(f.t, f.store, func(tx ports.StoreTx) error {
		var err error
		ok, err = tx.Bindings().ObserveLaunchActivity(ports.LaunchActivityObservation{
			Expected: expected, Owner: core.ProcessIncarnation{PID: 666, StartIdentity: "owner"}, Runtime: f.runtime,
			ProviderSession: session, Transition: transition, ObservedAtMs: 2600,
		})
		return err
	})
	if ok != want {
		f.t.Fatalf("%s start of %q committed %t, want %t", transition, session, ok, want)
	}
	return f.binding()
}

// refusal is the recorded native StartRefusal document, or "".
func (f claudeStartFixture) refusal() string {
	f.t.Helper()
	var document *string
	if err := f.store.db.QueryRowContext(f.t.Context(), "SELECT runtime_start_refusal FROM bindings WHERE identity_id=?",
		bindingOwnerID).Scan(&document); err != nil {
		f.t.Fatal(err)
	}
	if document == nil {
		return ""
	}
	return *document
}

func (f claudeStartFixture) remembered() string {
	f.t.Helper()
	var session string
	if err := f.store.db.QueryRowContext(f.t.Context(), `SELECT provider_session_id FROM identity_session_preferences
		WHERE identity_id=?`, bindingOwnerID).Scan(&session); err != nil {
		f.t.Fatal(err)
	}
	return session
}

// Native drivers/claude/tests.rs a_compact_start_names_a_running_launch_owned_unnamed_key
// (a clear before its end is held, the late end keeps it awaiting) and
// clear_keeps_the_binding_runtime_and_stale_end_cannot_end_the_new_session,
// through Go's launch-owned start writer. The start after that end is not a
// running exact process, so native Learning::defer (session_learning.rs
// 637-755) only stages it and, with no open launch row, fails the hook: the
// key is not renamed and no refusal is recorded.
func TestClaudeClearSwitchHoldsThenDefersLikeNative(t *testing.T) {
	f := newClaudeStartFixture(t)
	same := f.start(core.LaunchTransitionCleared, "current", true)
	if s := same.Session; s.RuntimeState != "running" || *s.LastTransition != "cleared" || *s.ProviderSessionID != "current" {
		t.Fatalf("same-conversation clear = %+v", s)
	}
	held := f.start(core.LaunchTransitionCleared, "next", true)
	if s := held.Session; s.RuntimeState != "unknown" || *s.LastTransition != "cleared" || *s.ProviderSessionID != "current" {
		t.Fatalf("held clear = %+v", s)
	}
	if f.remembered() != "next" || f.refusal() != "" {
		t.Fatalf("held clear remembered %q, refusal %q", f.remembered(), f.refusal())
	}
	var closed *uint64
	if err := f.store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='open'").Scan(&closed); err != nil || closed == nil {
		t.Fatalf("held clear left the batch open: %v, %v", closed, err)
	}
	current := "current"
	ended, ok := held.Session.Transition(f.runtime, &current, core.LaunchTransitionCleared, nil)
	if !ok {
		t.Fatal("late clear end refused")
	}
	ended.RuntimeState = "unknown"
	observeClaudeLifecycleFixture(t, f.store, ports.ClaudeLifecycleObservation{Expected: held, Next: ended, ObservedAtMs: 2700}, true)
	before := f.binding()
	if after := f.start(core.LaunchTransitionCleared, "next", false); after.Session.ProviderSessionID == nil ||
		*after.Session.ProviderSessionID != "current" || after.Session.RuntimeState != "unknown" || f.refusal() != "" {
		t.Fatalf("deferred clear changed %+v to %+v, refusal %q", before.Session, after.Session, f.refusal())
	}
	// After a provider end, every start is deferred the same way.
	editResumeFixture(t, f.store, `UPDATE bindings SET runtime_state='unknown', last_transition='ended'`)
	for _, transition := range []core.LaunchTransition{core.LaunchTransitionStarted, core.LaunchTransitionCleared,
		core.LaunchTransitionForked, core.LaunchTransitionCompacted} {
		f.start(transition, "later", false)
	}
	if f.refusal() != "" {
		t.Fatalf("a deferred start recorded %q", f.refusal())
	}
}

// Native ClaudeObservation::propose for the running exact process: a start it
// cannot admit records admission_refused (provider_hook_command.rs
// 1750-1765), and the next committed start clears it (1767-1769).
func TestClaudeRefusedStartsRecordAdmissionRefusedLikeNative(t *testing.T) {
	f := newClaudeStartFixture(t)
	for _, refused := range []struct {
		transition core.LaunchTransition
		session    string
	}{
		{core.LaunchTransitionStarted, "other"},   // admit: a named key keeps its conversation
		{core.LaunchTransitionForked, "other"},    // admit, as above
		{core.LaunchTransitionCompacted, "other"}, // transition: not the exact key
	} {
		f.start(refused.transition, refused.session, false)
		want := `{"driver":"claude","session":"other","reason":"admission_refused","atMs":2600}`
		if got := f.refusal(); got != want {
			t.Fatalf("%s refusal = %s", refused.transition, got)
		}
		if s := f.binding().Session; s.RuntimeState != "running" || *s.ProviderSessionID != "current" || *s.LastTransition != "started" {
			t.Fatalf("%s refusal moved the key: %+v", refused.transition, s)
		}
	}
	f.start(core.LaunchTransitionCompacted, "current", true)
	if f.refusal() != "" {
		t.Fatalf("a committed start kept refusal %s", f.refusal())
	}

	// An unnamed launch is named by a fork, never by a clear.
	editResumeFixture(t, f.store, `UPDATE bindings SET last_transition='started', observed_provider_session_id=NULL`)
	f.start(core.LaunchTransitionCleared, "other", false)
	if f.refusal() == "" {
		t.Fatal("an unnamed clear recorded no refusal")
	}
	forked := f.start(core.LaunchTransitionForked, "forked", true)
	if s := forked.Session; s.RuntimeState != "running" || *s.LastTransition != "forked" || *s.ProviderSessionID != "forked" ||
		s.LaunchOwner == nil || *s.LaunchOwner != (core.ProcessIncarnation{PID: 666, StartIdentity: "owner"}) || f.refusal() != "" {
		t.Fatalf("forked launch = %+v, refusal %q", s, f.refusal())
	}
	if f.remembered() != "forked" {
		t.Fatalf("fork remembered %q", f.remembered())
	}
}

// Native propose holds a resume to another conversation of the running key
// like a clear (hold_switch), remembering the next conversation.
func TestClaudeResumeSwitchHoldsLikeNative(t *testing.T) {
	f := newClaudeStartFixture(t)
	held := f.start(core.LaunchTransitionResumed, "next", true)
	if s := held.Session; s.RuntimeState != "unknown" || *s.LastTransition != "resumed" || *s.ProviderSessionID != "current" ||
		f.remembered() != "next" || f.refusal() != "" {
		t.Fatalf("held resume = %+v, remembered %q, refusal %q", s, f.remembered(), f.refusal())
	}
}

package storage

import (
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native commit_session (provider_hook_command.rs:2360-2430) with launch
// None and fenced preferences, and record_start_refusal (:2150-2190) under
// the same fence.
func TestCommitIndependentSessionFencesStartTurnoverAndRefusal(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverCodex)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(adoption)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	commit := func(event ports.IndependentSessionCommit, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().CommitIndependentSession(event)
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	state := before.PriorBinding.Session
	started, ok := state.ProposeCodex(adoption.Runtime, adoption.ProviderSession, core.LaunchTransitionStarted, true)
	if !ok {
		t.Fatal("no Started proposal")
	}
	event := ports.IndependentSessionCommit{Expected: *before.PriorBinding, Fence: before.Fence, Next: started,
		Driver: core.DriverCodex, Mode: core.ResumeRuntimeEmbedded, ProviderSession: adoption.ProviderSession, ObservedAtMs: 2700}

	// Each fence and validation refuses with no write.
	for name, edit := range map[string]func(*ports.IndependentSessionCommit){
		"preferences fence": func(e *ports.IndependentSessionCommit) { e.Fence.Digest[0]++ },
		"binding":           func(e *ports.IndependentSessionCommit) { e.Expected.PanePID++ },
		"stored state":      func(e *ports.IndependentSessionCommit) { e.Expected.Session.RuntimeState = "unknown" },
		"mode":              func(e *ports.IndependentSessionCommit) { e.Mode = core.ResumeRuntimeDefault },
		"session":           func(e *ports.IndependentSessionCommit) { e.ProviderSession = "other" },
	} {
		wrong := event
		edit(&wrong)
		commit(wrong, false)
		if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(before, after) {
			t.Fatalf("%s mismatch wrote: %+v", name, after)
		}
	}

	// A recorded start refusal is diagnostic only, under the same fence.
	reason := ports.StartRefusalPreviousLive
	refusal := ports.IndependentSessionCommit{Expected: event.Expected, Fence: event.Fence, Driver: core.DriverCodex,
		ProviderSession: adoption.ProviderSession, Refusal: &reason, ObservedAtMs: 2650}
	stale := refusal
	stale.Fence.Digest[0]++
	commit(stale, false)
	commit(refusal, true)
	refused := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if refused.PriorBinding.Session.StartRefusal == nil || refused.Fence != before.Fence ||
		!reflect.DeepEqual(refused.Selected, before.Selected) {
		t.Fatalf("refusal = %+v", refused)
	}
	expectedRefusal := before.PriorBinding.Session
	expectedRefusal.StartRefusal = refused.PriorBinding.Session.StartRefusal
	if !reflect.DeepEqual(refused.PriorBinding.Session, expectedRefusal) {
		t.Fatalf("refusal changed the session beyond its diagnostic: %+v", refused.PriorBinding.Session)
	}

	// Started clears the refusal and remembers the session.
	event.Expected = *refused.PriorBinding
	commit(event, true)
	after := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if after.PriorBinding.Session.StartRefusal != nil || after.Selected == nil || after.Selected.Driver != core.DriverCodex ||
		after.Selected.ProviderSession != adoption.ProviderSession || after.Selected.Mode != core.ResumeRuntimeEmbedded ||
		after.PriorBinding.Session.LastTransition == nil || *after.PriorBinding.Session.LastTransition != "started" {
		t.Fatalf("started = %+v", after)
	}

	// A Codex same-runtime thread change is a Resumed turnover.
	const next = "019a0000-0000-7000-8000-0000000000aa"
	resumed, ok := after.PriorBinding.Session.ProposeCodex(adoption.Runtime, next, core.LaunchTransitionResumed, true)
	if !ok {
		t.Fatal("no Resumed proposal")
	}
	turnover := ports.IndependentSessionCommit{Expected: *after.PriorBinding, Fence: after.Fence, Next: resumed,
		Driver: core.DriverCodex, Mode: core.ResumeRuntimeEmbedded, ProviderSession: next, ObservedAtMs: 2800}
	commit(turnover, true)
	turned := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if session := turned.PriorBinding.Session; session.ProviderSessionID == nil || *session.ProviderSessionID != next ||
		session.LastTransition == nil || *session.LastTransition != "resumed" || session.RuntimeState != "running" ||
		turned.Selected == nil || turned.Selected.ProviderSession != next {
		t.Fatalf("turnover = %+v", turned)
	}
	commit(turnover, false) // the replaced state no longer matches

	// Native can_admit's Unknown fence: only the exact row with the same
	// recorded process and launch owner; running becomes unknown.
	fence := func(expected core.Binding) *core.Binding {
		t.Helper()
		var got *core.Binding
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			var err error
			got, err = tx.Bindings().FenceUnconfirmedRuntime(expected)
			return err
		})
		return got
	}
	other := *turned.PriorBinding
	other.Session.Runtime = &core.ProcessIncarnation{PID: 9, StartIdentity: "other"}
	if got := fence(other); got != nil {
		t.Fatalf("another recorded process fenced %+v", got)
	}
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(after.PriorBinding, turned.PriorBinding) {
		t.Fatal("a refused fence wrote")
	}
	fenced := fence(*turned.PriorBinding)
	want := *turned.PriorBinding
	want.Session.RuntimeState = "unknown"
	if fenced == nil || !reflect.DeepEqual(*fenced, want) {
		t.Fatalf("fenced = %+v", fenced)
	}
	if again := fence(*fenced); again == nil || !reflect.DeepEqual(*again, want) {
		t.Fatalf("an unknown row is kept as it is: %+v", again)
	}
}

package storage

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const codexFixtureThread = "dbe69285-6405-4f2b-a643-755b742f5a8e"

func codexHookFixture(t *testing.T) (*Storage, ports.LaunchIntent, ports.CodexHookObservation) {
	t.Helper()
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	intent := ports.LaunchIntent{
		Expected: binding, Driver: core.DriverCodex,
		Owner:       core.ProcessIncarnation{PID: 601, StartIdentity: "codex-owner"},
		CreatedAtMs: 2500, ExpiresAtMs: 3000,
	}
	return store, intent, ports.CodexHookObservation{
		Expected: binding, Owner: intent.Owner,
		Runtime: core.ProcessIncarnation{PID: 602, StartIdentity: "codex-child"},
		Session: codexFixtureThread, Kind: core.CodexHookStarted, Mode: core.ResumeRuntimeEmbedded,
		Model: "gpt-5.4", ObservedAtMs: 2600,
	}
}

func createCodexHookIntent(t *testing.T, store *Storage, intent ports.LaunchIntent) {
	t.Helper()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CreateLaunchIntent(intent)
		requireBindingChange(t, ok, err, true)
		return nil
	})
}

func observeCodexFixture(t *testing.T, store *Storage, event ports.CodexHookObservation, want bool) {
	t.Helper()
	before := roomFixtureCursor(t, store)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().ObserveCodexHook(event)
		requireBindingChange(t, ok, err, want)
		return nil
	})
	if after := roomFixtureCursor(t, store); !want && before != after {
		t.Fatalf("refused %s changed cursor from %d to %d", event.Kind, before, after)
	}
}

func admitCodexFixture(t *testing.T, store *Storage, intent ports.LaunchIntent, runtime core.ProcessIncarnation) *core.Binding {
	t.Helper()
	var got *core.Binding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var err error
		got, err = tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: intent, Runtime: runtime, ObservedAtMs: 2800})
		return err
	})
	return got
}

func TestCodexHookPendingLifecycleFencesForegroundAdmission(t *testing.T) {
	store, intent, started := codexHookFixture(t)
	observeCodexFixture(t, store, started, false) // No intent.
	wrongDriver := intent
	wrongDriver.Driver = core.DriverClaude
	wrongDriver.Owner.StartIdentity = "claude-owner"
	createCodexHookIntent(t, store, wrongDriver)
	wrongOwner := started
	wrongOwner.Owner = wrongDriver.Owner
	observeCodexFixture(t, store, wrongOwner, false)
	createCodexHookIntent(t, store, intent)

	editResumeFixture(t, store, "UPDATE launch_observations SET status='settled' WHERE binding_id=? AND owner_start=?", bindingID1, intent.Owner.StartIdentity)
	observeCodexFixture(t, store, started, false)
	editResumeFixture(t, store, "UPDATE launch_observations SET status='intent' WHERE binding_id=? AND owner_start=?", bindingID1, intent.Owner.StartIdentity)
	missing := started
	missing.Expected.IdentityID = "missing"
	observeCodexFixture(t, store, missing, false)

	for _, mutate := range []func(*ports.CodexHookObservation){
		func(o *ports.CodexHookObservation) { o.Kind = "" },
		func(o *ports.CodexHookObservation) { o.Kind = core.CodexHookEnded }, // No pending start.
		func(o *ports.CodexHookObservation) { o.Kind = core.CodexHookCleared },
		func(o *ports.CodexHookObservation) { o.Kind = core.CodexHookCompacted },
		func(o *ports.CodexHookObservation) { o.Kind = core.CodexHookForked },
		func(o *ports.CodexHookObservation) { o.Kind = core.CodexHookTurnStarted },
		func(o *ports.CodexHookObservation) { o.Kind = core.CodexHookTurnEnded },
		func(o *ports.CodexHookObservation) { o.Kind = core.CodexHookContinuationEnded },
		func(o *ports.CodexHookObservation) { o.Mode = core.ResumeRuntimeShared },
		func(o *ports.CodexHookObservation) { o.ObservedAtMs = 0 },
		func(o *ports.CodexHookObservation) { o.ObservedAtMs = intent.CreatedAtMs - 1 },
		func(o *ports.CodexHookObservation) { o.ObservedAtMs = intent.ExpiresAtMs },
		func(o *ports.CodexHookObservation) { o.Owner.PID = 0 },
		func(o *ports.CodexHookObservation) { o.Owner.StartIdentity = "" },
		func(o *ports.CodexHookObservation) { o.Owner.StartIdentity = "reused-owner" },
		func(o *ports.CodexHookObservation) { o.Runtime.PID = 0 },
		func(o *ports.CodexHookObservation) { o.Runtime.StartIdentity = "" },
		func(o *ports.CodexHookObservation) { o.Session = "invalid\nthread" },
		func(o *ports.CodexHookObservation) { o.Expected.PaneID = "%2" },
	} {
		candidate := started
		mutate(&candidate)
		observeCodexFixture(t, store, candidate, false)
	}

	observeCodexFixture(t, store, started, true)
	prefs := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if prefs.Selected != nil || !reflect.DeepEqual(prefs.PriorBinding, &started.Expected) {
		t.Fatalf("provisional hook published context: %+v", prefs)
	}
	stale := started
	stale.Runtime.StartIdentity = "reused-child"
	observeCodexFixture(t, store, stale, false)
	if got := admitCodexFixture(t, store, intent, stale.Runtime); got != nil {
		t.Fatalf("admitted a different child: %+v", got)
	}
	stale = started
	stale.Kind = core.CodexHookResumed
	observeCodexFixture(t, store, stale, false)
	stale = started
	stale.Kind, stale.Session = core.CodexHookEnded, "different-thread"
	observeCodexFixture(t, store, stale, false)
	stale = started
	stale.ObservedAtMs--
	observeCodexFixture(t, store, stale, false)
	before := roomFixtureCursor(t, store)
	observeCodexFixture(t, store, started, true)
	if after := roomFixtureCursor(t, store); before != after {
		t.Fatalf("replayed staged hook changed cursor from %d to %d", before, after)
	}

	admitted := admitCodexFixture(t, store, intent, started.Runtime)
	assertCodexHookBinding(t, admitted, started, "running", "started")
	prefs = resumeFixtureSnapshot(t, store, bindingOwnerID)
	if got := prefs.Selected; got == nil || got.Driver != core.DriverCodex || got.Mode != core.ResumeRuntimeEmbedded ||
		got.ProviderSession != started.Session || got.State == nil || got.State.Version != 6 || prefs.ResumeModel == nil ||
		*prefs.ResumeModel != started.Model || !strings.Contains(got.State.JSON, `"noStartupIdle":`) ||
		!strings.Contains(got.State.JSON, `"observedAtMs":2600`) || strings.Contains(got.State.JSON, `"activity":`) {
		t.Fatalf("remembered start = %+v", got)
	}
	ended := started
	ended.Expected, ended.Kind, ended.ObservedAtMs = *admitted, core.CodexHookEnded, 2900
	observeCodexFixture(t, store, ended, true)
	assertCodexHookBinding(t, resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding, ended, "unknown", "ended")
}

func TestCodexHookAdmittedLifecycleKeepsExactKeyAndOwner(t *testing.T) {
	store, intent, started := codexHookFixture(t)
	createCodexHookIntent(t, store, intent)
	admitted := admitCodexFixture(t, store, intent, started.Runtime)
	if admitted == nil || admitted.Session.ProviderSessionID != nil {
		t.Fatalf("unnamed foreground = %+v", admitted)
	}
	started.Expected, started.ObservedAtMs = *admitted, 2850
	unlearnedEnd := started
	unlearnedEnd.Kind = core.CodexHookEnded
	observeCodexFixture(t, store, unlearnedEnd, false)
	observeCodexFixture(t, store, started, true)
	initial := resumeFixtureSnapshot(t, store, bindingOwnerID)
	assertCodexHookBinding(t, initial.PriorBinding, started, "running", "started")

	ended := started
	ended.Expected, ended.Kind, ended.ObservedAtMs = *initial.PriorBinding, core.CodexHookEnded, 2900
	for _, mutate := range []func(*ports.CodexHookObservation){
		func(o *ports.CodexHookObservation) { o.Expected = started.Expected },
		func(o *ports.CodexHookObservation) { o.Owner.StartIdentity = "reused-owner" },
		func(o *ports.CodexHookObservation) { o.Runtime.StartIdentity = "reused-child" },
		func(o *ports.CodexHookObservation) { o.Session = "different-thread" },
		func(o *ports.CodexHookObservation) { o.Kind, o.Session = core.CodexHookStarted, "different-thread" },
	} {
		candidate := ended
		mutate(&candidate)
		observeCodexFixture(t, store, candidate, false)
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE identity_session_preferences SET channel=1 WHERE identity_id=?`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	observeCodexFixture(t, store, ended, false)
	if _, err := store.db.ExecContext(t.Context(), `UPDATE identity_session_preferences SET channel=NULL WHERE identity_id=?`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}

	// A capture failure must roll back the binding transition as well.
	if _, err := store.db.ExecContext(t.Context(), `INSERT INTO capture_batches
		(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		VALUES ('codex-hook-capture',?,?,'codex',?,?,?,2800)`, bindingOwnerID, bindingID1,
		started.Session, started.Runtime.PID, started.Runtime.StartIdentity); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `CREATE TRIGGER codex_capture_failure BEFORE UPDATE ON capture_batches
		BEGIN SELECT RAISE(ABORT,'fixture capture failure'); END`); err != nil {
		t.Fatal(err)
	}
	before := roomFixtureCursor(t, store)
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		changed, err := tx.Bindings().ObserveCodexHook(ended)
		if changed {
			t.Fatal("failed transaction reported a change")
		}
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "fixture capture failure") || roomFixtureCursor(t, store) != before {
		t.Fatalf("write error and rollback = %v", err)
	}
	if _, err := store.db.ExecContext(t.Context(), `DROP TRIGGER codex_capture_failure`); err != nil {
		t.Fatal(err)
	}
	observeCodexFixture(t, store, ended, true)
	boundary := resumeFixtureSnapshot(t, store, bindingOwnerID)
	assertCodexHookBinding(t, boundary.PriorBinding, ended, "unknown", "ended")
	if !reflect.DeepEqual(boundary.Selected, initial.Selected) {
		t.Fatalf("provider end rewrote remembered session: %+v", boundary.Selected)
	}
	var closed uint64
	if err := store.db.QueryRowContext(t.Context(), `SELECT closed_ms FROM capture_batches WHERE id='codex-hook-capture'`).Scan(&closed); err != nil || closed != 2900 {
		t.Fatalf("provider end capture fence = %d, %v", closed, err)
	}
	ended.Expected = *boundary.PriorBinding
	observeCodexFixture(t, store, ended, false)

	resumed := ended
	resumed.Kind, resumed.Session, resumed.ObservedAtMs, resumed.Model = core.CodexHookResumed, "another-thread", 3010, "--invalid"
	observeCodexFixture(t, store, resumed, true)
	continued := resumeFixtureSnapshot(t, store, bindingOwnerID)
	assertCodexHookBinding(t, continued.PriorBinding, resumed, "running", "resumed")
	if continued.ResumeModel == nil || *continued.ResumeModel != started.Model || continued.Selected == nil ||
		continued.Selected.State == nil || strings.Contains(continued.Selected.State.JSON, `"observed":`) {
		t.Fatalf("resume with unusable model changed prior starting model: %+v", continued)
	}
	ended.Expected, ended.ObservedAtMs = *continued.PriorBinding, 3020
	observeCodexFixture(t, store, ended, false) // Old thread with a fresh binding snapshot.
	ended.Session = resumed.Session
	observeCodexFixture(t, store, ended, true)
	unknown := resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().EndLaunch(ports.LaunchEnd{
			Expected: *unknown, Owner: ended.Owner, Runtime: ended.Runtime, ObservedAtMs: 3030,
		})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	settled := resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding
	assertCodexHookBinding(t, settled, resumed, "ended", "ended")
	resumed.Expected = *settled
	observeCodexFixture(t, store, resumed, false)
}

func TestCodexHookEarlyEndAdmitsUnknownAndKeepsTheThread(t *testing.T) {
	store, intent, started := codexHookFixture(t)
	createCodexHookIntent(t, store, intent)
	observeCodexFixture(t, store, started, true)
	ended := started
	ended.Kind, ended.ObservedAtMs = core.CodexHookEnded, 2700
	observeCodexFixture(t, store, ended, true)
	observeCodexFixture(t, store, ended, false)
	observeCodexFixture(t, store, started, false)
	got := admitCodexFixture(t, store, intent, started.Runtime)
	assertCodexHookBinding(t, got, started, "unknown", "ended")
	subsequent := started
	subsequent.Expected, subsequent.ObservedAtMs, subsequent.Session = *got, 2900, "next-thread"
	observeCodexFixture(t, store, subsequent, true)
	assertCodexHookBinding(t, resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding, subsequent, "running", "started")
}

func TestCodexHookExactResumeRefusesDifferentSavedThread(t *testing.T) {
	store, intent, observed := codexHookFixture(t)
	if _, err := store.db.ExecContext(t.Context(), `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
		VALUES (?,'codex','codex','embedded',?)`, bindingOwnerID, codexFixtureThread); err != nil {
		t.Fatal(err)
	}
	pinned := resumeFixtureSnapshot(t, store, bindingOwnerID)
	intent.Resume = &core.ResumeExpectation{
		IdentityID: bindingOwnerID, Driver: core.DriverCodex, ProviderSession: codexFixtureThread, Fence: pinned.Fence,
	}
	createCodexHookIntent(t, store, intent)
	observed.Kind = core.CodexHookResumed
	drift := observed
	drift.Session = "564b7b21-df75-4cc5-af03-454dbcab7401"
	observeCodexFixture(t, store, drift, false)
	observeCodexFixture(t, store, observed, true)
	got := admitCodexFixture(t, store, intent, observed.Runtime)
	assertCodexHookBinding(t, got, observed, "running", "resumed")
}

func assertCodexHookBinding(t *testing.T, binding *core.Binding, event ports.CodexHookObservation, state, transition string) {
	t.Helper()
	if binding == nil || binding.ID != event.Expected.ID {
		t.Fatalf("binding = %+v", binding)
	}
	session := binding.Session
	if session.RuntimeState != state || session.LastTransition == nil || *session.LastTransition != transition ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != event.Session ||
		session.Runtime == nil || *session.Runtime != event.Runtime || session.LaunchOwner == nil || *session.LaunchOwner != event.Owner {
		t.Fatalf("binding session = %+v, want %s/%s with owner %+v, runtime %+v, thread %q",
			session, state, transition, event.Owner, event.Runtime, event.Session)
	}
}

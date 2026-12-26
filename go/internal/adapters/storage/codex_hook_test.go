package storage

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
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
	handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
	unlearnedEnd := started
	unlearnedEnd.Kind = core.CodexHookEnded
	observeCodexFixture(t, store, unlearnedEnd, false)
	observeCodexFixture(t, store, started, true)
	assertDigestContinuation(t, store, true) // Late session disclosure is the same run.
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
	assertDigestContinuation(t, store, true)
	if _, err := store.db.ExecContext(t.Context(), `DROP TRIGGER codex_capture_failure`); err != nil {
		t.Fatal(err)
	}
	observeCodexFixture(t, store, ended, true)
	assertDigestContinuation(t, store, false)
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
	observeCodexFixture(t, store, ended, true) // Native set_state matches the unchanged ended row.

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

// GO2-23: native learns a resumed Codex hook that names another thread
// (TestCodexResumeHookForAnotherThreadMatchesNative pairs it end to end); the
// launch row carries only the preferences fingerprint, not the saved thread.
func TestCodexHookExactResumeLearnsDifferentThreadLikeNative(t *testing.T) {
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
	// The foreground admits first; the resumed hook then names another thread.
	admitted := admitCodexFixture(t, store, intent, observed.Runtime)
	other := observed
	other.Expected, other.Session = *admitted, "564b7b21-df75-4cc5-af03-454dbcab7401"
	observeCodexFixture(t, store, other, true)
	var got *core.Binding
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		got, err = tx.Bindings().FindByIdentity(bindingOwnerID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertCodexHookBinding(t, got, other, "running", "resumed")
	if snapshot := resumeFixtureSnapshot(t, store, bindingOwnerID); snapshot.Selected == nil ||
		snapshot.Selected.ProviderSession != other.Session {
		t.Fatalf("remembered after the foreign thread = %+v", snapshot.Selected)
	}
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

func TestCodexHookEmbeddedTransitionsFenceThreadChanges(t *testing.T) {
	store, intent, event := codexHookFixture(t)
	const original = `{"model":"saved-model",
		"usage":{"tokens":150,"windowTokens":1000,"observedAtMs":2400},
		"activity":{"session":"dbe69285-6405-4f2b-a643-755b742f5a8e","pid":602,"start":"codex-child","state":"working","turn":"turn","sinceMs":2300,"lastActivityMs":2400},
		"consumption":{"value":{"inputTokens":3,"outputTokens":2,"cachedInputTokens":1,"epoch":"a0be3c52-44c8-44e5-922b-44a0201a9715","sequence":1,"observedAtMs":2400,"complete":true,"gap":false}}}`
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state,driver_state_version)
		VALUES (?,'codex','codex','embedded',?,?,4)`, bindingOwnerID, event.Session, original)
	createCodexHookIntent(t, store, intent)
	admitted := admitCodexFixture(t, store, intent, event.Runtime)
	if admitted == nil || admitted.Session.ProviderSessionID != nil {
		t.Fatalf("unnamed launch = %+v", admitted)
	}

	event.Kind, event.ObservedAtMs, event.Model = core.CodexHookCompacted, 2850, ""
	event.Expected = *admitted
	drifted := event
	drifted.Runtime.StartIdentity = "reused-child"
	observeCodexFixture(t, store, drifted, false)
	observeCodexFixture(t, store, event, true)
	got := resumeFixtureSnapshot(t, store, bindingOwnerID)
	assertCodexHookBinding(t, got.PriorBinding, event, "running", "compacted")
	prior := readDriverState(&core.ResumeDriverState{Version: 4, JSON: original})
	if got.Selected == nil || got.Selected.State == nil || got.Selected.State.Version != 4 {
		t.Fatalf("compacted driver state = %+v", got.Selected)
	}
	compacted := readDriverState(got.Selected.State)
	if compacted == nil || compacted.model == nil || *compacted.model != "saved-model" ||
		!reflect.DeepEqual(compacted.activity, prior.activity) || string(compacted.consumption) != string(prior.consumption) ||
		strings.Contains(got.Selected.State.JSON, `"usage":`) {
		t.Fatalf("compaction did not preserve turn and counters independently of context usage: %s", got.Selected.State.JSON)
	}

	event.Expected, event.ObservedAtMs = *got.PriorBinding, 2860
	handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateUncertain)
	observeCodexFixture(t, store, event, true) // Compact the same named running thread.
	other := event
	other.Session, other.ObservedAtMs = "different-thread", 2870
	observeCodexFixture(t, store, other, false)
	other.Kind = core.CodexHookForked
	observeCodexFixture(t, store, other, false)
	assertDigestContinuation(t, store, true)
	other.Kind = core.CodexHookCleared
	observeCodexFixture(t, store, other, true)
	assertDigestContinuation(t, store, false)
	cleared := resumeFixtureSnapshot(t, store, bindingOwnerID)
	assertCodexHookBinding(t, cleared.PriorBinding, other, "running", "cleared")
	if state := readDriverState(cleared.Selected.State); state == nil || state.consumption != nil {
		t.Fatalf("clear retained the previous thread's consumption: %+v", state)
	}

	event.Expected, event.Kind, event.ObservedAtMs = *cleared.PriorBinding, core.CodexHookEnded, 2880
	observeCodexFixture(t, store, event, false) // Stale end for the old thread.
	event.Session = other.Session
	observeCodexFixture(t, store, event, true)
	ended := resumeFixtureSnapshot(t, store, bindingOwnerID)
	event.Expected, event.Kind, event.ObservedAtMs = *ended.PriorBinding, core.CodexHookCompacted, 2890
	observeCodexFixture(t, store, event, false)
	event.Kind, event.Session = core.CodexHookForked, "fork-after-end"
	observeCodexFixture(t, store, event, true)
	assertCodexHookBinding(t, resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding, event, "running", "forked")
}

func TestCodexHookEmbeddedTransitionsAdmitExactProvisionalKey(t *testing.T) {
	for _, kind := range []core.CodexHookKind{core.CodexHookCleared, core.CodexHookCompacted, core.CodexHookForked} {
		t.Run(string(kind), func(t *testing.T) {
			store, intent, event := codexHookFixture(t)
			createCodexHookIntent(t, store, intent)
			event.Kind = kind
			observeCodexFixture(t, store, event, true)
			before := roomFixtureCursor(t, store)
			observeCodexFixture(t, store, event, true)
			if roomFixtureCursor(t, store) != before {
				t.Fatal("exact replay changed the staged observation")
			}
			drifted := event
			drifted.Session = "unverified-thread"
			observeCodexFixture(t, store, drifted, false)
			admitted := admitCodexFixture(t, store, intent, event.Runtime)
			assertCodexHookBinding(t, admitted, event, "running", string(kind))
		})
	}
}

func TestCodexCompactionFitsBoundedDriverState(t *testing.T) {
	event := ports.CodexHookObservation{
		Session: codexFixtureThread, Runtime: core.ProcessIncarnation{PID: 602, StartIdentity: "codex-child"},
	}
	// Inflate optional evidence to exercise the serialized byte budget.
	// Startup suppression and model observation yield before the counters.
	document := map[string]json.RawMessage{
		"model":    json.RawMessage(`"model"`),
		"observed": json.RawMessage(`{"model":"new","observedAtMs":2600}`),
	}
	base := `{"value":{"inputTokens":3,"outputTokens":2,"cachedInputTokens":1,"complete":true,"gap":false}}`
	previous := &decodedDriverState{
		consumption: []byte(strings.Replace(base, `"gap":false`, `"gap":false,"rateLimits":{"windows":["`+strings.Repeat("x", 3870)+`"]}`, 1)),
	}
	got, version, err := codexCompactedDocument(document, previous, event)
	if err != nil || version != 5 || len(got) > 4096 || !strings.Contains(got, `"rateLimits":`) ||
		strings.Contains(got, `"noStartupIdle":`) {
		t.Fatalf("bounded compaction version=%d size=%d error=%v", version, len(got), err)
	}
	previous.consumption = []byte(strings.Replace(base, `"gap":false`, `"gap":false,"rateLimits":{"windows":["`+strings.Repeat("x", 4080)+`"]}`, 1))
	got, version, err = codexCompactedDocument(document, previous, event)
	if err != nil || version != 4 || len(got) > 4096 || !strings.Contains(got, `"inputTokens":3`) ||
		strings.Contains(got, `"rateLimits":`) || strings.Contains(got, `"observed":`) {
		t.Fatalf("bounded compaction fallback version=%d size=%d error=%v", version, len(got), err)
	}
}

func TestCodexHookSharedLeaseKeepsForegroundAndThread(t *testing.T) {
	admitChannel := func(t *testing.T, enabled bool) (*Storage, ports.CodexHookObservation) {
		t.Helper()
		store, intent, event := codexHookFixture(t)
		event.Mode = core.ResumeRuntimeShared
		createCodexHookIntent(t, store, intent)
		observeCodexFixture(t, store, event, false) // Cannot stage from a channel callback.

		var admitted *core.Binding
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			var err error
			admitted, err = tx.Bindings().AdmitLaunch(ports.LaunchAdmission{
				Intent: intent, Runtime: event.Runtime, ObservedAtMs: 2800,
				LeaseSession: event.Session, Channel: &enabled,
			})
			return err
		})
		assertCodexHookBinding(t, admitted, event, "running", "started")
		event.Expected, event.ObservedAtMs = *admitted, 2850
		return store, event
	}
	t.Run("verified lease independent of saved preference", func(t *testing.T) {
		store, event := admitChannel(t, false)
		observeCodexFixture(t, store, event, true)
		started := resumeFixtureSnapshot(t, store, bindingOwnerID)
		if started.Selected == nil || started.Selected.Channel == nil || *started.Selected.Channel {
			t.Fatalf("verified channel startup rewrote the saved preference: %+v", started.Selected)
		}
	})
	store, event := admitChannel(t, true)
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET channel=0 WHERE identity_id=?`, bindingOwnerID)
	observeCodexFixture(t, store, event, false)
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET channel=1 WHERE identity_id=?`, bindingOwnerID)
	ready := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if ready.Selected != nil {
		t.Fatalf("lease invented a remembered session: %+v", ready.Selected)
	}

	for _, mutate := range []func(*ports.CodexHookObservation){
		func(o *ports.CodexHookObservation) { o.Kind = core.CodexHookForked },
		func(o *ports.CodexHookObservation) { o.Kind = core.CodexHookTurnStarted },
		func(o *ports.CodexHookObservation) { o.Session = "different-thread" },
		func(o *ports.CodexHookObservation) { o.Owner.StartIdentity = "reused-owner" },
		func(o *ports.CodexHookObservation) { o.Runtime.StartIdentity = "reused-foreground" },
		func(o *ports.CodexHookObservation) { o.Runtime.PID++ },
		func(o *ports.CodexHookObservation) { o.Expected.PaneID = "%2" },
	} {
		drifted := event
		mutate(&drifted)
		observeCodexFixture(t, store, drifted, false)
	}
	observeCodexFixture(t, store, event, true)
	started := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if !reflect.DeepEqual(started.PriorBinding, &event.Expected) || started.Selected == nil ||
		started.Selected.Mode != core.ResumeRuntimeShared || started.Selected.Channel == nil || !*started.Selected.Channel ||
		started.Selected.State == nil || !strings.Contains(started.Selected.State.JSON, `"observedAtMs":2850`) {
		t.Fatalf("shared startup lost exact admission or model evidence: %+v", started)
	}

	for _, kind := range []core.CodexHookKind{core.CodexHookResumed, core.CodexHookCleared, core.CodexHookCompacted} {
		event.Kind = kind
		event.ObservedAtMs++
		observeCodexFixture(t, store, event, true)
		event.Expected = *resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding
		assertCodexHookBinding(t, &event.Expected, event, "running", string(kind))
	}
	previous := event.Expected
	event.Kind, event.Model = core.CodexHookStarted, ""
	event.ObservedAtMs++
	observeCodexFixture(t, store, event, true)
	after := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if !reflect.DeepEqual(after.PriorBinding, &previous) || after.ResumeModel == nil || *after.ResumeModel != "gpt-5.4" ||
		after.Selected.State == nil || strings.Contains(after.Selected.State.JSON, `"observed":`) {
		t.Fatalf("shared restart changed the compacted binding or kept stale observation: %+v", after)
	}
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET channel=0 WHERE identity_id=?`, bindingOwnerID)
	beforeEnd := resumeFixtureSnapshot(t, store, bindingOwnerID)
	event.Kind = core.CodexHookEnded
	event.ObservedAtMs++
	observeCodexFixture(t, store, event, true)
	ended := resumeFixtureSnapshot(t, store, bindingOwnerID)
	assertCodexHookBinding(t, ended.PriorBinding, event, "unknown", "ended")
	if !reflect.DeepEqual(ended.Selected, beforeEnd.Selected) {
		t.Fatal("shared end changed remembered preferences")
	}
	event.Expected = *ended.PriorBinding
	for _, kind := range []core.CodexHookKind{
		core.CodexHookStarted, core.CodexHookResumed, core.CodexHookCleared, core.CodexHookCompacted,
		core.CodexHookForked, core.CodexHookEnded,
	} {
		event.Kind = kind
		observeCodexFixture(t, store, event, false) // The lease cannot reopen a settled thread.
	}
}

func TestIndependentCodexLifecycleFencesStartAndClosesTheExactBatch(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverCodex)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(adoption)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	binding = *resumeFixtureSnapshot(t, store, binding.IdentityID).PriorBinding
	observeCodexFixture(t, store, ports.CodexHookObservation{Expected: binding, Runtime: adoption.Runtime,
		Session: adoption.ProviderSession, Mode: core.ResumeRuntimeEmbedded, Kind: core.CodexHookTurnStarted,
		Turn: "exact-turn", ObservedAtMs: 2600}, true)
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	event := ports.IndependentCodexLifecycle{Expected: *before.PriorBinding, Fence: before.Fence, Runtime: adoption.Runtime,
		ProviderSession: adoption.ProviderSession, Transition: core.LaunchTransitionStarted, Model: new("codex-test"), ObservedAtMs: 2700}
	observe := func(event ports.IndependentCodexLifecycle, want bool) {
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().ObserveIndependentCodexLifecycle(event)
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	stale := event
	stale.Fence.Digest[0]++
	observe(stale, false)
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(before, after) {
		t.Fatal("stale startup changed the recorded binding or preferences")
	}
	observe(event, true)
	started := resumeFixtureSnapshot(t, store, binding.IdentityID)
	state := readDriverState(started.Selected.State)
	if state == nil || state.activity != nil || started.PreferredDriver == nil || *started.PreferredDriver != core.DriverCodex ||
		started.ResumeModel == nil || *started.ResumeModel != "codex-test" {
		t.Fatalf("independent started state = %+v", started)
	}
	var closed *uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE provider_turn='exact-turn'").Scan(&closed); err != nil || closed != nil {
		t.Fatalf("same-key startup closed the batch: %v (%v)", closed, err)
	}
	event.Expected, event.Transition, event.ObservedAtMs = *started.PriorBinding, core.LaunchTransitionEnded, 2800
	observe(event, true)
	ended := resumeFixtureSnapshot(t, store, binding.IdentityID)
	if ended.PriorBinding.Session.RuntimeState != "unknown" || ended.PriorBinding.Session.LastTransition == nil ||
		*ended.PriorBinding.Session.LastTransition != "ended" || !reflect.DeepEqual(ended.Selected, started.Selected) {
		t.Fatalf("independent ended state = %+v", ended)
	}
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE provider_turn='exact-turn'").Scan(&closed); err != nil ||
		closed == nil || *closed != event.ObservedAtMs {
		t.Fatalf("same-key end failed to close the batch: %v (%v)", closed, err)
	}
}

func TestIndependentCodexPromptWriterKeepsRepeatAndTurnlessReadOnly(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverCodex)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(adoption)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	binding = *resumeFixtureSnapshot(t, store, binding.IdentityID).PriorBinding
	event := ports.CodexHookObservation{Expected: binding, Runtime: adoption.Runtime, Session: adoption.ProviderSession,
		Mode: core.ResumeRuntimeEmbedded, Kind: core.CodexHookTurnStarted, Turn: "turn", ObservedAtMs: 2600}
	observeCodexFixture(t, store, event, true)
	cursor := roomFixtureCursor(t, store)
	event.ObservedAtMs++
	observeCodexFixture(t, store, event, true)
	event.Turn = ""
	observeCodexFixture(t, store, event, true)
	event.Session = "foreign"
	observeCodexFixture(t, store, event, false)
	if roomFixtureCursor(t, store) != cursor {
		t.Fatal("repeat, turnless or foreign prompt changed durable state")
	}
}

func TestCorrelatedPromptReleasesOvertakenCapturesAndDoesNotRebind(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	const session = "current-thread"
	now := uint64(core.DeliveryTurnWindowMs + 12_000)
	for index, id := range []string{"older", "other-session", "expired", "current", "answered", "no-answer", "typed-first", "typed-second"} {
		seedPiPromptRequest(t, store, id, "Ship it!\r\nkeep going", 10_000+uint64(index))
	}
	editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state,bound_session,bound_turn,bound_at_ms)
		VALUES ('older',10000,'bound',?,'earlier',?),('other-session',10000,'bound','foreign','earlier',?),
			('expired',10000,'bound',?,'expired-turn',10000),('current',10000,'bound',?,'current-turn',?)`,
		session, now-100, now-100, session, session, now-100)
	editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state,bound_session,bound_turn,bound_at_ms,
		answer_text,answer_truncated,answer_provider,answer_ended_ms,settled_at_ms)
		VALUES ('answered',10000,'answered',?,'answered-turn',10000,'answer',0,'codex',10100,10100)`, session)
	editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state,bound_session,bound_turn,bound_at_ms,settled_at_ms)
		VALUES ('no-answer',10000,'no_answer',?,'closed-turn',10000,10100)`, session)
	editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state)
		VALUES ('typed-first',?,'pending'),('typed-second',?,'pending')`, now-2, now-1)
	bind := func(turn string, want bool) {
		t.Helper()
		if err := store.transact(t.Context(), false, func(r records) error {
			bound, err := bindPassthroughPrompt(r, core.DriverCodex, bindingOwnerID, session, &turn, "Ship it！\nkeep going", now)
			requireBindingChange(t, bound, err, want)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	bind("current-turn", false)
	var earlier, current int
	if err := store.db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM request_passthrough WHERE request_id IN ('older','other-session','expired')
			AND state='no_answer' AND settled_at_ms=?),
		(SELECT count(*) FROM request_passthrough WHERE request_id='current' AND state='bound')`, now).Scan(&earlier, &current); err != nil ||
		earlier != 3 || current != 1 {
		t.Fatalf("released %d earlier captures, retained %d matching live turns (%v)", earlier, current, err)
	}
	bind("answered-turn", false)
	bind("closed-turn", false)
	bind("new-turn", true)
	bind("new-turn", false)
	var got string
	if err := store.db.QueryRowContext(t.Context(), `SELECT json_group_array(json_array(state,bound_turn))
		FROM (SELECT state,bound_turn FROM request_passthrough WHERE request_id LIKE 'typed-%' ORDER BY request_id)`).Scan(&got); err != nil ||
		got != `[["bound","new-turn"],["pending",null]]` {
		t.Fatalf("matching captures = %s (%v)", got, err)
	}
}

func TestCodexCorrelatedTurnStartAndCaptureShareTheLaunchFence(t *testing.T) {
	for _, mode := range []core.ResumeRuntimeMode{core.ResumeRuntimeEmbedded, core.ResumeRuntimeShared} {
		t.Run(string(mode), func(t *testing.T) {
			store, intent, event := codexHookFixture(t)
			event.Mode = mode
			createCodexHookIntent(t, store, intent)
			turn := event
			turn.Kind, turn.Turn = core.CodexHookTurnStarted, "turn-one"
			observeCodexFixture(t, store, turn, false) // Provider activity cannot stage a launch.

			var admitted *core.Binding
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				var err error
				admission := ports.LaunchAdmission{Intent: intent, Runtime: event.Runtime, ObservedAtMs: 2800}
				if mode == core.ResumeRuntimeShared {
					admission.LeaseSession = event.Session
				}
				admitted, err = tx.Bindings().AdmitLaunch(admission)
				return err
			})
			if admitted == nil {
				t.Fatal("foreground admission failed")
			}
			turn.Expected, turn.ObservedAtMs = *admitted, 2850
			observeCodexFixture(t, store, turn, false) // No remembered session yet.
			event.Expected, event.ObservedAtMs = *admitted, 2850
			observeCodexFixture(t, store, event, true)
			started := resumeFixtureSnapshot(t, store, bindingOwnerID)
			turn.Expected, turn.ObservedAtMs, turn.Model = *started.PriorBinding, 2860, "turn-model"
			turn.Prompt = new("private typed input")
			seedPiPromptRequest(t, store, "typed-codex", *turn.Prompt, 2855)
			editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state)
				VALUES ('typed-codex',2855,'pending')`)

			for _, mutate := range []func(*ports.CodexHookObservation){
				func(o *ports.CodexHookObservation) { o.Turn = "" },
				func(o *ports.CodexHookObservation) { o.Session = "stale-thread" },
				func(o *ports.CodexHookObservation) { o.Runtime.StartIdentity = "stale-runtime" },
				func(o *ports.CodexHookObservation) { o.Owner.StartIdentity = "stale-owner" },
			} {
				drifted := turn
				mutate(&drifted)
				observeCodexFixture(t, store, drifted, false)
			}
			editResumeFixture(t, store, `CREATE TRIGGER fail_codex_input BEFORE INSERT ON capture_entries
				BEGIN SELECT RAISE(ABORT,'fixture input error'); END`)
			err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveCodexHook(turn)
				if ok {
					t.Fatal("faulted correlated prompt reported a commit")
				}
				return err
			})
			if err == nil || !strings.Contains(err.Error(), "fixture input error") {
				t.Fatalf("faulted correlated prompt = %v", err)
			}
			if rolledBack := resumeFixtureSnapshot(t, store, bindingOwnerID); !reflect.DeepEqual(rolledBack, started) {
				t.Fatalf("faulted correlated prompt changed activity: %+v", rolledBack)
			}
			editResumeFixture(t, store, "DROP TRIGGER fail_codex_input")
			if mode == core.ResumeRuntimeEmbedded {
				start := turn
				start.Prompt = nil
				observeCodexFixture(t, store, start, true)
				input := turn
				input.RunnerInput = true
				stale := input
				stale.Turn = "old"
				observeCodexFixture(t, store, stale, false)
				observeCodexFixture(t, store, input, true)
				observeCodexFixture(t, store, input, false)
			}
			observeCodexFixture(t, store, turn, true)
			var attached int
			if err := store.db.QueryRowContext(t.Context(), `SELECT count(*) FROM capture_entries e
				JOIN capture_batches b ON b.id=e.batch_id JOIN request_passthrough p ON p.request_id=e.request_id
				WHERE e.kind='input' AND p.request_id='typed-codex' AND p.state='bound'
					AND p.bound_turn=? AND b.provider_turn=p.bound_turn AND b.closed_ms IS NULL`, turn.Turn).Scan(&attached); err != nil || attached != 1 {
				t.Fatalf("correlated input attachment = %d (%v)", attached, err)
			}
			working := resumeFixtureSnapshot(t, store, bindingOwnerID)
			workingState := readDriverState(working.Selected.State)
			if workingState == nil || workingState.activity == nil || workingState.activity.State != "working" ||
				!equalOptionalText(workingState.activity.Turn, &turn.Turn) || workingState.activity.LastActivityMs != 2860 ||
				working.ResumeModel == nil || *working.ResumeModel != event.Model ||
				!strings.Contains(working.Selected.State.JSON, `"model":"turn-model"`) ||
				!reflect.DeepEqual(working.PriorBinding, started.PriorBinding) {
				t.Fatalf("working state = %+v; binding = %+v", working.Selected, working.PriorBinding)
			}
			replay := turn
			replay.ObservedAtMs++
			replay.Usage = &core.PromptUsageSample{
				Locator: new("private-replay.jsonl"), ObservedAtMs: replay.ObservedAtMs,
				Reading: hookUsageReading(1, replay.ObservedAtMs, core.UsageTokens{InputTokens: 9}),
			}
			observeCodexFixture(t, store, replay, true)
			stale := turn
			stale.Turn, stale.ObservedAtMs = "different-turn", 2859
			observeCodexFixture(t, store, stale, true)
			if after := resumeFixtureSnapshot(t, store, bindingOwnerID); !reflect.DeepEqual(after, working) {
				t.Fatalf("repeat and older prompts changed the launched snapshot: %+v", after)
			}
			var facts string
			if err := store.db.QueryRowContext(t.Context(), `SELECT json_array(
				(SELECT count(*) FROM capture_batches), (SELECT count(*) FROM capture_entries),
				(SELECT count(*) FROM consumption_sources), (SELECT count(*) FROM consumption_buckets))`).Scan(&facts); err != nil ||
				facts != "[1,1,0,0]" {
				t.Fatalf("repeat and older prompts changed the batches or recorded usage: %s (%v)", facts, err)
			}

			prepare := func(at uint64, continued, interrupted bool) *core.HookCaptureEvent {
				t.Helper()
				var final *core.HookFinalText
				if mode == core.ResumeRuntimeEmbedded && !continued && !interrupted {
					final = &core.HookFinalText{Text: "stored final", OriginalBytes: 12}
				}
				capture, err := store.PrepareHookCapture(t.Context(), ports.HookCapturePreparation{
					Final:    final,
					Expected: turn.Expected, Owner: turn.Owner, Runtime: turn.Runtime, Driver: core.DriverCodex,
					ProviderSession: turn.Session, Turn: &turn.Turn,
					Continuation: continued, Interrupted: interrupted, ObservedAtMs: at,
				})
				if err != nil || capture == nil || capture.Capture == nil || capture.Capture.Batch == nil ||
					capture.Capture.Provisional || capture.Capture.Admitted != core.HookCaptureCommitted {
					t.Fatalf("prepared exact capture = %+v, %v", capture, err)
				}
				return capture
			}
			commit := func(capture *core.HookCaptureEvent) {
				t.Helper()
				receipt, err := store.CommitCapture(t.Context(), *capture)
				if err != nil || receipt.Outcome != core.HookCaptureCommitted {
					t.Fatalf("capture receipt = %+v, %v", receipt, err)
				}
			}
			finished := prepare(2870, false, false)
			commit(finished)
			if mode == core.ResumeRuntimeEmbedded {
				var answer string
				if err := store.db.QueryRowContext(t.Context(), `SELECT answer_text FROM request_passthrough WHERE request_id='typed-codex' AND state='answered'`).Scan(&answer); err != nil || answer != "stored final" {
					t.Fatalf("recorded reply = %q, %v", answer, err)
				}
				late := turn
				late.RunnerInput = true
				late.ObservedAtMs = 2871
				observeCodexFixture(t, store, late, false)
			}
			idle := resumeFixtureSnapshot(t, store, bindingOwnerID)
			if state := readDriverState(idle.Selected.State); state == nil || state.activity == nil ||
				state.activity.State != "idle" || state.activity.LastActivityMs != 2870 {
				t.Fatalf("end activity state = %+v", idle.Selected.State)
			}
			commit(prepare(2880, true, false))

			turn.Turn, turn.ObservedAtMs = "turn-two", 2890
			observeCodexFixture(t, store, turn, true) // Both end paths advanced the fence.
			var closed uint64
			if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id=?",
				*finished.Capture.Batch).Scan(&closed); err != nil || closed != 2890 {
				t.Fatalf("previous capture batch = %d, %v", closed, err)
			}

			interrupted := prepare(2900, false, true)
			editResumeFixture(t, store, `UPDATE identity_session_preferences SET channel=1 WHERE identity_id=?`, bindingOwnerID)
			if receipt, err := store.CommitCapture(t.Context(), *interrupted); err != nil || receipt.Outcome != core.HookCaptureNotApplicable {
				t.Fatalf("channel changed after preparation: %+v %v", receipt, err)
			}
			turn.Turn, turn.ObservedAtMs = "turn-three", 2910
			observeCodexFixture(t, store, turn, false) // Capture did not bless the independent preference change.
		})
	}
}

// GO2-23: the resumed hook for another thread may land before the foreground
// admission; native admission learns the staged thread (preferences_match
// only), so the admitted key is that thread.
func TestCodexHookStagedForeignThreadIsAdmittedLikeNative(t *testing.T) {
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
	other := observed
	other.Kind, other.Session = core.CodexHookResumed, "564b7b21-df75-4cc5-af03-454dbcab7401"
	observeCodexFixture(t, store, other, true)
	got := admitCodexFixture(t, store, intent, other.Runtime)
	assertCodexHookBinding(t, got, other, "running", "resumed")
	if snapshot := resumeFixtureSnapshot(t, store, bindingOwnerID); snapshot.Selected == nil ||
		snapshot.Selected.ProviderSession != other.Session {
		t.Fatalf("remembered after the staged foreign thread = %+v", snapshot.Selected)
	}
}

func TestCodexSelectionAcrossUsageWrites(t *testing.T) {
	for _, name := range []string{"usage only", "channel changed", "legacy batch"} {
		t.Run(name, func(t *testing.T) {
			store, intent, event := codexHookFixture(t)
			createCodexHookIntent(t, store, intent)
			observeCodexFixture(t, store, event, true)
			admitted := admitCodexFixture(t, store, intent, event.Runtime)
			if admitted == nil {
				t.Fatal("launch not admitted")
			}
			event.Expected = *admitted
			event.Kind = core.CodexHookTurnStarted
			sample := func(at uint64) {
				t.Helper()
				target, err := store.ReadRuntimeUsageTarget(t.Context(), bindingOwnerID)
				if err != nil || target == nil || target.State == nil {
					t.Fatalf("read usage: %+v %v", target, err)
				}
				next := *target.State
				var doc map[string]json.RawMessage
				if err := json.Unmarshal([]byte(next.JSON), &doc); err != nil {
					t.Fatal(err)
				}
				doc["usage"] = json.RawMessage(`{"tokens":1,"windowTokens":100,"observedAtMs":` + strconv.FormatUint(at, 10) + `}`)
				next.JSON, err = encodeDriverState(doc)
				if err != nil {
					t.Fatal(err)
				}
				if ok, err := store.CommitRuntimeUsage(t.Context(), core.RuntimeUsageObservation{Expected: *target, NextState: &next, ObservedAtMs: at}); err != nil || !ok {
					t.Fatalf("usage commit %t %v", ok, err)
				}
			}
			for i, turn := range []string{"first", "second"} {
				driver, err := NewRequestService(store, &requestClock{ms: 2840}).ReplyCapturingDriver(t.Context(), bindingOwnerID)
				if err != nil || driver != core.DriverCodex {
					t.Fatalf("before %s talk: driver=%q err=%v", turn, driver, err)
				}
				event.Turn, event.Prompt, event.ObservedAtMs = turn, &turn, 2850+uint64(i)*50
				seedPiPromptRequest(t, store, turn, turn, event.ObservedAtMs-1)
				editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state,prompt_text,records_reply) VALUES (?,?,'pending',?,1)`, turn, event.ObservedAtMs-1, turn)
				observeCodexFixture(t, store, event, true)
				switch name {
				case "channel changed":
					editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=1 WHERE identity_id=?", bindingOwnerID)
				case "legacy batch":
					editResumeFixture(t, store, "UPDATE capture_batches SET closed_ms=2851 WHERE closed_ms IS NULL")
					editResumeFixture(t, store, `INSERT INTO capture_batches
						(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,provider_turn,created_ms)
						SELECT '03aa3566-b560-46bb-b929-68490b91926d',identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,provider_turn,created_ms
						FROM capture_batches WHERE closed_ms=2851`)
				default:
					if i == 0 {
						sample(2851)
					}
				}
				capture, err := store.PrepareHookCapture(t.Context(), ports.HookCapturePreparation{
					Expected: event.Expected, Owner: event.Owner, Runtime: event.Runtime, Driver: core.DriverCodex,
					ProviderSession: event.Session, Turn: &turn, ObservedAtMs: event.ObservedAtMs + 5, Final: &core.HookFinalText{Text: turn, OriginalBytes: uint64(len(turn))}})
				if err != nil {
					t.Fatal(err)
				}
				if name != "usage only" {
					if capture != nil {
						t.Fatal("unverified batch admitted Stop")
					}
					driver, err = NewRequestService(store, &requestClock{ms: 2856}).ReplyCapturingDriver(t.Context(), bindingOwnerID)
					if err != nil || driver != "" {
						t.Fatalf("expected receipt prompt, driver=%q err=%v", driver, err)
					}
					return
				}
				if capture == nil {
					t.Fatal("usage update dropped Stop")
				}
				if receipt, err := store.CommitCapture(t.Context(), *capture); err != nil || receipt.Outcome != core.HookCaptureCommitted {
					t.Fatalf("receipt %+v %v", receipt, err)
				}
				var body string
				if err := store.db.QueryRowContext(t.Context(), "SELECT body FROM request_responses WHERE request_id=?", turn).Scan(&body); err != nil || body != turn {
					t.Fatalf("reply %q for %q: %v", body, turn, err)
				}
				if i == 0 {
					sample(2860)
				}
			}
		})
	}
}

// Codex reports a text that joined its running turn with the ID of that turn.
// The turn's final answers it too; a message sent later stays open.
func TestCodexMessageThatJoinedTheTurnIsAnsweredByItsEnd(t *testing.T) {
	store, intent, event := codexHookFixture(t)
	createCodexHookIntent(t, store, intent)
	observeCodexFixture(t, store, event, true)
	admitted := admitCodexFixture(t, store, intent, event.Runtime)
	if admitted == nil {
		t.Fatal("launch not admitted")
	}
	event.Expected, event.Kind, event.Turn = *admitted, core.CodexHookTurnStarted, "one"
	send := func(id string, at uint64) {
		seedPiPromptRequest(t, store, id, id, at)
		editResumeFixture(t, store, "INSERT INTO request_passthrough(request_id,delivered_at_ms,state) VALUES (?,?,'pending')", id, at)
	}
	states := func(want string) {
		t.Helper()
		var got string
		if err := store.db.QueryRowContext(t.Context(), `SELECT group_concat(request_id||' '||state||' '||COALESCE(bound_turn,'-')||' '||folded,', ')
			FROM (SELECT * FROM request_passthrough ORDER BY delivered_at_ms)`).Scan(&got); err != nil || got != want {
			t.Fatalf("messages: %s (%v), want %s", got, err, want)
		}
	}
	for index, id := range []string{"first", "joins"} {
		event.Prompt, event.ObservedAtMs = &id, 2850+uint64(index)*10
		send(id, event.ObservedAtMs-1)
		observeCodexFixture(t, store, event, true)
	}
	send("waits", 2870)
	observeCodexFixture(t, store, event, true) // The same report again.
	states("first bound one 0, joins bound one 1, waits pending - 0")
	capture, err := store.PrepareHookCapture(t.Context(), ports.HookCapturePreparation{
		Expected: event.Expected, Owner: event.Owner, Runtime: event.Runtime, Driver: core.DriverCodex,
		ProviderSession: event.Session, Turn: &event.Turn, ObservedAtMs: 2880, Final: &core.HookFinalText{Text: "done", OriginalBytes: 4}})
	if err != nil || capture == nil {
		t.Fatalf("capture: %+v %v", capture, err)
	}
	if receipt, err := store.CommitCapture(t.Context(), *capture); err != nil || receipt.Outcome != core.HookCaptureCommitted {
		t.Fatalf("receipt: %+v %v", receipt, err)
	}
	states("first answered one 0, joins answered one 1, waits pending - 0")
}

func TestCodexReceiptUnlessVerifiedManagedStart(t *testing.T) {
	for name, mutation := range map[string]string{
		"unmanaged":           "UPDATE bindings SET launch_owner_pid=NULL,launch_owner_start_identity=NULL",
		"launch missing":      "DELETE FROM launch_observations",
		"stale launch":        "UPDATE launch_observations SET preferences_fingerprint=lower(hex(zeroblob(32)))",
		"other runtime":       "UPDATE bindings SET runtime_start_identity='replacement'",
		"session not started": "UPDATE identity_session_preferences SET driver_state=NULL,driver_state_version=NULL",
	} {
		t.Run(name, func(t *testing.T) {
			store, intent, event := codexHookFixture(t)
			createCodexHookIntent(t, store, intent)
			observeCodexFixture(t, store, event, true)
			if admitCodexFixture(t, store, intent, event.Runtime) == nil {
				t.Fatal("launch not admitted")
			}
			editResumeFixture(t, store, mutation)
			service := NewRequestService(store, &requestClock{ms: 2850})
			if driver, err := service.ReplyCapturingDriver(t.Context(), bindingOwnerID); err != nil || driver != "" {
				t.Fatalf("expected receipt prompt, got %q %v", driver, err)
			}
		})
	}
}

func TestManagedCodexReplySession(t *testing.T) {
	store, intent, event := codexHookFixture(t)
	createCodexHookIntent(t, store, intent)
	observeCodexFixture(t, store, event, true)
	admitted := admitCodexFixture(t, store, intent, event.Runtime)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	got, err := ManagedCodexReplySession(t.Context(), root, event.Session)
	if err != nil || got == nil || admitted == nil || got.PriorBinding == nil || got.PriorBinding.ID != admitted.ID {
		t.Fatalf("managed session: %+v %v", got, err)
	}
	if got, err := ManagedCodexReplySession(t.Context(), home.Root{Dir: root.Dir, Database: root.Dir}, event.Session); err == nil || got != nil {
		t.Fatalf("unreadable database: %+v %v", got, err)
	}
	editResumeFixture(t, store, "UPDATE bindings SET observed_provider_session_id='93a3d016-9454-468b-8a6a-cfbc44bc1b87'")
	if got, err := ManagedCodexReplySession(t.Context(), root, event.Session); err != nil || got != nil {
		t.Fatalf("stale session: %+v %v", got, err)
	}
}

func TestCodexHookAndRunnerKeepOneReply(t *testing.T) {
	for _, first := range []string{"hook", "runner"} {
		t.Run(first+" first", func(t *testing.T) {
			store, intent, event := codexHookFixture(t)
			createCodexHookIntent(t, store, intent)
			event.Expected = *admitCodexFixture(t, store, intent, event.Runtime)
			event.ObservedAtMs = 2850
			observeCodexFixture(t, store, event, true)
			event.Expected = *resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding
			event.Kind, event.Turn = core.CodexHookTurnStarted, "both"
			event.Prompt = new("one prompt")
			seedPiPromptRequest(t, store, "both", *event.Prompt, 2855)
			editResumeFixture(t, store, "INSERT INTO request_passthrough(request_id,delivered_at_ms,state) VALUES ('both',2855,'pending')")
			for i := range 2 {
				runner := (first == "runner") == (i == 0)
				start := event
				start.ObservedAtMs = 2860 + uint64(i)*2
				if runner {
					start.Prompt = nil
				}
				observeCodexFixture(t, store, start, true)
				if runner {
					start.RunnerInput, start.Prompt = true, event.Prompt
					start.ObservedAtMs++
					observeCodexFixture(t, store, start, i == 0)
				}
			}
			// Exercise a full answer and one beyond the hook limit.
			final := core.HookFinalText{Text: "one answer", OriginalBytes: 10}
			if first == "runner" {
				final.Text = strings.Repeat("x", 16*1024)
				final.OriginalBytes = 16*1024 + 1
			}
			submit := func(at uint64, answer core.HookFinalText, want core.HookCaptureOutcome) {
				t.Helper()
				capture, err := store.PrepareHookCapture(t.Context(), ports.HookCapturePreparation{
					Expected: event.Expected, Owner: event.Owner, Runtime: event.Runtime, Driver: core.DriverCodex,
					ProviderSession: event.Session, Turn: &event.Turn, ObservedAtMs: at,
					Final: &answer,
				})
				if err != nil || capture == nil {
					t.Fatalf("prepare at %d: %v, %v", at, capture, err)
				}
				receipt, err := store.CommitCapture(t.Context(), *capture)
				if err != nil || receipt.Outcome != want {
					t.Fatalf("final at %d: %+v, %v, want %v", at, receipt, err, want)
				}
			}
			submit(2870, final, core.HookCaptureCommitted)
			repeated := final
			if first == "runner" {
				repeated.OriginalBytes++
			}
			submit(2871, repeated, core.HookCaptureDuplicate)
			var facts string
			err := store.db.QueryRowContext(t.Context(), `SELECT json_array(
 (SELECT count(*) FROM capture_batches),
 (SELECT count(*) FROM capture_entries),
 (SELECT count(*) FROM capture_entries WHERE kind='input' AND request_id='both'),
 (SELECT count(*) FROM capture_entries e JOIN recent_responses r ON r.sequence=e.response_sequence WHERE e.kind='final' AND r.text=?),
 (SELECT count(*) FROM recent_responses),
 (SELECT count(*) FROM request_passthrough WHERE request_id='both' AND state='answered' AND answer_text=?))`, final.Text, final.Text[:min(8192, len(final.Text))]).Scan(&facts)
			if err != nil || facts != `[1,2,1,1,1,1]` {
				t.Fatalf("timeline = %s, %v", facts, err)
			}
			// A second final can share the turn ID if a prompt boundary was missed.
			different := core.HookFinalText{Text: "new answer", OriginalBytes: 10}
			submit(2872, different, core.HookCaptureCommitted)
			submit(2873, different, core.HookCaptureDuplicate)
			err = store.db.QueryRowContext(t.Context(), `SELECT json_array(
 (SELECT count(*) FROM capture_entries),
 (SELECT count(*) FROM recent_responses),
 (SELECT count(*) FROM capture_entries e JOIN recent_responses r ON r.sequence=e.response_sequence WHERE e.kind='final' AND r.text=?),
 (SELECT count(*) FROM request_passthrough WHERE request_id='both' AND state='answered' AND answer_text=?))`, different.Text, final.Text[:min(8192, len(final.Text))]).Scan(&facts)
			if err != nil || facts != `[3,2,1,1]` {
				t.Fatalf("distinct final = %s, %v", facts, err)
			}

		})
	}
}

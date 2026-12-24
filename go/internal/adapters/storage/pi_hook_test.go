package storage

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var piFixtureRuntime = core.ProcessIncarnation{PID: 120, StartIdentity: "pi-runtime"}

func piHookFixture(t *testing.T) (*Storage, core.EndpointKey) {
	t.Helper()
	store := bindingFixture(t)
	editResumeFixture(t, store, `INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,
		server_pid,server_start_time,pane_pid,bound_at,last_verified_at,pane_incarnation)
		VALUES (?,?, 'tmux','%1','server-id','/tmp/go-fixture.sock',456,'server-start',789,'2100','2100','pane-start')`,
		bindingID1, bindingOwnerID)
	return store, core.EndpointKey{Host: "tmux", ServerID: "server-id", PaneID: "%1"}
}

func piHookTarget(t *testing.T, store *Storage, key core.EndpointKey) *ports.PiHookTarget {
	t.Helper()
	var target *ports.PiHookTarget
	err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		target, err = tx.Bindings().ReadPiHookTarget(key)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func piHookEvent(t *testing.T, store *Storage, key core.EndpointKey, kind core.PiHookKind, session string, now uint64) ports.PiHookObservation {
	t.Helper()
	target := piHookTarget(t, store, key)
	if target == nil || target.Binding.ID != bindingID1 || len(target.PreferencesFingerprint) != 64 {
		t.Fatalf("Pi target: %+v", target)
	}
	return ports.PiHookObservation{Expected: target.Binding, PreferencesFingerprint: target.PreferencesFingerprint,
		Owner: target.Binding.Session.LaunchOwner, Runtime: piFixtureRuntime, Session: session, Kind: kind, ObservedAtMs: now}
}

func observePiFixture(t *testing.T, store *Storage, event ports.PiHookObservation, want bool) {
	t.Helper()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObservePiHook(event)
		requireBindingChange(t, got, err, want)
		return nil
	})
}

func piStoredRow(t *testing.T, store *Storage, table string) string {
	t.Helper()
	var columns, row string
	// start_text_owed is newer than the recorded native rows.
	if err := store.db.QueryRowContext(t.Context(), "SELECT group_concat(name) FROM pragma_table_info(?) WHERE name<>'start_text_owed'", table).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(t.Context(), "SELECT json_array("+columns+") FROM "+table).Scan(&row); err != nil {
		t.Fatal(err)
	}
	return row
}

// Native drivers/pi.rs::PiObservation::propose and provider_hook_command.rs::commit_session.
// The bundled fixture compares every binding and preference column in storage order.
func TestPiHookLifecycleMatchesNativeStoredRows(t *testing.T) {
	parallelStorageFixture(t)
	store, key := piHookFixture(t)
	foreign := key
	foreign.ServerID = "different-server"
	if got := piHookTarget(t, store, foreign); got != nil {
		t.Fatalf("foreign endpoint selected %+v", got)
	}
	nativeBytes, err := os.ReadFile("testdata/pi_hook_native_rows.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for _, tc := range []struct {
		kind           core.PiHookKind
		session, model string
		now            uint64
		ready          bool
	}{
		{core.PiHookStarted, "pi-one", "fixture/model", 10_000, true},
		{core.PiHookResumed, "pi-two", "", 11_000, false},
		{core.PiHookEnded, "pi-two", "", 12_000, false},
	} {
		event := piHookEvent(t, store, key, tc.kind, tc.session, tc.now)
		event.Model, event.StartupReady = tc.model, tc.ready
		observePiFixture(t, store, event, true)
		for _, table := range []string{"bindings", "identity_session_preferences"} {
			got.WriteString(piStoredRow(t, store, table))
			got.WriteByte('\n')
		}
	}
	if got.String() != string(nativeBytes) {
		t.Fatalf("stored Pi lifecycle rows differ from native\nGo:\n%sNative:\n%s", got.String(), nativeBytes)
	}
}

func TestPiHookRefusalsLeaveStorageUnchanged(t *testing.T) {
	parallelStorageFixture(t)
	store, key := piHookFixture(t)
	start := piHookEvent(t, store, key, core.PiHookStarted, "pi-one", 10_000)
	refuse := func(event ports.PiHookObservation) {
		t.Helper()
		before := noticeChanges(t, store)
		observePiFixture(t, store, event, false)
		requireNoNoticeWrites(t, store, before)
	}
	for _, drift := range []struct {
		name   string
		change func(*ports.PiHookObservation)
	}{
		{"binding", func(p *ports.PiHookObservation) { p.Expected.Server.ID = "stale-server" }},
		{"owner", func(p *ports.PiHookObservation) { p.Owner = &core.ProcessIncarnation{PID: 42, StartIdentity: "owner"} }},
		{"kind", func(p *ports.PiHookObservation) { p.Kind = "prompt" }},
		{"pane_process", func(p *ports.PiHookObservation) { p.Runtime.PID = p.Expected.PanePID }},
		{"empty_session", func(p *ports.PiHookObservation) { p.Session = "" }},
		{"initial_clear", func(p *ports.PiHookObservation) { p.Kind = core.PiHookCleared }},
	} {
		t.Run(drift.name, func(t *testing.T) {
			event := start
			drift.change(&event)
			refuse(event)
		})
	}
	editResumeFixture(t, store, `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
		VALUES (?,'codex','embedded','retained')`, bindingOwnerID)
	refuse(start) // The retained row changed after ownerless preflight.
	start = piHookEvent(t, store, key, core.PiHookStarted, "pi-one", 10_000)
	editResumeFixture(t, store, "INSERT INTO identity_session_preferences(identity_id,preferred_harness) VALUES (?,'claude')", bindingOwnerID)
	refuse(start) // The active preference changed after preflight.
	start = piHookEvent(t, store, key, core.PiHookStarted, "pi-one", 10_000)
	refuse(start) // A fresh snapshot with another preferred driver still refuses.
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness='pi' WHERE identity_id=?", bindingOwnerID)
	start = piHookEvent(t, store, key, core.PiHookStarted, "pi-one", 10_000)
	observePiFixture(t, store, start, true)

	wrongRuntime := piHookEvent(t, store, key, core.PiHookForked, "pi-two", 11_000)
	wrongRuntime.Runtime.StartIdentity = "reused-120"
	refuse(wrongRuntime)
	refuse(piHookEvent(t, store, key, core.PiHookStarted, "pi-two", 11_000))
	refuse(piHookEvent(t, store, key, core.PiHookEnded, "pi-two", 11_000))
	observePiFixture(t, store, piHookEvent(t, store, key, core.PiHookCleared, "pi-two", 11_000), true)
	observePiFixture(t, store, piHookEvent(t, store, key, core.PiHookForked, "pi-three", 12_000), true)
}

func TestPiRememberedInitialStartRefusalFencesPreferences(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		remembered core.DriverName
		reason     ports.StartRefusalReason
	}{
		{piDriver, ports.StartRefusalAdmissionRefused},
		{core.DriverClaude, ports.StartRefusalDriverMismatch},
	} {
		t.Run(string(tc.remembered), func(t *testing.T) {
			store, key := piHookFixture(t)
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences
                (identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
                VALUES (?,?,?,'default','pi-one',0)`, bindingOwnerID, tc.remembered, tc.remembered)

			// An initial clear is inadmissible in both cases. A different
			// remembered driver takes precedence when the exact fence holds.
			old := piHookEvent(t, store, key, core.PiHookCleared, "pi-one", 10_000)
			editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=1 WHERE identity_id=?", bindingOwnerID)
			before := noticeChanges(t, store)
			observePiFixture(t, store, old, false)
			requireNoNoticeWrites(t, store, before)

			prefs := piStoredRow(t, store, "identity_session_preferences")
			event := piHookEvent(t, store, key, core.PiHookCleared, "pi-one", 10_001)
			observePiFixture(t, store, event, true)
			session := piHookTarget(t, store, key).Binding.Session
			reason := fmt.Sprintf(`{"driver":"pi","session":"pi-one","reason":%q,"atMs":10001}`, tc.reason)
			if session.StartRefusal == nil || *session.StartRefusal != reason {
				t.Fatalf("Pi start refusal = %v, want %s", session.StartRefusal, reason)
			}
			session.StartRefusal = nil
			if session != event.Expected.Session || piStoredRow(t, store, "identity_session_preferences") != prefs {
				t.Fatalf("refusal changed admission or saved preferences: %+v", session)
			}
		})
	}
}

func TestPiHookShutdownRetainsOwnerWithoutWritingPreferences(t *testing.T) {
	parallelStorageFixture(t)
	store, key := piHookFixture(t)
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='started',
		runtime_pid=120,runtime_start_identity='pi-runtime',launch_owner_pid=42,launch_owner_start_identity='owner' WHERE id=?`, bindingID1)
	provisional := piHookEvent(t, store, key, core.PiHookStarted, "pi-one", 10_000)
	before := noticeChanges(t, store)
	observePiFixture(t, store, provisional, false)
	requireNoNoticeWrites(t, store, before)
	editResumeFixture(t, store, "UPDATE bindings SET observed_provider_session_id='pi-one' WHERE id=?", bindingID1)
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,channel) VALUES (?,'pi','pi','default','pi-one',0)`, bindingOwnerID)
	end := piHookEvent(t, store, key, core.PiHookEnded, "pi-one", 12_000)
	missingOwner := end
	missingOwner.Owner = nil
	before = noticeChanges(t, store)
	observePiFixture(t, store, missingOwner, false)
	requireNoNoticeWrites(t, store, before)

	editResumeFixture(t, store, `CREATE TRIGGER refuse_pi_shutdown_preferences BEFORE UPDATE ON identity_session_preferences
		BEGIN SELECT RAISE(ABORT,'Pi shutdown wrote preferences'); END`)
	preferences := piStoredRow(t, store, "identity_session_preferences")
	observePiFixture(t, store, end, true)
	state := piHookTarget(t, store, key).Binding.Session
	if state.Runtime == nil || *state.Runtime != piFixtureRuntime || state.LaunchOwner == nil || *state.LaunchOwner != *end.Owner ||
		state.RuntimeState != "unknown" || state.LastTransition == nil || *state.LastTransition != "ended" ||
		state.ProviderSessionID == nil || *state.ProviderSessionID != "pi-one" ||
		piStoredRow(t, store, "identity_session_preferences") != preferences {
		t.Fatalf("shutdown session: %+v", state)
	}
}

func piReplacementFixture(t *testing.T, state, transition string) (*Storage, core.EndpointKey) {
	t.Helper()
	store, key := piHookFixture(t)
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state=?,last_transition=?,runtime_pid=120,
		runtime_start_identity='pi-runtime',observed_provider_session_id='pi-one',
		launch_owner_pid=42,launch_owner_start_identity='owner' WHERE id=?`, state, transition, bindingID1)
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,remembered_harness,
		runtime_mode,provider_session_id,channel) VALUES (?,'pi','pi','default','pi-one',0)`, bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,
		runtime_start,created_ms) VALUES ('old-pi-capture',?,?,'pi','pi-one',120,'pi-runtime',9000)`, bindingOwnerID, bindingID1)
	return store, key
}

// Native PiObservation::propose allows these two incumbent states. Its
// BindingSessionState::admit drops the old owner, and set_session_state fences
// capture on any incarnation change, including a reused provider session ID.
func TestPiHookReplacementMatchesNativeStoredRowsAndClosesCapture(t *testing.T) {
	parallelStorageFixture(t)
	native, err := os.ReadFile("testdata/pi_replacement_native_rows.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for _, tc := range []struct {
		state, transition string
		evidence          ports.PiIncumbentEvidence
		runtime           core.ProcessIncarnation
	}{
		{"running", "started", ports.PiIncumbentGone, core.ProcessIncarnation{PID: 120, StartIdentity: "reused-120"}},
		{"unknown", "ended", ports.PiIncumbentAlive, core.ProcessIncarnation{PID: 121, StartIdentity: "pi-next"}},
	} {
		store, key := piReplacementFixture(t, tc.state, tc.transition)
		event := piHookEvent(t, store, key, core.PiHookResumed, "pi-one", 11_000)
		event.Owner = nil
		event.Runtime = tc.runtime
		event.IncumbentEvidence = tc.evidence
		event.Model = "fixture/model"
		observePiFixture(t, store, event, true)
		for _, table := range []string{"bindings", "identity_session_preferences"} {
			got.WriteString(piStoredRow(t, store, table))
			got.WriteByte('\n')
		}
		var closed uint64
		if err := store.db.QueryRowContext(t.Context(),
			"SELECT closed_ms FROM capture_batches WHERE id='old-pi-capture'").Scan(&closed); err != nil || closed != event.ObservedAtMs {
			t.Fatalf("old capture close = %d, %v", closed, err)
		}
		before := noticeChanges(t, store)
		observePiFixture(t, store, event, false)
		requireNoNoticeWrites(t, store, before)
	}
	if got.String() != string(native) {
		t.Fatalf("stored Pi replacement rows differ from native\nGo:\n%sNative:\n%s", got.String(), native)
	}
}

func TestPiHookReplacementRefusalsLeaveStorageUnchanged(t *testing.T) {
	parallelStorageFixture(t)
	store, key := piReplacementFixture(t, "running", "started")
	event := piHookEvent(t, store, key, core.PiHookStarted, "pi-one", 11_000)
	event.Owner = nil
	event.Runtime = core.ProcessIncarnation{PID: 121, StartIdentity: "pi-next"}
	refuse := func(t *testing.T, event ports.PiHookObservation) {
		t.Helper()
		before := noticeChanges(t, store)
		observePiFixture(t, store, event, false)
		requireNoNoticeWrites(t, store, before)
	}
	for _, tc := range []struct {
		name   string
		change func(*ports.PiHookObservation)
	}{
		{"zero evidence", func(p *ports.PiHookObservation) { p.IncumbentEvidence = "" }},
		{"invalid evidence", func(p *ports.PiHookObservation) { p.IncumbentEvidence = "invalid" }},
		{"alive without Ended", func(p *ports.PiHookObservation) { p.IncumbentEvidence = ports.PiIncumbentAlive }},
		{"Cleared", func(p *ports.PiHookObservation) { p.Kind = core.PiHookCleared }},
		{"Ended", func(p *ports.PiHookObservation) { p.Kind = core.PiHookEnded }},
		{"managed owner", func(p *ports.PiHookObservation) { p.Owner = p.Expected.Session.LaunchOwner }},
		{"managed startup", func(p *ports.PiHookObservation) { p.StartupInput = true }},
		{"pane process", func(p *ports.PiHookObservation) { p.Runtime.PID = p.Expected.PanePID }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := event
			candidate.IncumbentEvidence = ports.PiIncumbentGone
			tc.change(&candidate)
			refuse(t, candidate)
		})
	}
	event.IncumbentEvidence = ports.PiIncumbentGone
	t.Run("changed preferences", func(t *testing.T) {
		editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=1")
		refuse(t, event)
		editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=0")
	})
	t.Run("changed incumbent", func(t *testing.T) {
		editResumeFixture(t, store, "UPDATE bindings SET runtime_start_identity='other-incumbent'")
		refuse(t, event)
	})
}

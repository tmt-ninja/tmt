package storage

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestAdoptInitialSessionPreservesNativePreferences(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		driver core.DriverName
		mode   core.ResumeRuntimeMode
	}{
		{core.DriverClaude, "default"},
		{core.DriverCodex, core.ResumeRuntimeEmbedded},
	} {
		t.Run(string(tc.driver), func(t *testing.T) {
			for _, channel := range []*bool{nil, new(false), new(true)} {
				store := bindingFixture(t)
				binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
				if channel != nil {
					editResumeFixture(t, store, `INSERT INTO identity_session_preferences
						(identity_id,preferred_harness,channel) VALUES (?,'pi',?)`, binding.IdentityID, *channel)
				}
				expected := resumeFixtureSnapshot(t, store, binding.IdentityID)
				event := initialSessionTestInput(expected, tc.driver)
				// An independently proved process may be the pane process
				// itself after the user execs the provider.
				event.Runtime = core.ProcessIncarnation{PID: binding.PanePID, StartIdentity: *binding.PaneIncarnation}
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().AdoptInitialSession(event)
					requireBindingChange(t, ok, err, true)
					return nil
				})
				got := resumeFixtureSnapshot(t, store, binding.IdentityID)
				wantBinding := binding
				wantBinding.Session = core.BindingSessionState{RuntimeState: "running", LastTransition: new("started"),
					Runtime: &event.Runtime, ProviderSessionID: &event.ProviderSession}
				wantSession := &core.ResumeSession{Driver: tc.driver, Mode: tc.mode, ProviderSession: event.ProviderSession,
					Channel: expected.PreferredChannel}
				if !matchBinding(got.PriorBinding, &wantBinding, false) ||
					!reflect.DeepEqual(got.PreferredDriver, expected.PreferredDriver) ||
					!reflect.DeepEqual(got.PreferredChannel, expected.PreferredChannel) ||
					!reflect.DeepEqual(got.Selected, wantSession) {
					t.Fatalf("admitted snapshot = %+v, binding = %+v, selected = %+v", got, got.PriorBinding, got.Selected)
				}
				var launches, retained int
				if err := store.db.QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM launch_observations),
					(SELECT COUNT(*) FROM identity_resume_records)`).Scan(&launches, &retained); err != nil || launches != 0 || retained != 0 {
					t.Fatalf("adoption created launch or retained rows: %d / %d (%v)", launches, retained, err)
				}
				cursor := roomFixtureCursor(t, store)
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().AdoptInitialSession(event)
					requireBindingChange(t, ok, err, false)
					return nil
				})
				if roomFixtureCursor(t, store) != cursor {
					t.Fatal("replayed adoption changed durable state")
				}
			}
		})
	}
}

func TestAdoptInitialSessionRefusesNondefaultAndDrift(t *testing.T) {
	parallelStorageFixture(t)
	const remembered = `INSERT INTO identity_session_preferences(identity_id,remembered_harness,runtime_mode,provider_session_id)
		SELECT identity_id,'claude','default','session' FROM bindings`
	const retained = `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
		SELECT identity_id,'codex','embedded','earlier' FROM bindings`
	const preference = `INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel)
		SELECT identity_id,'codex',0 FROM bindings`
	for _, tc := range []struct {
		name, before, after string
		edit                func(*ports.InitialSessionAdoption)
	}{
		{name: "remembered", before: remembered},
		{name: "retained", before: retained},
		{name: "running", before: "UPDATE bindings SET runtime_state='running',last_transition='started',runtime_pid=120,runtime_start_identity='provider-start'"},
		{name: "ended", before: "UPDATE bindings SET runtime_state='ended',last_transition='ended',runtime_pid=120,runtime_start_identity='provider-start'"},
		{name: "owned", before: "UPDATE bindings SET runtime_pid=120,runtime_start_identity='provider-start',launch_owner_pid=121,launch_owner_start_identity='owner-start'"},
		{name: "binding drift", after: "UPDATE bindings SET pane_incarnation='replaced'"},
		{name: "preference drift", after: preference},
		{name: "retained drift", after: retained},
		{name: "unsupported provider", edit: func(p *ports.InitialSessionAdoption) { p.Driver = "pi" }},
		{name: "incomplete process", edit: func(p *ports.InitialSessionAdoption) { p.Runtime.StartIdentity = "" }},
		{name: "malformed session", edit: func(p *ports.InitialSessionAdoption) { p.ProviderSession = "invalid\nkey" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			if tc.before != "" {
				editResumeFixture(t, store, tc.before)
			}
			event := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverClaude)
			if tc.after != "" {
				editResumeFixture(t, store, tc.after)
			}
			if tc.edit != nil {
				tc.edit(&event)
			}
			before, cursor := resumeFixtureSnapshot(t, store, binding.IdentityID), roomFixtureCursor(t, store)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().AdoptInitialSession(event)
				requireBindingChange(t, ok, err, false)
				return nil
			})
			if got := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(got, before) ||
				roomFixtureCursor(t, store) != cursor {
				t.Fatalf("refused adoption changed durable state: %+v", got)
			}
		})
	}
}

func TestAdoptInitialSessionRollsBackBindingIfPreferenceWriteDoesNotCommit(t *testing.T) {
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `INSERT INTO capture_batches
		(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		VALUES ('old-batch',?,?,'codex','old-session',100,'old-start',2400)`, binding.IdentityID, binding.ID)
	editResumeFixture(t, store, `CREATE TRIGGER refuse_initial_preferences BEFORE INSERT ON identity_session_preferences
		WHEN NEW.provider_session_id='session' BEGIN SELECT RAISE(IGNORE); END`)
	before, cursor := resumeFixtureSnapshot(t, store, binding.IdentityID), roomFixtureCursor(t, store)
	event := initialSessionTestInput(before, core.DriverCodex)
	var changed bool
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		var err error
		changed, err = tx.Bindings().AdoptInitialSession(event)
		return err
	})
	if err == nil || changed {
		t.Fatalf("adoption with refused preference write = %t, %v", changed, err)
	}
	if got := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(got, before) ||
		roomFixtureCursor(t, store) != cursor {
		t.Fatalf("partial adoption committed: %+v", got)
	}
	var closed *uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='old-batch'").
		Scan(&closed); err != nil || closed != nil {
		t.Fatalf("refused preference write closed the old batch: %v (%v)", closed, err)
	}
}

func initialSessionTestInput(snapshot *core.ResumeSnapshot, driver core.DriverName) ports.InitialSessionAdoption {
	return ports.InitialSessionAdoption{Expected: *snapshot.PriorBinding, Fence: snapshot.Fence, Driver: driver,
		Runtime: core.ProcessIncarnation{PID: 120, StartIdentity: "provider-start"}, ProviderSession: "session", ObservedAtMs: 2500}
}

func TestIndependentClaudePromptWriterChecksOwnerAndDefaultMode(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, mutate string
		session      string
		want         bool
	}{
		{name: "exact independent session", session: "session", want: true},
		{name: "foreign session", session: "other"},
		{name: "other mode", session: "session", mutate: "UPDATE identity_session_preferences SET runtime_mode='embedded'"},
		{name: "managed owner", session: "session", mutate: "UPDATE bindings SET launch_owner_pid=666,launch_owner_start_identity='owner'"},
		{name: "other host", session: "session", mutate: "UPDATE bindings SET transport='pty'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverClaude)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().AdoptInitialSession(adoption)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			if tc.mutate != "" {
				editResumeFixture(t, store, tc.mutate)
			}
			before, cursor := resumeFixtureSnapshot(t, store, binding.IdentityID), roomFixtureCursor(t, store)
			prompt := ports.DigestPromptObservation{Expected: *before.PriorBinding, Runtime: adoption.Runtime,
				ProviderSession: tc.session, ObservedAtMs: 2600}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveDigestPrompt(prompt)
				requireBindingChange(t, ok, err, tc.want)
				return nil
			})
			after := resumeFixtureSnapshot(t, store, binding.IdentityID)
			if !tc.want {
				if !reflect.DeepEqual(after, before) || roomFixtureCursor(t, store) != cursor {
					t.Fatalf("refused prompt changed durable state: %+v", after)
				}
				return
			}
			if !matchBinding(after.PriorBinding, before.PriorBinding, false) || after.Selected.State == nil {
				t.Fatalf("admitted prompt changed the binding or lost activity: %+v", after)
			}
			_, activity, ok := loadActivityDocument(&after.Selected.State.JSON, &after.Selected.State.Version)
			if !ok || activity == nil || activity.State != "working" || activity.Session != tc.session ||
				activity.PID != adoption.Runtime.PID || activity.Start != adoption.Runtime.StartIdentity {
				t.Fatalf("admitted prompt activity = %+v", activity)
			}
		})
	}
}

func TestIndependentClaudePromptBatchAndInputCommitTogether(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverClaude)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(adoption)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	first := resumeFixtureSnapshot(t, store, binding.IdentityID)
	event := ports.DigestPromptObservation{Expected: *first.PriorBinding, Runtime: adoption.Runtime,
		ProviderSession: adoption.ProviderSession, ObservedAtMs: 2600}
	observe := func() error {
		return store.Write(t.Context(), func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().ObserveDigestPrompt(event)
			if err == nil && !ok {
				t.Fatal("exact prompt refused")
			}
			return err
		})
	}
	if err := observe(); err != nil {
		t.Fatal(err)
	}
	seedPiPromptRequest(t, store, "typed-claude", "private input", 10_000)
	editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state)
		VALUES ('typed-claude',10000,'pending')`)
	event.Prompt, event.ObservedAtMs = new("private input"), 12_000
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	editResumeFixture(t, store, `CREATE TRIGGER fail_claude_input BEFORE INSERT ON capture_entries
		BEGIN SELECT RAISE(ABORT,'fixture input error'); END`)
	if err := observe(); err == nil || !strings.Contains(err.Error(), "fixture input error") {
		t.Fatalf("faulted prompt = %v", err)
	}
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(after, before) {
		t.Fatal("failed input attachment changed the runtime activity")
	}
	check := func(want string) {
		t.Helper()
		var got string
		if err := store.db.QueryRowContext(t.Context(), `SELECT json_array(
			(SELECT count(*) FROM capture_batches),
			(SELECT closed_ms FROM capture_batches WHERE created_ms=2600),
			(SELECT state FROM request_passthrough WHERE request_id='typed-claude'),
			(SELECT count(*) FROM capture_entries e JOIN capture_batches b ON e.batch_id=b.id
				WHERE e.kind='input' AND e.request_id='typed-claude' AND b.created_ms=12000 AND b.closed_ms IS NULL))`).Scan(&got); err != nil || got != want {
			t.Fatalf("prompt boundary = %s (%v), want %s", got, err, want)
		}
	}
	check(`[1,null,"pending",0]`)
	editResumeFixture(t, store, "DROP TRIGGER fail_claude_input")
	if err := observe(); err != nil {
		t.Fatal(err)
	}
	check(`[2,12000,"bound",1]`)
}

func TestLaunchActivityStagesOnlyExistingUnexpiredMatchingIntent(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	observation := ports.LaunchActivityObservation{
		Expected: binding, Owner: core.ProcessIncarnation{PID: 666, StartIdentity: "owner"},
		Runtime:         core.ProcessIncarnation{PID: 777, StartIdentity: "runtime"},
		ProviderSession: "session", Transition: core.LaunchTransitionStarted, InitialIdle: true, ObservedAtMs: 2600,
	}
	observe := func(in ports.LaunchActivityObservation, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().ObserveLaunchActivity(in)
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	observe(observation, false)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("[[],[]]")))
	if _, err := store.db.ExecContext(t.Context(), `INSERT INTO launch_observations
		(binding_id, owner_pid, owner_start, driver, created_at_ms, expires_at_ms, preferences_fingerprint)
		VALUES (?, ?, ?, 'claude', 2500, 2700, ?)`, binding.ID, observation.Owner.PID, observation.Owner.StartIdentity, digest); err != nil {
		t.Fatal(err)
	}
	next := observation
	next.Owner.StartIdentity = "reused"
	observe(next, false)
	next = observation
	next.ObservedAtMs = 2700
	observe(next, false)
	if _, err := store.db.ExecContext(t.Context(), "INSERT INTO identity_session_preferences(identity_id,preferred_harness) VALUES (?,'codex')", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	observe(observation, false)
	if _, err := store.db.ExecContext(t.Context(), "DELETE FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	observe(observation, true)
	// Native Learning::defer: the same staged start is already deferred.
	observe(observation, true)

	var status, runtimeState, transition string
	var driverState []byte
	var pid uint64
	err := store.db.QueryRowContext(t.Context(), `SELECT l.status,b.runtime_state,l.provider_transition,l.driver_state,l.provider_pid
		FROM launch_observations l JOIN bindings b ON b.id=l.binding_id WHERE b.id=?`, binding.ID).
		Scan(&status, &runtimeState, &transition, &driverState, &pid)
	if err != nil || status != "pending" || runtimeState != "unknown" || transition != "started" || pid != observation.Runtime.PID {
		t.Fatalf("staged observation = %q %q %q %d, %v", status, runtimeState, transition, pid, err)
	}
	var state struct {
		Activity launchActivity `json:"activity"`
	}
	if err := json.Unmarshal(driverState, &state); err != nil || state.Activity.State != "idle" ||
		state.Activity.Session != observation.ProviderSession || state.Activity.SinceMs != observation.ObservedAtMs {
		t.Fatalf("staged activity = %+v, %v", state, err)
	}
	// Any other start settles the launch as a storage conflict, and the
	// settled row stages nothing more.
	conflict := observation
	conflict.ProviderSession = "other-session"
	observe(conflict, false)
	if err := store.db.QueryRowContext(t.Context(), `SELECT status FROM launch_observations WHERE binding_id=?`, binding.ID).
		Scan(&status); err != nil || status != "settled" {
		t.Fatalf("conflicting start left status %q, %v", status, err)
	}
	observe(observation, false)
}

func TestAdmittedLaunchActivityPreservesAnyExistingExactTurn(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	ctx := t.Context()
	if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET runtime_state='running',last_transition='resumed',
		runtime_pid=777,runtime_start_identity='runtime',observed_provider_session_id='session',
		launch_owner_pid=666,launch_owner_start_identity='owner' WHERE id=?`, binding.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id,remembered_harness,runtime_mode,provider_session_id) VALUES (?,'claude','default','session')`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	var observation ports.LaunchActivityObservation
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		current, err := tx.Bindings().FindByIdentity(bindingOwnerID)
		if err != nil {
			return err
		}
		observation = ports.LaunchActivityObservation{
			Expected: *current, Owner: *current.Session.LaunchOwner, Runtime: *current.Session.Runtime,
			ProviderSession: "session", Transition: core.LaunchTransitionResumed, InitialIdle: true, ObservedAtMs: 2500,
		}
		stale := observation
		stale.Runtime.StartIdentity = "newer-process"
		ok, err := tx.Bindings().ObserveLaunchActivity(stale)
		requireBindingChange(t, ok, err, false)
		ok, err = tx.Bindings().ObserveLaunchActivity(observation)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	var saved string
	if err := store.db.QueryRowContext(ctx, "SELECT driver_state FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	var state struct {
		Activity launchActivity `json:"activity"`
	}
	if err := json.Unmarshal([]byte(saved), &state); err != nil || state.Activity.State != "idle" || state.Activity.SinceMs != 2500 {
		t.Fatalf("admitted startup state = %s, %v", saved, err)
	}
	const activeTurn = `{"activity":{"session":"session","pid":777,"start":"runtime","state":"busy","turn":"turn","sinceMs":2600,"lastActivityMs":2700}}`
	if _, err := store.db.ExecContext(ctx, "UPDATE identity_session_preferences SET driver_state=? WHERE identity_id=?", activeTurn, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		observation.ObservedAtMs = 2800
		ok, err := tx.Bindings().ObserveLaunchActivity(observation)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	if err := store.db.QueryRowContext(ctx, "SELECT driver_state FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID).Scan(&saved); err != nil || saved != activeTurn {
		t.Fatalf("startup replay changed active turn: %s, %v", saved, err)
	}
}

func TestLateClaudeStartupAdoptsOnlyExactAdmittedSession(t *testing.T) {
	parallelStorageFixture(t)
	// GO2-23: a sessionless (launch-owned, unnamed) resume binding adopts the
	// first starting session it observes, even another one, as native's
	// unnamed_managed branch does (provider_hook_command.rs:2545-2590,
	// launch_observations.rs:283-306); a keyed binding refuses a startup of
	// another session (TestClaudeResumeStartupForAnotherSessionMatchesNative).
	for _, tc := range []struct {
		exactResume bool
		observed    string
	}{{false, ""}, {true, ""}, {true, "unrelated"}} {
		exactResume := tc.exactResume
		t.Run(fmt.Sprintf("resume=%t/%s", exactResume, tc.observed), func(t *testing.T) {
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			intent := ports.LaunchIntent{
				Expected: binding, Driver: core.DriverClaude,
				Owner:       core.ProcessIncarnation{PID: 666, StartIdentity: "owner"},
				CreatedAtMs: 2500, ExpiresAtMs: 2800,
			}
			runtime := core.ProcessIncarnation{PID: 777, StartIdentity: "runtime"}
			session, transition := "new-session", core.LaunchTransitionStarted
			if exactResume {
				editResumeFixture(t, store, `INSERT INTO identity_session_preferences
					(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state,driver_state_version)
					VALUES (?,'claude','claude','default',?,'{"model":"starting-model"}',1)`, bindingOwnerID, savedResumeSession)
				var snapshot *core.ResumeSnapshot
				if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
					var err error
					snapshot, err = tx.Bindings().ReadResume(bindingOwnerID)
					return err
				}); err != nil || snapshot == nil {
					t.Fatalf("resume fence = %+v, %v", snapshot, err)
				}
				intent.Resume = &core.ResumeExpectation{IdentityID: bindingOwnerID, Driver: core.DriverClaude,
					ProviderSession: savedResumeSession, Fence: snapshot.Fence}
				session, transition = savedResumeSession, core.LaunchTransitionResumed
				if tc.observed != "" {
					session = tc.observed
				}
			}
			var admitted *core.Binding
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				ok, err := repo.CreateLaunchIntent(intent)
				requireBindingChange(t, ok, err, true)
				admitted, err = repo.AdmitLaunch(ports.LaunchAdmission{Intent: intent, Runtime: runtime, ObservedAtMs: 2600})
				if err != nil || admitted == nil || admitted.Session.ProviderSessionID != nil {
					t.Fatalf("sessionless admission = %+v, %v", admitted, err)
				}
				return nil
			})
			observation := ports.LaunchActivityObservation{
				Expected: *admitted, Owner: intent.Owner, Runtime: runtime, ProviderSession: session,
				Transition: transition, ObservedAtMs: 2700, InitialIdle: true,
			}
			observe := func(in ports.LaunchActivityObservation, want bool) {
				t.Helper()
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().ObserveLaunchActivity(in)
					requireBindingChange(t, ok, err, want)
					return nil
				})
			}
			for _, alter := range []func(*ports.LaunchActivityObservation){
				func(o *ports.LaunchActivityObservation) { o.Expected.ID = bindingID2 },
				func(o *ports.LaunchActivityObservation) { o.Owner.StartIdentity = "reused-owner" },
				func(o *ports.LaunchActivityObservation) { o.Runtime.StartIdentity = "reused-runtime" },
				// GO2-23: native continue_awaiting_session (provider_hook_command.rs
				// :2175-2246) reads no launch row, so an observation outside the
				// row's window is not refused for a sessionless binding.
			} {
				wrong := observation
				alter(&wrong)
				observe(wrong, false)
			}
			// GO2-23: native continue_awaiting_session fences the preferences it
			// captured within the same hook run, not the launch's, so a
			// preference change since the launch does not refuse the session.
			observe(observation, true)
			current := currentDigestBinding(t, store)
			if current.Session.ProviderSessionID == nil || *current.Session.ProviderSessionID != session ||
				current.Session.Runtime == nil || *current.Session.Runtime != runtime {
				t.Fatalf("late session = %+v", current.Session)
			}
			wrong := observation
			wrong.Expected = current
			// A startup of another conversation on the keyed binding is refused
			// (native admit; the hosted pair's foreign start is a `startup`).
			wrong.ProviderSession = "occupied"
			wrong.Transition = core.LaunchTransitionStarted
			observe(wrong, false)
			var remembered, phase string
			var model *string
			if err := store.db.QueryRowContext(t.Context(), `SELECT provider_session_id,json_extract(driver_state,'$.activity.state'),
				json_extract(driver_state,'$.model') FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).
				Scan(&remembered, &phase, &model); err != nil || remembered != session || phase != "idle" ||
				exactResume && (model == nil || *model != "starting-model") {
				t.Fatalf("remembered late session = %q, %q, %v, %v", remembered, phase, model, err)
			}
		})
	}
}

// SessionStart takes its binding snapshot before proving the process and
// entering the writer. Place admission at each boundary of that single call.
func TestSessionStartAcrossLaunchAdmission(t *testing.T) {
	parallelStorageFixture(t)
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		for _, launch := range []string{"fresh", "resume", "prior-gone"} {
			for _, order := range []string{"before-capture", "after-capture", "after-write"} {
				t.Run(string(driver)+"/"+launch+"/"+order, func(t *testing.T) {
					store, intent, child := startRaceFixture(t, driver, launch)
					admit := func() {
						t.Helper()
						if admitCodexFixture(t, store, intent, child) == nil {
							t.Fatal("launch refused")
						}
					}
					if order == "before-capture" {
						admit()
					}
					before := resumeFixtureSnapshot(t, store, bindingOwnerID)
					captured := *before.PriorBinding
					if order == "after-capture" {
						admit()
					}
					writeCapturedStart(t, store, intent, child, captured, true)
					if order == "after-write" {
						staged := resumeFixtureSnapshot(t, store, bindingOwnerID)
						if !reflect.DeepEqual(before, staged) {
							t.Fatal("staging changed the binding or resume selection before admission")
						}
						admit()
					}
					got := resumeFixtureSnapshot(t, store, bindingOwnerID)
					state := got.PriorBinding.Session
					if state.RuntimeState != "running" || state.Runtime == nil || *state.Runtime != child ||
						state.LaunchOwner == nil || *state.LaunchOwner != intent.Owner ||
						state.ProviderSessionID == nil || *state.ProviderSessionID != savedResumeSession ||
						got.Selected == nil || got.Selected.Driver != driver || got.Selected.ProviderSession != savedResumeSession ||
						got.Selected.PendingAtMs != nil || got.Selected.StaleAtMs != nil {
						t.Fatalf("lost SessionStart: binding %+v, resume %+v", state, got.Selected)
					}
				})
			}
		}
	}
}

func startRaceFixture(t *testing.T, driver core.DriverName, launch string) (*Storage, ports.LaunchIntent, core.ProcessIncarnation) {
	t.Helper()
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	// foregroundLaunchAdmission proves a gone predecessor outside the
	// writer and leaves its last recorded running row in place.
	if launch == "prior-gone" {
		editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='started',
			runtime_pid=404,runtime_start_identity='gone',launch_owner_pid=403,launch_owner_start_identity='prior'`)
		binding = currentDigestBinding(t, store)
	}
	intent := ports.LaunchIntent{Expected: binding, Driver: driver, CreatedAtMs: 2500, ExpiresAtMs: 3000,
		Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "owner"}}
	child := core.ProcessIncarnation{PID: 602, StartIdentity: "child"}
	if launch != "resume" {
		createCodexHookIntent(t, store, intent)
		return store, intent, child
	}
	mode := "default"
	if driver == core.DriverCodex {
		mode = "embedded"
	}
	seedResumeFixture(t, store)
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET preferred_harness=?1,
		remembered_harness=?1,runtime_mode=?2 WHERE identity_id=?3`, driver, mode, bindingOwnerID)
	intent.Resume = &core.ResumeExpectation{IdentityID: bindingOwnerID, Driver: driver, ProviderSession: savedResumeSession,
		Fence: resumeFixtureSnapshot(t, store, bindingOwnerID).Fence}
	var pending *ports.LaunchIntent
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var err error
		pending, err = tx.Bindings().BeginResumeLaunch(intent)
		return err
	})
	if pending == nil {
		t.Fatal("resume refused")
	}
	return store, *pending, child
}

func writeCapturedStart(t *testing.T, store *Storage, intent ports.LaunchIntent, child core.ProcessIncarnation, captured core.Binding, want bool) {
	t.Helper()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var ok bool
		var err error
		observedAt := uint64(2600)
		if captured.Session.Runtime != nil && *captured.Session.Runtime == child {
			observedAt = 2850
		}
		transition := core.LaunchTransitionStarted
		if intent.Resume != nil {
			transition = core.LaunchTransitionResumed
		}
		if intent.Driver == core.DriverClaude {
			ok, err = tx.Bindings().ObserveLaunchActivity(ports.LaunchActivityObservation{
				Expected: captured, Owner: intent.Owner, Runtime: child, ProviderSession: savedResumeSession,
				Transition: transition, ObservedAtMs: observedAt})
		} else {
			ok, err = tx.Bindings().ObserveCodexHook(ports.CodexHookObservation{
				Expected: captured, Owner: intent.Owner, Runtime: child, Session: savedResumeSession,
				Kind: core.CodexHookKind(transition), Mode: core.ResumeRuntimeEmbedded, ObservedAtMs: observedAt})
		}
		requireBindingChange(t, ok, err, want)
		return nil
	})
}

func TestSessionStartAcrossAdmissionRefusesDrift(t *testing.T) {
	parallelStorageFixture(t)
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		for _, change := range []string{
			"pane", "child", "owner", "driver", "expired", "settled", "preferences",
			"already learned", "pending generation", "different session", "ended", "refusal",
		} {
			t.Run(string(driver)+"/"+change, func(t *testing.T) {
				launch := "fresh"
				if change == "pending generation" || change == "different session" {
					launch = "resume"
				}
				store, intent, child := startRaceFixture(t, driver, launch)
				captured := intent.Expected
				if admitCodexFixture(t, store, intent, child) == nil {
					t.Fatal("launch refused")
				}
				switch change {
				case "pane":
					captured.PaneID = "%9"
				case "child":
					child.StartIdentity = "reused"
				case "owner":
					intent.Owner.StartIdentity = "reused"
				case "driver":
					if driver == core.DriverClaude {
						intent.Driver = core.DriverCodex
					} else {
						intent.Driver = core.DriverClaude
					}
				case "expired":
					editResumeFixture(t, store, "UPDATE launch_observations SET expires_at_ms=2600")
				case "settled":
					editResumeFixture(t, store, "UPDATE launch_observations SET status='settled'")
				case "preferences":
					editResumeFixture(t, store, "INSERT INTO identity_session_preferences(identity_id,preferred_harness) VALUES (?,'pi')", bindingOwnerID)
				case "ended":
					editResumeFixture(t, store, "UPDATE bindings SET runtime_state='ended',last_transition='ended'")
				case "refusal":
					editResumeFixture(t, store, `UPDATE bindings SET runtime_start_refusal=json_object(
						'driver',?,'session','other','reason','admission_refused','atMs',2810)`, driver)
				case "already learned":
					writeCapturedStart(t, store, intent, child, currentDigestBinding(t, store), true)
				case "pending generation":
					editResumeFixture(t, store, "UPDATE identity_session_preferences SET resume_pending_at_ms=2501")
				case "different session":
					editResumeFixture(t, store, "UPDATE bindings SET observed_provider_session_id='another'")
				}
				before := resumeFixtureSnapshot(t, store, bindingOwnerID)
				writeCapturedStart(t, store, intent, child, captured, false)
				if !reflect.DeepEqual(before, resumeFixtureSnapshot(t, store, bindingOwnerID)) {
					t.Fatal("refused start changed resume state")
				}
			})
		}
	}
}

func TestResumedPromptAfterUsageAdmitsCurrentTurnAndCapturesReply(t *testing.T) {
	for _, driver := range []core.DriverName{core.DriverCodex, core.DriverClaude} {
		t.Run(string(driver), func(t *testing.T) {
			parallelStorageFixture(t)
			store := bindingFixture(t)
			ctx := t.Context()
			publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			mode := "default"
			if driver == core.DriverCodex {
				mode = "embedded"
			}
			old := `{"model":"old-model","activity":{"session":"` + savedResumeSession + `","pid":501,"start":"previous","state":"idle","turn":null,"sinceMs":2000,"lastActivityMs":2000}}`
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences
				(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state,channel)
				VALUES(?,?,?,?,?,3,?,0)`, bindingOwnerID, driver, driver, mode, savedResumeSession, old)
			intent := pendingResumeFixture(t, store, 601, 2500)
			runtime := core.ProcessIncarnation{PID: 602, StartIdentity: "current"}
			b := admitCodexFixture(t, store, intent, runtime)
			if b == nil {
				t.Fatal("resume not admitted")
			}
			target, err := store.ReadRuntimeUsageTarget(ctx, bindingOwnerID)
			if err != nil || target == nil {
				t.Fatalf("usage target: %v %v", target, err)
			}
			next := core.ResumeDriverState{Version: 3, JSON: strings.TrimSuffix(old, "}") + `,"usage":{"tokens":1,"windowTokens":100,"observedAtMs":3100}}`}
			if ok, err := store.CommitRuntimeUsage(ctx, core.RuntimeUsageObservation{Expected: *target, NextState: &next, ObservedAtMs: 3100}); err != nil || !ok {
				t.Fatalf("usage: %v %v", ok, err)
			}
			stop := ports.HookCapturePreparation{Expected: *b, Owner: intent.Owner, Runtime: runtime, Driver: driver,
				ProviderSession: savedResumeSession, ObservedAtMs: 3200, Final: &core.HookFinalText{Text: "reply", OriginalBytes: 5}}
			if driver == core.DriverCodex {
				stop.Turn = new("current-turn")
			}
			early, err := store.PrepareHookCapture(ctx, stop)
			if err != nil || early == nil || early.Capture.Admitted != core.HookCaptureNoAdmittedStart {
				t.Fatalf("unstarted Stop: %+v %v", early, err)
			}
			if driver == core.DriverCodex {
				event := ports.CodexHookObservation{Expected: *b, Owner: intent.Owner, Runtime: runtime, Mode: core.ResumeRuntimeEmbedded,
					Session: savedResumeSession, Turn: *stop.Turn, Prompt: new("prompt"), Model: "new-model",
					Kind: core.CodexHookTurnStarted, ObservedAtMs: 3300}
				observeCodexFixture(t, store, event, true)
			} else {
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().ObserveDigestPrompt(ports.DigestPromptObservation{Expected: *b, Owner: intent.Owner, Runtime: runtime,
						ProviderSession: savedResumeSession, Prompt: new("prompt"), ObservedAtMs: 3300})
					requireBindingChange(t, ok, err, true)
					return nil
				})
			}
			check := func(want core.DigestPhase) {
				t.Helper()
				if err := store.Read(ctx, func(tx ports.StoreTx) error {
					display, err := tx.Bindings().ReadRuntimeDisplay(bindingOwnerID)
					if err != nil {
						return err
					}
					if display == nil || display.Activity == nil || display.Activity.Phase != want ||
						display.Activity.Runtime != runtime || display.Activity.Session != savedResumeSession ||
						display.Usage == nil || display.Usage.ObservedAtMs != 3100 {
						t.Fatalf("want current %s with usage: %+v", want, display)
					}
					if driver == core.DriverCodex && (display.ObservedModel == nil || display.ObservedModel.Model != "new-model") {
						t.Fatalf("prompt model: %+v", display.ObservedModel)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			check("working")
			stop.ObservedAtMs = 3400
			event, err := store.PrepareHookCapture(ctx, stop)
			if err != nil || event == nil || event.Capture.Batch == nil {
				t.Fatalf("Stop: %+v %v", event, err)
			}
			if receipt, err := store.CommitCapture(ctx, *event); err != nil || receipt.Outcome != core.HookCaptureCommitted {
				t.Fatalf("receipt: %+v %v", receipt, err)
			}
			check("idle")
			var text string
			if err := store.db.QueryRowContext(ctx, `SELECT r.text FROM recent_responses r
				JOIN capture_entries e ON e.response_sequence=r.sequence
				WHERE e.batch_id=? AND r.identity_id=? AND r.session_id=?`,
				*event.Capture.Batch, bindingOwnerID, savedResumeSession).Scan(&text); err != nil || text != "reply" {
				t.Fatalf("chat reply: %q %v", text, err)
			}
		})
	}
}

func TestFirstCodexPromptAfterUsageRefusesChangedSelection(t *testing.T) {
	for name, change := range map[string]string{
		"newer resume":     "resume_pending_at_ms=2501",
		"stale":            "stale_at_ms=3001",
		"different thread": "provider_session_id='different'",
		"different mode":   "runtime_mode='shared'",
		"channel":          "channel=1",
	} {
		t.Run(name, func(t *testing.T) {
			parallelStorageFixture(t)
			store, intent, child := startRaceFixture(t, core.DriverCodex, "resume")
			b := admitCodexFixture(t, store, intent, child)
			if b == nil {
				t.Fatal("resume not admitted")
			}
			editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state_version=2,
				driver_state='{"usage":{"tokens":1,"windowTokens":100,"observedAtMs":3100}}',`+change)
			before := resumeFixtureSnapshot(t, store, bindingOwnerID)
			observeCodexFixture(t, store, ports.CodexHookObservation{Expected: *b, Owner: intent.Owner, Runtime: child, Mode: core.ResumeRuntimeEmbedded,
				Session: savedResumeSession, Turn: "new", Kind: core.CodexHookTurnStarted, ObservedAtMs: 3300}, false)
			if !reflect.DeepEqual(before, resumeFixtureSnapshot(t, store, bindingOwnerID)) {
				t.Fatal("refused prompt mutated selection")
			}
		})
	}
}

func TestVerifiedSessionRefusesSupersededProof(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, change string
		afterProof   bool
	}{
		{"replaced process", "UPDATE bindings SET runtime_start_identity='successor'", true},
		{"changed preferences", "UPDATE identity_session_preferences SET preferred_harness='codex'", true},
		{"changed owner", "UPDATE bindings SET launch_owner_pid=121,launch_owner_start_identity='other'", true},
		{"pending resume", "UPDATE identity_session_preferences SET resume_pending_at_ms=2500", false},
		{"stale selection", "UPDATE identity_session_preferences SET stale_at_ms=2500", false},
		{"other driver", "UPDATE identity_session_preferences SET remembered_harness='agy'", false},
		{"unadmitted owner", "UPDATE bindings SET launch_owner_pid=121,launch_owner_start_identity='other'", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			b := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			first := initialSessionTestInput(resumeFixtureSnapshot(t, store, b.IdentityID), core.DriverClaude)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().AdoptInitialSession(first)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			if !tc.afterProof {
				editResumeFixture(t, store, tc.change)
			}
			next := initialSessionTestInput(resumeFixtureSnapshot(t, store, b.IdentityID), core.DriverClaude)
			next.ProviderSession = "successor-session"
			if tc.afterProof {
				editResumeFixture(t, store, tc.change)
			}
			before, cursor := resumeFixtureSnapshot(t, store, b.IdentityID), roomFixtureCursor(t, store)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().LearnVerifiedSession(next)
				requireBindingChange(t, ok, err, false)
				return nil
			})
			if !reflect.DeepEqual(before, resumeFixtureSnapshot(t, store, b.IdentityID)) || roomFixtureCursor(t, store) != cursor {
				t.Fatal("refused proof changed durable state")
			}
		})
	}
}

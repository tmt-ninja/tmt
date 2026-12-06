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

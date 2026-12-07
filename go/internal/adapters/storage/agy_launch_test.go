package storage

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestManagedAgyStartupStagesAndFencesExactForeground(t *testing.T) {
	parallelStorageFixture(t)
	for _, name := range []string{"early", "conflicting stage", "stale foreground", "late", "first prompt", "reaped",
		"pty early", "pty stale foreground", "pty late", "pty first prompt",
		// A fresh managed launch in an approved external pane is fenced like
		// tmux (native has no host gate in prepare_launch or storage).
		"external early", "external stale foreground", "external late", "external first prompt"} {
		t.Run(name, func(t *testing.T) {
			store, key := piHookFixture(t)
			scenario, builtin := strings.CutPrefix(name, "pty ")
			if builtin {
				key.Host = "pty"
				editResumeFixture(t, store, "UPDATE bindings SET transport='pty'")
			}
			if external, ok := strings.CutPrefix(name, "external "); ok {
				scenario = external
				key.Host = "fixture"
				editResumeFixture(t, store, "UPDATE bindings SET transport='fixture'")
			}
			target := func() ports.AgyHookTarget {
				t.Helper()
				var found *ports.AgyHookTarget
				if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
					var err error
					found, err = tx.Bindings().ReadAgyHookTarget(key)
					return err
				}); err != nil || found == nil {
					t.Fatalf("Antigravity target = %+v: %v", found, err)
				}
				return *found
			}
			owner := core.ProcessIncarnation{PID: 42, StartIdentity: "owner"}
			child := core.ProcessIncarnation{PID: 120, StartIdentity: "agy-child"}
			start := ports.AgyStartupObservation{Target: target(), Owner: &owner, Runtime: child,
				Session: "agy-test", ObservedAtMs: 10000, Model: new("gemini-2.5-pro-high")}
			intent := ports.LaunchIntent{Expected: start.Target.Binding, Owner: owner, Driver: agyDriver,
				CreatedAtMs: 9000, ExpiresAtMs: 20000}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().CreateLaunchIntent(intent)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			observe := func(input ports.AgyStartupObservation, want bool) {
				t.Helper()
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().ObserveAgyStartup(input)
					requireBindingChange(t, ok, err, want)
					return nil
				})
			}
			admit := func(runtime core.ProcessIncarnation, exited bool) *core.Binding {
				t.Helper()
				var got *core.Binding
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					var err error
					got, err = tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: intent,
						Runtime: runtime, Channel: new(false), ObservedAtMs: 11000, AlreadyExited: exited})
					return err
				})
				return got
			}

			wrong := start
			wrong.Owner = &core.ProcessIncarnation{PID: owner.PID, StartIdentity: "reused-owner"}
			before := noticeChanges(t, store)
			observe(wrong, false)
			requireNoNoticeWrites(t, store, before)
			if builtin {
				invalid := start
				invalid.FirstPreInvocation = true
				observe(invalid, false)
				invalid.Owner = nil
				observe(invalid, false)
				invalid.FirstPreInvocation, invalid.InitialAdoption = false, true
				observe(invalid, false)
				requireNoNoticeWrites(t, store, before)
			}
			if scenario == "first prompt" {
				first := start
				first.FirstPreInvocation = true
				before := noticeChanges(t, store)
				observe(first, false)
				first.Owner = nil
				observe(first, false)
				requireNoNoticeWrites(t, store, before)
			}
			if scenario != "late" && scenario != "first prompt" {
				observe(start, true)
				if got := target().Binding.Session; got.Runtime != nil || got.ProviderSessionID != nil || got.LaunchOwner != nil {
					t.Fatalf("early staging learned a session: %+v", got)
				}
				row := piStoredRow(t, store, "launch_observations")
				if !strings.Contains(row, `"pending"`) || !strings.Contains(row, `"not_admitted"`) ||
					!strings.Contains(row, `noStartupIdle`) {
					t.Fatalf("unexpected native pending shape: %s", row)
				}
				before := noticeChanges(t, store)
				repeat := start
				repeat.ObservedAtMs++
				repeat.Model = new("ignored")
				observe(repeat, true)
				requireNoNoticeWrites(t, store, before)
				if got := piStoredRow(t, store, "launch_observations"); got != row {
					t.Fatalf("replay changed pending row: %s", got)
				}
			}
			switch scenario {
			case "conflicting stage", "stale foreground":
				if scenario == "conflicting stage" {
					conflict := start
					conflict.Session = "different"
					observe(conflict, false)
				} else if got := admit(core.ProcessIncarnation{PID: child.PID, StartIdentity: "reused-child"}, false); got != nil {
					t.Fatalf("admitted stale staged child: %+v", got)
				}
				if got := admit(child, false); got != nil || target().Binding.Session.Runtime != nil {
					t.Fatalf("settled conflict admitted a child: %+v", got)
				}
				if row := piStoredRow(t, store, "launch_observations"); !strings.Contains(row, `"settled"`) || !strings.Contains(row, `"conflict"`) {
					t.Fatalf("missing native conflict: %s", row)
				}
				return
			}
			binding := admit(child, scenario == "reaped")
			if binding == nil || binding.Session.Runtime == nil || *binding.Session.Runtime != child ||
				binding.Session.LaunchOwner == nil || *binding.Session.LaunchOwner != owner {
				t.Fatalf("foreground binding = %+v", binding)
			}
			if scenario == "reaped" {
				if binding.Session.RuntimeState != "ended" || binding.Session.ProviderSessionID != nil {
					t.Fatalf("reaped process learned a staged session: %+v", binding.Session)
				}
				return
			}
			if scenario == "late" || scenario == "first prompt" {
				if binding.Session.ProviderSessionID != nil {
					t.Fatalf("sessionless launch invented a session: %+v", binding.Session)
				}
				wrong := start
				wrong.Target, wrong.ObservedAtMs = target(), 12000
				wrong.FirstPreInvocation = scenario == "first prompt"
				wrong.Runtime.StartIdentity = "reused-child"
				before := noticeChanges(t, store)
				observe(wrong, false)
				requireNoNoticeWrites(t, store, before)
				wrong.Runtime = child
				stale := wrong
				stale.Target.PreferencesFingerprint = "stale"
				observe(stale, false)
				requireNoNoticeWrites(t, store, before)
				observe(wrong, true)
			}
			got := target().Binding
			if got.Session.ProviderSessionID == nil || *got.Session.ProviderSessionID != start.Session {
				t.Fatalf("exact Antigravity session not learned: %+v", got)
			}
			if scenario == "first prompt" && (got.Session.LastTransition == nil ||
				*got.Session.LastTransition != string(core.LaunchTransitionResumed)) {
				t.Fatalf("first prompt did not name the owned launch as Resumed: %+v", got.Session)
			}
			var document string
			var version int
			if err := store.db.QueryRowContext(t.Context(), "SELECT driver_state,driver_state_version FROM identity_session_preferences").Scan(&document, &version); err != nil ||
				version != 6 || !strings.Contains(document, `"noStartupIdle":{"session":"agy-test","pid":120,"start":"agy-child"}`) ||
				strings.Contains(document, `"activity"`) {
				t.Fatalf("managed Antigravity state = %d %s: %v", version, document, err)
			}
			if scenario == "first prompt" {
				start.ObservedAtMs = 12000
				testOwnedAgyActivityFence(t, store, target, start)
			}
		})
	}
}

// Native admit_foreground accepts staged startup only for the resumed key.
func TestManagedAgyResumeConsumesOnlyExactStagedStartup(t *testing.T) {
	parallelStorageFixture(t)
	const session = "11111111-1111-4111-8111-111111111111"
	for _, staged := range []string{session, "22222222-2222-4222-8222-222222222222"} {
		t.Run(staged, func(t *testing.T) {
			store, key := piHookFixture(t)
			target := func() ports.AgyHookTarget {
				t.Helper()
				var got *ports.AgyHookTarget
				if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
					var err error
					got, err = tx.Bindings().ReadAgyHookTarget(key)
					return err
				}); err != nil || got == nil {
					t.Fatalf("Agy hook target = %+v: %v", got, err)
				}
				return *got
			}
			binding := target().Binding
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences
				(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
				VALUES (?,'agy','agy','default',?,1)`, binding.IdentityID, session)
			var intent *ports.LaunchIntent
			owner := core.ProcessIncarnation{PID: 42, StartIdentity: "owner"}
			child := core.ProcessIncarnation{PID: 120, StartIdentity: "agy-child"}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				current, err := repo.ReadResume(binding.IdentityID)
				if err != nil || current == nil {
					t.Fatalf("Agy resume snapshot = %+v: %v", current, err)
				}
				intent, err = repo.BeginResumeLaunch(ports.LaunchIntent{Expected: binding, Owner: owner, Driver: agyDriver,
					CreatedAtMs: 9000, ExpiresAtMs: 20000, Resume: &core.ResumeExpectation{
						IdentityID: binding.IdentityID, Driver: agyDriver, ProviderSession: session, Fence: current.Fence,
						ResumePlan: core.ResumePlan{Channel: new(false)},
					}})
				if err != nil || intent == nil {
					t.Fatalf("Agy begin = %+v: %v", intent, err)
				}
				return nil
			})
			frozen := target()
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{Target: frozen, Owner: &owner,
					Runtime: child, Session: staged, ObservedAtMs: 10000})
				requireBindingChange(t, ok, err, true)
				return nil
			})
			var admitted *core.Binding
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				var err error
				admitted, err = tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: *intent, Runtime: child, ObservedAtMs: 11000, Channel: new(false)})
				return err
			})
			var remembered string
			var pending *uint64
			var channel bool
			if err := store.db.QueryRowContext(t.Context(), `SELECT provider_session_id,resume_pending_at_ms,channel
				FROM identity_session_preferences WHERE identity_id=?`, binding.IdentityID).Scan(&remembered, &pending, &channel); err != nil {
				t.Fatal(err)
			}
			launch := piStoredRow(t, store, "launch_observations")
			if staged != session {
				if admitted != nil || remembered != session || !channel || pending == nil || *pending != intent.CreatedAtMs ||
					!strings.Contains(launch, `"conflict"`) || !reflect.DeepEqual(target().Binding, binding) {
					t.Fatalf("conflicting staged session changed the exact resume: %+v, %s, %v, %s", admitted, remembered, pending, launch)
				}
				return
			}
			if admitted == nil || admitted.Session.ProviderSessionID == nil || *admitted.Session.ProviderSessionID != session ||
				admitted.Session.LastTransition == nil || *admitted.Session.LastTransition != "resumed" ||
				remembered != session || channel || pending != nil || !strings.Contains(launch, `"admitted"`) {
				t.Fatalf("exact staged resume was not learned: %+v, %s, %v, %s", admitted, remembered, pending, launch)
			}
		})
	}
}

// Native settle_resume_after_exit checks the exact launched key and current
// remembered session. A newer pending generation still belongs to its owner.
func TestManagedAgyResumeExitFencesCoordinateAndGeneration(t *testing.T) {
	parallelStorageFixture(t)
	const session = "11111111-1111-4111-8111-111111111111"
	for _, tc := range []struct {
		name, drift     string
		driver          core.DriverName
		beforeAdmission bool
	}{
		{name: "session", drift: "UPDATE identity_session_preferences SET provider_session_id='other'"},
		{name: "mode", drift: "UPDATE identity_session_preferences SET runtime_mode='other'"},
		{name: "generation", drift: "UPDATE identity_session_preferences SET resume_pending_at_ms=9001"},
		{name: "owner", drift: "UPDATE bindings SET launch_owner_start_identity='other-owner'"},
		{name: "child", drift: "UPDATE bindings SET runtime_start_identity='other-child'"},
		{name: "launch generation", drift: "UPDATE launch_observations SET created_at_ms=8999"},
		{name: "Agy before admission keeps full hash", beforeAdmission: true,
			drift: `UPDATE identity_session_preferences SET driver_state='{"model":"sample"}',driver_state_version=1`},
		{name: "Codex live keeps full hash", driver: core.DriverCodex,
			drift: `UPDATE identity_session_preferences SET driver_state='{"model":"sample"}',driver_state_version=1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key := piHookFixture(t)
			var intent *ports.LaunchIntent
			driver, mode := agyDriver, "default"
			if tc.driver != "" {
				driver, mode = tc.driver, string(core.ResumeRuntimeEmbedded)
			}
			owner := core.ProcessIncarnation{PID: 42, StartIdentity: "owner"}
			child := core.ProcessIncarnation{PID: 120, StartIdentity: "agy-child"}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				target, err := repo.ReadAgyHookTarget(key)
				if err != nil || target == nil {
					t.Fatalf("Agy target = %+v: %v", target, err)
				}
				binding := target.Binding
				rows := repo.(bindingRows)
				if err := rows.rememberDriverSession(binding.IdentityID, driver, mode, session, nil, nil); err != nil {
					return err
				}
				current, err := repo.ReadResume(binding.IdentityID)
				if err != nil || current == nil {
					t.Fatalf("Agy resume snapshot = %+v: %v", current, err)
				}
				intent, err = repo.BeginResumeLaunch(ports.LaunchIntent{Expected: binding, Owner: owner, Driver: driver,
					CreatedAtMs: 9000, ExpiresAtMs: 20000, Resume: &core.ResumeExpectation{
						IdentityID: binding.IdentityID, Driver: driver, ProviderSession: session, Fence: current.Fence,
					}})
				if err != nil || intent == nil {
					t.Fatalf("Agy begin = %+v: %v", intent, err)
				}
				if tc.beforeAdmission {
					return nil
				}
				admitted, err := repo.AdmitLaunch(ports.LaunchAdmission{Intent: *intent, Runtime: child, ObservedAtMs: 11000})
				if err != nil || admitted == nil {
					t.Fatalf("Agy admit = %+v: %v", admitted, err)
				}
				return nil
			})
			editResumeFixture(t, store, tc.drift)
			before := noticeChanges(t, store)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				stale, err := tx.Bindings().SettleResumeLaunch(ports.ResumeLaunchExit{
					Intent: *intent, Runtime: child, ObservedAtMs: 12000, ExitStatus: 31,
					HooksInstalled: true, BeforeAdmission: tc.beforeAdmission,
				})
				requireBindingChange(t, stale, err, false)
				return nil
			})
			requireNoNoticeWrites(t, store, before)
		})
	}
}

func TestManagedAgyReplayFencesCurrentSnapshot(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, mutation string
		writeFailure   bool
	}{
		{name: "binding drift", mutation: "UPDATE bindings SET pane_incarnation='changed'"},
		{name: "preference drift", mutation: "UPDATE identity_session_preferences SET channel=1"},
		{name: "settlement failure", writeFailure: true, mutation: `CREATE TRIGGER fail_agy_replay
			BEFORE UPDATE ON launch_observations BEGIN SELECT RAISE(ABORT,'fixture: settle failed'); END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key := piHookFixture(t)
			editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',last_transition='resumed',
				runtime_pid=120,runtime_start_identity='agy-child',observed_provider_session_id='agy-test',
				launch_owner_pid=42,launch_owner_start_identity='owner'`)
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,
				remembered_harness,runtime_mode,provider_session_id,channel)
				SELECT identity_id,'agy','agy','default','agy-test',0 FROM bindings`)
			editResumeFixture(t, store, `INSERT INTO launch_observations(binding_id,preferences_fingerprint,
				owner_pid,owner_start,driver,created_at_ms,expires_at_ms,status)
				SELECT id,?,42,'owner','agy',100,200,'admitted' FROM bindings`, strings.Repeat("a", 64))
			var target *ports.AgyHookTarget
			if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				target, err = tx.Bindings().ReadAgyHookTarget(key)
				return err
			}); err != nil || target == nil {
				t.Fatalf("named replay target = %+v: %v", target, err)
			}
			editResumeFixture(t, store, tc.mutation)
			before, observations, cursor := agyStartupRows(t, store),
				piStoredRow(t, store, "launch_observations"), roomFixtureCursor(t, store)
			err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveAgyStartup(ports.AgyStartupObservation{
					Target: *target, Owner: target.Binding.Session.LaunchOwner, Runtime: *target.Binding.Session.Runtime,
					Session: "agy-test", ObservedAtMs: 10_000, Model: new("gemini-next"),
				})
				if ok {
					t.Error("replay admitted despite drift or failure")
				}
				return err
			})
			if tc.writeFailure {
				if err == nil || !strings.Contains(err.Error(), "fixture: settle failed") {
					t.Fatalf("settlement error = %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if agyStartupRows(t, store) != before || piStoredRow(t, store, "launch_observations") != observations ||
				roomFixtureCursor(t, store) != cursor {
				t.Fatal("refused or rolled-back replay changed durable rows")
			}
		})
	}
}

func TestAgyContinuationFencesScopeAndRemembersWithoutSelecting(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name, mutation, state, transition string
		edit                              func(*ports.AgySessionContinuation)
		admitted, writeFailure, unnamed   bool
	}{
		{name: "replace foreign current", admitted: true},
		{name: "name an unnamed runtime with no current session", admitted: true, unnamed: true},
		{name: "wrong owner", edit: func(event *ports.AgySessionContinuation) { event.Owner.StartIdentity = "wrong-owner" }},
		{name: "wrong runtime", edit: func(event *ports.AgySessionContinuation) { event.Runtime.StartIdentity = "wrong-runtime" }},
		{name: "running state", state: "running"},
		{name: "ended state", state: "ended"},
		{name: "unknown started transition", transition: "started"},
		{name: "binding drift", mutation: "UPDATE bindings SET pane_incarnation='changed'"},
		{name: "current drift", mutation: "UPDATE identity_session_preferences SET channel=0"},
		{name: "retained drift", mutation: "UPDATE identity_resume_records SET channel=1"},
		{name: "remember failure", writeFailure: true, mutation: `CREATE TRIGGER fail_agy_continue
			BEFORE UPDATE ON identity_session_preferences BEGIN SELECT RAISE(ABORT,'fixture: remember failed'); END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key := piHookFixture(t)
			state, transition := tc.state, tc.transition
			if state == "" {
				state = "unknown"
			}
			if transition == "" {
				transition = "cleared"
			}
			var oldKey *string
			if !tc.unnamed {
				oldKey = new("old-key")
			}
			editResumeFixture(t, store, `UPDATE bindings SET runtime_state=?,last_transition=?,
				runtime_pid=120,runtime_start_identity='agy-child',observed_provider_session_id=?,
				launch_owner_pid=42,launch_owner_start_identity='owner'`, state, transition, oldKey)
			if tc.unnamed {
				editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel)
					SELECT identity_id,'codex',1 FROM bindings`)
			} else {
				editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,
					remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state,stale_at_ms,resume_pending_at_ms,channel)
					SELECT identity_id,'codex','codex','embedded','codex-current',1,'{"model":"native"}',10,20,1 FROM bindings`)
			}
			editResumeFixture(t, store, `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id,
				driver_state_version,driver_state,channel)
				SELECT identity_id,'agy','default','retained-agy',1,'{"model":"retained"}',0 FROM bindings`)
			editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
				SELECT 'prior',identity_id,id,'agy','old-key',120,'agy-child',100 FROM bindings`)
			handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
			var target *ports.AgyHookTarget
			if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				target, err = tx.Bindings().ReadAgyHookTarget(key)
				return err
			}); err != nil || target == nil {
				t.Fatalf("continuation target = %+v: %v", target, err)
			}
			if tc.mutation != "" {
				editResumeFixture(t, store, tc.mutation)
			}
			before, cursor := agyStartupRows(t, store), roomFixtureCursor(t, store)
			event := ports.AgySessionContinuation{Target: *target, Owner: *target.Binding.Session.LaunchOwner,
				Runtime: *target.Binding.Session.Runtime, Session: "new-key", ObservedAtMs: 10_000}
			if tc.edit != nil {
				tc.edit(&event)
			}
			err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				got, err := tx.Bindings().ContinueAgySession(event)
				if got != tc.admitted {
					t.Errorf("continuation admitted=%t, want %t", got, tc.admitted)
				}
				return err
			})
			var closed *uint64
			if scanErr := store.db.QueryRowContext(t.Context(), "SELECT closed_ms FROM capture_batches WHERE id='prior'").Scan(&closed); scanErr != nil {
				t.Fatal(scanErr)
			}
			assertDigestContinuation(t, store, !tc.admitted || tc.unnamed)
			if !tc.admitted {
				if tc.writeFailure {
					if err == nil || !strings.Contains(err.Error(), "fixture: remember failed") {
						t.Fatalf("continuation error = %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				if closed != nil || agyStartupRows(t, store) != before || roomFixtureCursor(t, store) != cursor {
					t.Fatal("refused continuation changed durable rows")
				}
				return
			}
			if err != nil || closed == nil || *closed != event.ObservedAtMs {
				t.Fatalf("continuation closure = %v, %v", closed, err)
			}
			wantBinding := target.Binding.Session
			wantBinding.RuntimeState, wantBinding.ProviderSessionID = "running", &event.Session
			if got := currentDigestBinding(t, store).Session; !reflect.DeepEqual(got, wantBinding) {
				t.Fatalf("continued binding = %+v, want %+v", got, wantBinding)
			}
			var current, retained string
			if err := store.db.QueryRowContext(t.Context(), `SELECT json_array(preferred_harness,channel,remembered_harness,
				runtime_mode,provider_session_id,driver_state_version,driver_state,stale_at_ms,resume_pending_at_ms)
				FROM identity_session_preferences`).Scan(&current); err != nil {
				t.Fatal(err)
			}
			if err := store.db.QueryRowContext(t.Context(), `SELECT json_group_array(json_array(harness,runtime_mode,provider_session_id,
				driver_state_version,driver_state,stale_at_ms,resume_pending_at_ms,channel)) FROM identity_resume_records`).Scan(&retained); err != nil {
				t.Fatal(err)
			}
			wantCurrent := `["codex",null,"agy","default","new-key",null,null,null,null]`
			wantRetained := fmt.Sprintf(`[["codex","embedded","codex-current",1,%q,10,20,1]]`, `{"model":"native"}`)
			if tc.unnamed {
				wantCurrent, wantRetained = `["codex",1,"agy","default","new-key",null,null,null,null]`, "[]"
			}
			if current != wantCurrent || retained != wantRetained {
				t.Fatalf("continued preferences = %s / %s, want %s / %s", current, retained, wantCurrent, wantRetained)
			}
		})
	}
}

func testOwnedAgyActivityFence(t *testing.T, store *Storage, target func() ports.AgyHookTarget, startup ports.AgyStartupObservation) {
	t.Helper()
	valid := ports.AgyPreInvocationObservation{Target: target(), Runtime: startup.Runtime, Owner: startup.Owner,
		Session: startup.Session, Invocation: 1, ObservedAtMs: startup.ObservedAtMs + 1}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObserveAgyPreInvocation(valid)
		requireBindingChange(t, got, err, true)
		return nil
	})
	valid.Target, valid.Invocation = target(), 2
	valid.ObservedAtMs++
	observeTool := func(event ports.AgyPreInvocationObservation, allowed bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			outcome, err := tx.Bindings().ObserveAgyToolActivity(ports.AgyToolActivityObservation{
				Target: event.Target, Owner: event.Owner, Runtime: event.Runtime, Session: event.Session,
				Kind: ports.AgyApprovalPrompt, ObservedAtMs: event.ObservedAtMs,
			})
			got := outcome.WaitingSinceMs
			// A target whose binding or preferences no longer match what is stored
			// is native's failed CAS, an error; every other refusal is not-current.
			if event.Target.PreferencesFingerprint != valid.Target.PreferencesFingerprint ||
				event.Target.Binding.PanePID != valid.Target.Binding.PanePID {
				if !errors.Is(err, errAgyActivityFence) || outcome.Admitted || got != nil {
					t.Fatalf("tool activity on a moved fence = %+v, %v", outcome, err)
				}
				return nil
			}
			if err != nil || outcome.Admitted != allowed || (got != nil) != allowed || got != nil && *got != event.ObservedAtMs {
				t.Fatalf("tool activity = %+v, %v, allowed %t", outcome, err, allowed)
			}
			return nil
		})
	}
	for _, edit := range []func(*ports.AgyPreInvocationObservation){
		func(p *ports.AgyPreInvocationObservation) { p.Prompt = new("must not be captured") },
		func(p *ports.AgyPreInvocationObservation) { p.Runtime.StartIdentity = "reused-child" },
		func(p *ports.AgyPreInvocationObservation) { p.Session = "foreign" },
		func(p *ports.AgyPreInvocationObservation) { p.Target.PreferencesFingerprint = "stale" },
		func(p *ports.AgyPreInvocationObservation) { p.Target.Binding.PanePID++ },
		func(p *ports.AgyPreInvocationObservation) {
			p.Owner = &core.ProcessIncarnation{PID: startup.Owner.PID, StartIdentity: "reused-owner"}
		},
	} {
		event := valid
		edit(&event)
		before := noticeChanges(t, store)
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			got, err := tx.Bindings().ObserveAgyPreInvocation(event)
			requireBindingChange(t, got, err, false)
			return nil
		})
		requireNoNoticeWrites(t, store, before)
		if event.Prompt != nil {
			continue // Tool observations have no prompt text.
		}
		observeTool(event, false)
		requireNoNoticeWrites(t, store, before)
	}
	observeTool(valid, true)
	// Native observe_bound_main_event_with (provider_hook_command.rs:2553-2760)
	// never compares launch_owner: an unscoped callback from the exact runtime
	// and session is admitted while the owner is retained. The built-in host
	// keeps its exact-owner scope until it is paired (CLI-29g).
	unscoped := valid
	unscoped.Target, unscoped.Owner, unscoped.Invocation = target(), nil, valid.Invocation+1
	unscoped.ObservedAtMs += 2
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObserveAgyPreInvocation(unscoped)
		requireBindingChange(t, got, err, unscoped.Target.Binding.Server.Host != "pty")
		return nil
	})
}

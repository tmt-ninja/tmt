package storage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestLaunchIntentAdmitsMatchingStagedClaudeEvidence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	ctx := t.Context()
	if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
		VALUES (?,'codex','codex','default','older-session',1)`, bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	intent := ports.LaunchIntent{
		Expected: binding, Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "owner"},
		Driver: core.DriverClaude, CreatedAtMs: 2500, ExpiresAtMs: 3000,
	}
	child := core.ProcessIncarnation{PID: 602, StartIdentity: "child"}
	var observed *core.Binding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		for range 2 {
			ok, err := repo.CreateLaunchIntent(intent)
			requireBindingChange(t, ok, err, true)
		}
		wrong := intent
		wrong.ExpiresAtMs++
		ok, err := repo.CreateLaunchIntent(wrong)
		requireBindingChange(t, ok, err, false)
		observed, err = repo.FindByIdentity(bindingOwnerID)
		return err
	})
	if !matchBinding(observed, &binding, false) {
		t.Fatalf("intent creation changed the binding: %+v", observed)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().ObserveLaunchActivity(ports.LaunchActivityObservation{
			Expected: binding, Owner: intent.Owner, Runtime: child, ProviderSession: "new-session",
			Transition: core.LaunchTransitionResumed, InitialIdle: true, ObservedAtMs: 2600,
		})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	attempt := ports.LaunchAdmission{Intent: intent, Runtime: child, ObservedAtMs: 2700}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		mismatch := attempt
		mismatch.Runtime.StartIdentity = "reused-child"
		if got, err := repo.AdmitLaunch(mismatch); err != nil || got != nil {
			t.Fatalf("mismatched staged runtime = %+v, %v", got, err)
		}
		mismatch = attempt
		mismatch.Intent.Owner.StartIdentity = "reused-owner"
		if got, err := repo.AdmitLaunch(mismatch); err != nil || got != nil {
			t.Fatalf("mismatched owner = %+v, %v", got, err)
		}
		mismatch = attempt
		mismatch.ObservedAtMs = intent.ExpiresAtMs
		if got, err := repo.AdmitLaunch(mismatch); err != nil || got != nil {
			t.Fatalf("expired launch = %+v, %v", got, err)
		}
		return nil
	})
	if _, err := store.db.ExecContext(ctx, "UPDATE identity_session_preferences SET channel=0 WHERE identity_id=?", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		if got, err := tx.Bindings().AdmitLaunch(attempt); err != nil || got != nil {
			t.Fatalf("changed preferences admitted stale launch: %+v, %v", got, err)
		}
		return nil
	})
	if _, err := store.db.ExecContext(ctx, "UPDATE identity_session_preferences SET channel=1 WHERE identity_id=?", bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		admitted, err := tx.Bindings().AdmitLaunch(attempt)
		if err != nil {
			return err
		}
		if admitted == nil || admitted.Session.RuntimeState != "running" || admitted.Session.Runtime == nil ||
			*admitted.Session.Runtime != child || admitted.Session.LaunchOwner == nil || *admitted.Session.LaunchOwner != intent.Owner ||
			admitted.Session.ProviderSessionID == nil || *admitted.Session.ProviderSessionID != "new-session" ||
			admitted.Session.LastTransition == nil || *admitted.Session.LastTransition != string(core.LaunchTransitionResumed) {
			t.Fatalf("admitted binding = %+v", admitted)
		}
		return nil
	})
	var driver, session, document string
	if err := store.db.QueryRowContext(ctx, `SELECT remembered_harness,provider_session_id,driver_state
		FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).Scan(&driver, &session, &document); err != nil {
		t.Fatal(err)
	}
	var state struct {
		Activity launchActivity `json:"activity"`
	}
	if err := json.Unmarshal([]byte(document), &state); err != nil || state.Activity.SinceMs != 2600 ||
		state.Activity.State != "idle" || session != "new-session" || driver != "claude" {
		t.Fatalf("session preferences = %q %q %+v, %v", driver, session, state, err)
	}
	var oldSession string
	var channel bool
	err := store.db.QueryRowContext(ctx, `SELECT provider_session_id,channel
		FROM identity_resume_records WHERE identity_id=? AND harness='codex'`, bindingOwnerID).Scan(&oldSession, &channel)
	if err != nil || oldSession != "older-session" || !channel {
		t.Fatalf("previous provider record = %q %t, %v", oldSession, channel, err)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		if got, err := tx.Bindings().AdmitLaunch(attempt); err != nil || got != nil {
			t.Fatalf("admission replay = %+v, %v", got, err)
		}
		return nil
	})
}

func TestLaunchAdmissionWithoutStagedEvidenceDoesNotInventSessionOrActivity(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	intent := ports.LaunchIntent{
		Expected: binding, Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "owner"},
		Driver: core.DriverCodex, CreatedAtMs: 2500, ExpiresAtMs: 3000,
	}
	attempt := ports.LaunchAdmission{
		Intent: intent, Runtime: core.ProcessIncarnation{PID: 602, StartIdentity: "child"}, ObservedAtMs: 2700,
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		if got, err := repo.AdmitLaunch(attempt); err != nil || got != nil {
			t.Fatalf("missing intent admitted runtime: %+v, %v", got, err)
		}
		bad := intent
		bad.Driver = core.DriverName("unregistered")
		ok, err := repo.CreateLaunchIntent(bad)
		requireBindingChange(t, ok, err, false)
		ok, err = repo.CreateLaunchIntent(intent)
		requireBindingChange(t, ok, err, true)
		return nil
	})

	// Fault the last write to demonstrate that the runtime update rolls back.
	if _, err := store.db.ExecContext(t.Context(), `CREATE TRIGGER reject_admission BEFORE UPDATE ON launch_observations
		WHEN NEW.status='admitted' BEGIN SELECT RAISE(ABORT,'fixture admission rollback'); END`); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		_, err := tx.Bindings().AdmitLaunch(attempt)
		return err
	}); err == nil {
		t.Fatal("admission with a failed final write unexpectedly succeeded")
	}
	if _, err := store.db.ExecContext(t.Context(), "DROP TRIGGER reject_admission"); err != nil {
		t.Fatal(err)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		current, err := repo.FindByIdentity(bindingOwnerID)
		if err != nil || !matchBinding(current, &binding, false) {
			t.Fatalf("runtime was changed despite rollback: %+v, %v", current, err)
		}
		got, err := repo.AdmitLaunch(attempt)
		if err != nil || got == nil || got.Session.RuntimeState != "running" || got.Session.Runtime == nil ||
			*got.Session.Runtime != attempt.Runtime || got.Session.ProviderSessionID != nil {
			t.Fatalf("sessionless admission = %+v, %v", got, err)
		}
		return nil
	})
	var count int
	if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM identity_session_preferences").Scan(&count); err != nil || count != 0 {
		t.Fatalf("sessionless admission invented preferences: %d, %v", count, err)
	}
	var status string
	if err := store.db.QueryRowContext(t.Context(), "SELECT status FROM launch_observations WHERE binding_id=?", binding.ID).
		Scan(&status); err != nil || status != "admitted" {
		t.Fatalf("launch intent status = %q, %v", status, err)
	}
}

func TestLaunchAdmissionCodexLeaseAndChannelAreAtomic(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	enabled := true
	attempt := ports.LaunchAdmission{
		Intent: ports.LaunchIntent{
			Expected: binding, Driver: core.DriverCodex,
			Owner:       core.ProcessIncarnation{PID: 601, StartIdentity: "owner"},
			CreatedAtMs: 2500, ExpiresAtMs: 3000,
		},
		Runtime:      core.ProcessIncarnation{PID: 602, StartIdentity: "child"},
		ObservedAtMs: 2700, LeaseSession: savedResumeSession, Channel: &enabled,
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		ok, err := repo.CreateLaunchIntent(attempt.Intent)
		requireBindingChange(t, ok, err, true)
		// An empty lease is the failed-proof admission native still makes
		// (TestCodexLeaseProofFailureStillAdmitsWithItsChannel).
		for _, lease := range []string{"arn", "00000000-0000-0000-0000-000000000000"} {
			refused := attempt
			refused.LeaseSession = lease
			if got, err := repo.AdmitLaunch(refused); err != nil || got != nil {
				t.Fatalf("lease %q was accepted: %+v, %v", lease, got, err)
			}
		}
		wrong := attempt
		wrong.Intent.Owner.StartIdentity = "different-owner"
		if got, err := repo.AdmitLaunch(wrong); err != nil || got != nil {
			t.Fatalf("lease crossed intent owner: %+v, %v", got, err)
		}
		return nil
	})
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences (identity_id,preferred_harness,channel)
		VALUES (?,'codex',0)`, bindingOwnerID)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		if got, err := tx.Bindings().AdmitLaunch(attempt); err != nil || got != nil {
			t.Fatalf("lease crossed the preferences fence: %+v, %v", got, err)
		}
		return nil
	})
	editResumeFixture(t, store, "DELETE FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID)
	editResumeFixture(t, store, `CREATE TRIGGER reject_channel_admission BEFORE UPDATE ON launch_observations
		WHEN NEW.status='admitted' BEGIN SELECT RAISE(ABORT,'fixture channel rollback'); END`)
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		_, err := tx.Bindings().AdmitLaunch(attempt)
		return err
	}); err == nil {
		t.Fatal("channel admission committed despite failure of its final write")
	}
	editResumeFixture(t, store, "DROP TRIGGER reject_channel_admission")
	rolledBack := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if rolledBack.PreferredDriver != nil || rolledBack.Selected != nil || !matchBinding(rolledBack.PriorBinding, &binding, false) {
		t.Fatalf("channel admission left partial state: %+v", rolledBack)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().AdmitLaunch(attempt)
		if err != nil || got == nil || got.Session.Runtime == nil || *got.Session.Runtime != attempt.Runtime ||
			got.Session.LaunchOwner == nil || *got.Session.LaunchOwner != attempt.Intent.Owner ||
			got.Session.ProviderSessionID == nil || *got.Session.ProviderSessionID != attempt.LeaseSession {
			t.Fatalf("lease did not seed the exact foreground key: %+v, %v", got, err)
		}
		repo := tx.Bindings().(bindingRows)
		stored, err := repo.findLaunchIntent(attempt.Intent)
		if err != nil || stored == nil || stored.status != "admitted" {
			t.Fatalf("admitted observation: %+v, %v", stored, err)
		}
		digest, err := launchPreferencesFingerprint(repo.records, binding.ID)
		if err != nil || stored.digest != digest {
			t.Fatalf("owned channel update did not advance the fingerprint: %+v, %v", stored, err)
		}
		return nil
	})
	var channel bool
	if err := store.db.QueryRowContext(t.Context(), "SELECT channel FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID).
		Scan(&channel); err != nil || !channel {
		t.Fatalf("selected channel preference = %t, %v", channel, err)
	}
	snapshot := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if snapshot.PreferredDriver == nil || *snapshot.PreferredDriver != core.DriverCodex || snapshot.Selected != nil {
		t.Fatalf("lease invented a remembered session: %+v", snapshot)
	}
}

func TestLaunchAdmissionCodexLeaseRefusesDifferentResumeSession(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
		VALUES (?,'codex','codex','shared',?,0)`, bindingOwnerID, savedResumeSession)
	snapshot := resumeFixtureSnapshot(t, store, bindingOwnerID)
	enabled := true
	attempt := ports.LaunchAdmission{
		Intent: ports.LaunchIntent{
			Expected: binding, Driver: core.DriverCodex,
			Owner:       core.ProcessIncarnation{PID: 601, StartIdentity: "owner"},
			CreatedAtMs: 2500, ExpiresAtMs: 3000,
			Resume: &core.ResumeExpectation{IdentityID: bindingOwnerID, Driver: core.DriverCodex,
				ProviderSession: savedResumeSession, Fence: snapshot.Fence},
		},
		Runtime:      core.ProcessIncarnation{PID: 602, StartIdentity: "child"},
		ObservedAtMs: 2700, LeaseSession: "72b23c26-ed83-442b-aa98-f903c034d601", Channel: &enabled,
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CreateLaunchIntent(attempt.Intent)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		_, err := tx.Bindings().AdmitLaunch(attempt)
		return err
	})
	requireResumeFailure(t, err, "RUNTIME_CONFLICT", "resume_drift")
	refused := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if refused.Fence != snapshot.Fence || !matchBinding(refused.PriorBinding, &binding, false) {
		t.Fatalf("conflicting lease changed stored launch evidence: %+v", refused)
	}

	attempt.LeaseSession = savedResumeSession
	attempt.Channel = nil
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().AdmitLaunch(attempt)
		if err != nil || got == nil || got.Session.ProviderSessionID == nil || *got.Session.ProviderSessionID != savedResumeSession ||
			got.Session.LastTransition == nil || *got.Session.LastTransition != string(core.LaunchTransitionResumed) {
			t.Fatalf("matching lease did not admit the exact session: %+v, %v", got, err)
		}
		return nil
	})
	if admitted := resumeFixtureSnapshot(t, store, bindingOwnerID); admitted.Fence != snapshot.Fence {
		t.Fatalf("nil Channel modified remembered preferences: %+v", admitted)
	}
}

func TestLaunchAdmissionChannelKeepsOtherDriverResumeState(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
		VALUES (?,'claude','claude','default','claude-session',1)`, bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO identity_resume_records
		(identity_id,harness,runtime_mode,provider_session_id,channel)
		VALUES (?,'codex','shared',?,1)`, bindingOwnerID, savedResumeSession)
	disabled := false
	attempt := ports.LaunchAdmission{
		Intent: ports.LaunchIntent{
			Expected: binding, Driver: core.DriverCodex,
			Owner:       core.ProcessIncarnation{PID: 601, StartIdentity: "owner"},
			CreatedAtMs: 2500, ExpiresAtMs: 3000,
		},
		Runtime: core.ProcessIncarnation{PID: 602, StartIdentity: "child"}, ObservedAtMs: 2700, Channel: &disabled,
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		ok, err := repo.CreateLaunchIntent(attempt.Intent)
		requireBindingChange(t, ok, err, true)
		admitted, err := repo.AdmitLaunch(attempt)
		if err != nil || admitted == nil || admitted.Session.ProviderSessionID != nil {
			t.Fatalf("channel-off should admit without an observed session: %+v, %v", admitted, err)
		}
		return nil
	})
	selected := resumeFixtureSnapshot(t, store, bindingOwnerID).Selected
	if selected == nil || selected.Driver != core.DriverCodex || selected.ProviderSession != savedResumeSession ||
		selected.Channel == nil || *selected.Channel {
		t.Fatalf("did not restore the prior Codex session and set channel off: %+v", selected)
	}
	var prior string
	var priorChannel bool
	if err := store.db.QueryRowContext(t.Context(), `SELECT provider_session_id,channel FROM identity_resume_records
		WHERE identity_id=? AND harness='claude'`, bindingOwnerID).Scan(&prior, &priorChannel); err != nil ||
		prior != "claude-session" || !priorChannel {
		t.Fatalf("lost the previous driver's exact preference: %q %t, %v", prior, priorChannel, err)
	}
}

func TestFreshClaudeChannelChoicePreservesVerifiedStartup(t *testing.T) {
	parallelStorageFixture(t)
	// Native run_command/admission.rs publishes the selected channel under
	// the launch fence and learns the session only from provider evidence.
	for _, tc := range []struct {
		name    string
		channel bool
		staged  bool
	}{
		{"staged opt in", true, true},
		{"late opt in", true, false},
		{"staged opt out", false, true},
		{"late opt out", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			intent := ports.LaunchIntent{Expected: binding, Driver: core.DriverClaude, CreatedAtMs: 2500, ExpiresAtMs: 3000,
				Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "claude-channel-owner"}}
			attempt := ports.LaunchAdmission{Intent: intent, Runtime: core.ProcessIncarnation{PID: 602, StartIdentity: "claude-channel-child"},
				ObservedAtMs: 2700, Channel: &tc.channel}
			event := ports.LaunchActivityObservation{Expected: binding, Owner: intent.Owner, Runtime: attempt.Runtime,
				ProviderSession: savedResumeSession, Transition: core.LaunchTransitionStarted,
				InitialIdle: true, ObservedAtMs: 2600}
			refuse := func(invalid ports.LaunchAdmission) {
				t.Helper()
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					r := tx.(records)
					var before, after int64
					if err := r.one("SELECT total_changes()").Scan(&before); err != nil {
						return err
					}
					got, err := tx.Bindings().AdmitLaunch(invalid)
					if err != nil || got != nil {
						t.Fatalf("refused Claude admission = %+v, %v", got, err)
					}
					if err := r.one("SELECT total_changes()").Scan(&after); err != nil {
						return err
					}
					if before != after {
						t.Fatalf("refused Claude admission changed rows: %d -> %d", before, after)
					}
					return nil
				})
			}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				ok, err := repo.CreateLaunchIntent(intent)
				requireBindingChange(t, ok, err, true)
				if tc.staged {
					ok, err = repo.ObserveLaunchActivity(event)
					requireBindingChange(t, ok, err, true)
				}
				return nil
			})
			invalidLease := attempt
			invalidLease.LeaseSession = savedResumeSession
			refuse(invalidLease)
			wrongOwner := attempt
			wrongOwner.Intent.Owner.StartIdentity = "other-owner"
			refuse(wrongOwner)
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel)
				VALUES(?,'codex',0)`, bindingOwnerID)
			refuse(attempt)
			editResumeFixture(t, store, "DELETE FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID)

			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				got, err := repo.AdmitLaunch(attempt)
				if err != nil || got == nil || got.Session.RuntimeState != "running" ||
					(got.Session.ProviderSessionID != nil) != tc.staged ||
					tc.staged && *got.Session.ProviderSessionID != savedResumeSession {
					t.Fatalf("fresh Claude admission = %+v, %v", got, err)
				}
				var channel bool
				r := tx.(records)
				err = r.one("SELECT channel FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID).Scan(&channel)
				if err != nil || channel != tc.channel {
					t.Fatalf("fresh Claude channel = %t, %v", channel, err)
				}
				if !tc.staged {
					event.Expected, event.ObservedAtMs = *got, 2800
					ok, err := repo.ObserveLaunchActivity(event)
					requireBindingChange(t, ok, err, true)
				}
				return nil
			})
			current := resumeFixtureSnapshot(t, store, bindingOwnerID)
			if current.Selected == nil || current.Selected.Driver != core.DriverClaude ||
				current.Selected.ProviderSession != savedResumeSession ||
				current.Selected.Channel == nil || *current.Selected.Channel != tc.channel {
				t.Fatalf("Claude startup lost its session or channel preference: %+v", current.Selected)
			}
		})
	}
}

func TestReadSessionLearningUsesOnlyTheNewestUnexpiredLaunch(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	read := func(id core.BindingID, nowMs uint64) *core.SessionLearningDisplay {
		t.Helper()
		cursor := roomFixtureCursor(t, store)
		var result *core.SessionLearningDisplay
		err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			var err error
			result, err = tx.Bindings().ReadSessionLearning(id, nowMs)
			return err
		})
		if err != nil || roomFixtureCursor(t, store) != cursor {
			t.Fatalf("diagnostic read changed the store or failed: %+v %v", result, err)
		}
		return result
	}
	insert := func(owner uint64, start string, created, expires uint64, step, reason, detail *string) {
		t.Helper()
		editResumeFixture(t, store, `INSERT INTO launch_observations(binding_id,preferences_fingerprint,owner_pid,owner_start,
			driver,created_at_ms,expires_at_ms,status,step,reason,detail)
			VALUES(?,lower(hex(zeroblob(32))),?,?,'codex',?,?,'settled',?,?,?)`,
			binding.ID, owner, start, created, expires, step, reason, detail)
	}
	if got := read(binding.ID, 0); got != nil {
		t.Fatalf("binding without launches = %+v", got)
	}
	input, decode, storage := "input", "decode", "storage"
	notAdmitted, workerError := "not_admitted", "worker_error"
	detail := "refused:lifecycle:SessionStart"
	insert(900, "z", 3000, 7000, &input, &notAdmitted, nil)
	insert(800, "z", 3100, 6800, &input, &notAdmitted, nil)
	insert(801, "a", 3100, 6600, &decode, &workerError, nil)
	insert(801, "b", 3100, 6500, &storage, &workerError, &detail)
	if got := read(binding.ID, 3200); got == nil || got.Driver != core.DriverCodex || got.Status != "settled" ||
		got.Step != storage || got.Reason != workerError || got.Detail == nil || *got.Detail != detail {
		t.Fatalf("native ordering chose another launch: %+v", got)
	}
	insert(1, "new", 3200, 6400, nil, nil, nil)
	if got := read(binding.ID, 6399); got != nil {
		t.Fatalf("newer diagnostic-free launch revived old evidence: %+v", got)
	}
	if got := read(binding.ID, 6500); got == nil || got.Step != decode || got.Detail != nil {
		t.Fatalf("strict expiry did not remove launches at their deadline: %+v", got)
	}
	if got := read(bindingID2, 3200); got != nil {
		t.Fatalf("another binding inherited this launch: %+v", got)
	}
	if got := read(binding.ID, 7000); got != nil {
		t.Fatalf("expired diagnostics remained visible: %+v", got)
	}
}

func TestRecordLaunchedExitPreservesFreshDriverWithoutLearningSession(t *testing.T) {
	parallelStorageFixture(t)
	// Native BindingSessionState::record_launched_exit and the initial
	// successful fast exit in run-harness.e2e.test.ts. The next direct
	// preference UPDATE requires the selected-driver row to exist.
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		t.Run(string(driver), func(t *testing.T) {
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			plain, enrolled := false, true
			intent := ports.LaunchIntent{Expected: binding, Driver: driver, CreatedAtMs: 2500, ExpiresAtMs: 3000,
				Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "fast-exit-owner"}}
			attempt := ports.LaunchAdmission{Intent: intent,
				Runtime:      core.ProcessIncarnation{PID: 602, StartIdentity: "fast-exit-child"},
				ObservedAtMs: 2700, Channel: &plain, Observed: ports.LaunchExited}
			observe := func(repo ports.BindingRepo, expected core.Binding) (bool, error) {
				if driver == core.DriverClaude {
					return repo.ObserveLaunchActivity(ports.LaunchActivityObservation{Expected: expected,
						Owner: intent.Owner, Runtime: attempt.Runtime, ProviderSession: savedResumeSession,
						Transition: core.LaunchTransitionStarted, InitialIdle: true, ObservedAtMs: 2600})
				}
				return repo.ObserveCodexHook(ports.CodexHookObservation{Expected: expected,
					Owner: intent.Owner, Runtime: attempt.Runtime, Session: savedResumeSession,
					Mode: core.ResumeRuntimeEmbedded, Kind: core.CodexHookStarted, ObservedAtMs: 2600})
			}
			refuse := func(tx ports.StoreTx, invalid ports.LaunchAdmission) error {
				t.Helper()
				r := tx.(records)
				var before, after int64
				if err := r.one("SELECT total_changes()").Scan(&before); err != nil {
					return err
				}
				got, err := tx.Bindings().AdmitLaunch(invalid)
				if err != nil || got != nil {
					t.Fatalf("refused exited launch = %+v, %v", got, err)
				}
				if err := r.one("SELECT total_changes()").Scan(&after); err != nil {
					return err
				}
				if before != after {
					t.Fatalf("refused exit changed rows: %d -> %d", before, after)
				}
				return nil
			}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				ok, err := repo.CreateLaunchIntent(intent)
				requireBindingChange(t, ok, err, true)
				ok, err = observe(repo, binding)
				requireBindingChange(t, ok, err, true)
				for _, modify := range []func(*ports.LaunchAdmission){
					func(a *ports.LaunchAdmission) { a.LeaseSession = savedResumeSession },
					func(a *ports.LaunchAdmission) { a.Intent.Resume = &core.ResumeExpectation{} },
					func(a *ports.LaunchAdmission) {
						// Codex with its enrolled channel and no lease session is
						// the failed-proof admission native makes
						// (TestCodexLeaseProofFailureStillAdmitsWithItsChannel).
						if a.Channel = &enrolled; driver == core.DriverCodex {
							a.Channel = nil
						}
					},
					func(a *ports.LaunchAdmission) { a.Channel = nil },
					func(a *ports.LaunchAdmission) { a.Intent.Owner.StartIdentity = "replaced-owner" },
					func(a *ports.LaunchAdmission) { a.Intent.Expected.PanePID++ },
					func(a *ports.LaunchAdmission) { a.Runtime.StartIdentity = "recycled-child" },
					func(a *ports.LaunchAdmission) { a.ObservedAtMs = intent.ExpiresAtMs },
				} {
					invalid := attempt
					modify(&invalid)
					if err := refuse(tx, invalid); err != nil {
						return err
					}
				}
				return nil
			})
			editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel)
				VALUES(?,'codex',1)`, bindingOwnerID)
			writeBindingTest(t, store, func(tx ports.StoreTx) error { return refuse(tx, attempt) })
			editResumeFixture(t, store, "DELETE FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				got, err := repo.AdmitLaunch(attempt)
				if err != nil || got == nil || got.Session.RuntimeState != "ended" ||
					got.Session.LastTransition == nil || *got.Session.LastTransition != "ended" ||
					got.Session.Runtime == nil || *got.Session.Runtime != attempt.Runtime ||
					got.Session.LaunchOwner == nil || *got.Session.LaunchOwner != intent.Owner ||
					got.Session.ProviderSessionID != nil {
					t.Fatalf("recorded fresh exit = %+v, %v", got, err)
				}
				launch, err := repo.(bindingRows).findLaunchIntent(intent)
				if err != nil || launch == nil || launch.status != "settled" || launch.session != nil {
					t.Fatalf("exited launch observation = %+v, %v", launch, err)
				}
				ok, err := observe(repo, *got)
				requireBindingChange(t, ok, err, false)
				replay := attempt
				replay.Intent.Expected = *got
				return refuse(tx, replay)
			})
			snapshot := resumeFixtureSnapshot(t, store, bindingOwnerID)
			var savedChannel bool
			err := store.db.QueryRowContext(t.Context(), "SELECT channel FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID).
				Scan(&savedChannel)
			if err != nil || savedChannel || snapshot.Selected != nil ||
				snapshot.PreferredDriver == nil || *snapshot.PreferredDriver != driver {
				t.Fatalf("exited launch preferences = %+v, channel %t, %v", snapshot, savedChannel, err)
			}
		})
	}
}

func TestRecordLaunchedExitWithNoStartupCreatesPreferenceRow(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	intent := ports.LaunchIntent{Expected: binding, Driver: core.DriverClaude, CreatedAtMs: 2500, ExpiresAtMs: 3000,
		Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "owner"}}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		ok, err := repo.CreateLaunchIntent(intent)
		requireBindingChange(t, ok, err, true)
		got, err := repo.AdmitLaunch(ports.LaunchAdmission{Intent: intent, Observed: ports.LaunchExited, Channel: new(false),
			Runtime: core.ProcessIncarnation{PID: 602, StartIdentity: "child"}, ObservedAtMs: 2600})
		if err != nil || got == nil || got.Session.RuntimeState != "ended" || got.Session.ProviderSessionID != nil {
			t.Fatalf("unconfirmed fresh exit = %+v, %v", got, err)
		}
		return nil
	})
	res, err := store.db.ExecContext(t.Context(), `UPDATE identity_session_preferences
		SET remembered_harness='claude',runtime_mode='default',provider_session_id=?
		WHERE identity_id=? AND preferred_harness='claude' AND channel=0`, savedResumeSession, bindingOwnerID)
	updated, err := affectedOne(res, err)
	requireBindingChange(t, updated, err, true)
}

// Native record_stopped_launch (binding/session.rs:329-358, oracle
// stopped_launch_retains_exact_ownership_without_live_admission) for a child
// observed Stopped before admission (admission.rs:147-186): the exact child
// and owner are kept as Unknown, Started or Resumed, without live delivery.
// The launch observation is Admitted when the key carries a session (a
// resume), else Settled as a storage conflict (admission.rs:272-293); a
// staged session naming another thread settles the conflict unadmitted. A
// fresh launch remembers its driver (remember_driver). The preset is not
// associated inside the admission, so a failing preset write (a metadata
// fault) cannot roll the key back. A replay of the same child changes
// nothing.
func TestStoppedLaunchKeepsExactOwnershipAsUnknown(t *testing.T) {
	parallelStorageFixture(t)
	child := core.ProcessIncarnation{PID: 602, StartIdentity: "stopped-child"}
	const otherSession = "6f1c2d4e-8a9b-4c3d-9e2f-1a2b3c4d5e6f"
	for _, tc := range []struct {
		name       string
		resume     bool
		staged     string
		transition string
		status     string
		reason     *string
		refused    bool
		// retained seeds Codex preferred and remembered (channel on) with a
		// retained Claude record whose channel is off: launched promotes it.
		retained bool
		// channel is the channel left on the launched Claude driver.
		channel *bool
	}{
		{name: "fresh", transition: "started", status: "settled", reason: new("conflict")},
		{name: "fresh promotes retained", retained: true, transition: "started", status: "settled",
			reason: new("conflict"), channel: new(false)},
		{name: "resume", resume: true, transition: "resumed", status: "admitted"},
		{name: "resume staged same", resume: true, staged: savedResumeSession, transition: "resumed", status: "admitted"},
		{name: "resume staged other", resume: true, staged: otherSession, status: "settled", reason: new("conflict"), refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			var intent ports.LaunchIntent
			if tc.resume {
				seedResumeFixture(t, store)
				publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
				intent = pendingResumeFixture(t, store, 601, 2500)
			} else {
				if tc.retained {
					editResumeFixture(t, store, `INSERT INTO identity_session_preferences
						(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
						VALUES (?,'codex','codex','shared',?,1)`, bindingOwnerID, savedResumeSession)
					editResumeFixture(t, store, `INSERT INTO identity_resume_records
						(identity_id,harness,runtime_mode,provider_session_id,channel) VALUES (?,'claude','default',?,0)`,
						bindingOwnerID, otherSession)
				}
				binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
				intent = ports.LaunchIntent{Expected: binding, Driver: core.DriverClaude, CreatedAtMs: 2500,
					ExpiresAtMs: 3000, Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "owner"}}
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().CreateLaunchIntent(intent)
					requireBindingChange(t, ok, err, true)
					return nil
				})
			}
			if tc.staged != "" {
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().ObserveLaunchActivity(ports.LaunchActivityObservation{Expected: intent.Expected,
						Owner: intent.Owner, Runtime: child, ProviderSession: tc.staged,
						Transition: core.LaunchTransitionResumed, ObservedAtMs: 2550})
					requireBindingChange(t, ok, err, true)
					return nil
				})
			}
			// A preset this owner recorded for the binding, then a metadata
			// fault: an in-admission association would abort the admission.
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				_, err := tx.Bindings().RecordLaunchPreset(bindingOwnerID, &ports.LaunchPresetCapture{
					Executable: "claude", Binding: bindingID1, Owner: intent.Owner}, false)
				return err
			})
			for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
				editResumeFixture(t, store, `CREATE TRIGGER preset_fault_`+strings.ToLower(op)+` BEFORE `+op+
					` ON identity_metadata BEGIN SELECT RAISE(ABORT, 'preset fault'); END`)
			}
			attempt := ports.LaunchAdmission{Intent: intent, Runtime: child, ObservedAtMs: 2600,
				Observed: ports.LaunchStopped}
			var got *core.Binding
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				var err error
				got, err = tx.Bindings().AdmitLaunch(attempt)
				return err
			})
			var status string
			var reason *string
			if err := store.db.QueryRowContext(t.Context(), `SELECT status, reason FROM launch_observations
				WHERE binding_id=?`, bindingID1).Scan(&status, &reason); err != nil ||
				status != tc.status || !sameOptionalString(reason, tc.reason) {
				t.Fatalf("stopped launch observation = %s %v, %v", status, reason, err)
			}
			if tc.refused {
				if got != nil {
					t.Fatalf("conflicting staged session admitted %+v", got.Session)
				}
				return
			}
			if got == nil {
				t.Fatal("stopped launch refused")
			}
			s := got.Session
			var wantSession *string
			if tc.resume {
				wantSession = &intent.Resume.ProviderSession
			}
			if s.RuntimeState != "unknown" || s.LastTransition == nil || *s.LastTransition != tc.transition ||
				s.Runtime == nil || *s.Runtime != child || s.LaunchOwner == nil || *s.LaunchOwner != intent.Owner ||
				!sameOptionalString(s.ProviderSessionID, wantSession) || s.PlainProgram != nil {
				t.Fatalf("stopped launch = %+v", s)
			}
			// remember_driver selects Claude (from Codex for the resume and
			// retained rows) and leaves launched's channel.
			var preferred, remembered string
			var channel *bool
			if err := store.db.QueryRowContext(t.Context(), `SELECT preferred_harness, COALESCE(remembered_harness,''),
				channel FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).
				Scan(&preferred, &remembered, &channel); err != nil || preferred != string(core.DriverClaude) ||
				(tc.resume || tc.retained) && remembered != string(core.DriverClaude) ||
				(channel == nil) != (tc.channel == nil) || channel != nil && *channel != *tc.channel {
				t.Fatalf("stopped launch preferences = %q %q %v, %v", preferred, remembered, channel, err)
			}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				replay, err := tx.Bindings().AdmitLaunch(attempt)
				if err != nil || replay != nil {
					t.Fatalf("stopped replay = %+v, %v", replay, err)
				}
				return nil
			})
		})
	}
}

// A fresh Codex channel launch whose child exited before admission, with
// the thread its lease proved (run.rs:900-918, admission.rs:168-174):
// client_exit keys the child on that lease session with the owner and ends
// it; the learned observation is Admitted (admission.rs:272-293), the
// earlier run's open capture closes, the enrolled channel is remembered
// and no preset is associated inside the
// admission (a metadata fault cannot abort it). A lease with another
// channel choice, a zero thread or a Claude lease stays refused.
func TestCodexLeaseExitKeysTheProvedThread(t *testing.T) {
	parallelStorageFixture(t)
	const thread = "60000000-0000-4000-8000-000000000001"
	for _, tc := range []struct {
		name   string
		modify func(*ports.LaunchAdmission)
	}{
		{name: "proved thread"},
		{name: "no channel choice", modify: func(a *ports.LaunchAdmission) { a.Channel = nil }},
		{name: "channel off", modify: func(a *ports.LaunchAdmission) { a.Channel = new(false) }},
		{name: "zero thread", modify: func(a *ports.LaunchAdmission) {
			a.LeaseSession = "00000000-0000-0000-0000-000000000000"
		}},
		{name: "claude lease", modify: func(a *ports.LaunchAdmission) { a.Intent.Driver = core.DriverClaude }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			intent := ports.LaunchIntent{Expected: binding, Driver: core.DriverCodex, CreatedAtMs: 2500,
				ExpiresAtMs: 3000, Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "owner"}}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().CreateLaunchIntent(intent)
				requireBindingChange(t, ok, err, true)
				_, err = tx.Bindings().RecordLaunchPreset(bindingOwnerID, &ports.LaunchPresetCapture{
					Executable: "codex", Binding: bindingID1, Owner: intent.Owner}, false)
				return err
			})
			for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
				editResumeFixture(t, store, `CREATE TRIGGER preset_fault_`+strings.ToLower(op)+` BEFORE `+op+
					` ON identity_metadata BEGIN SELECT RAISE(ABORT, 'preset fault'); END`)
			}
			// An open capture batch of the earlier run (bindings.rs:274-288).
			editResumeFixture(t, store, `INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
				SELECT 'prior',identity_id,id,'codex','old-key',120,'codex-child',100 FROM bindings`)
			child := core.ProcessIncarnation{PID: 602, StartIdentity: "lease-child"}
			attempt := ports.LaunchAdmission{Intent: intent, Runtime: child, ObservedAtMs: 2600,
				Observed: ports.LaunchExited, LeaseSession: thread, Channel: new(true)}
			if tc.modify != nil {
				tc.modify(&attempt)
			}
			var got *core.Binding
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				var err error
				got, err = tx.Bindings().AdmitLaunch(attempt)
				return err
			})
			if tc.modify != nil && tc.name != "no channel choice" {
				if got != nil {
					t.Fatalf("refused lease exit admitted %+v", got.Session)
				}
				return
			}
			if got == nil {
				t.Fatal("lease exit refused")
			}
			s := got.Session
			if s.RuntimeState != "ended" || s.LastTransition == nil || *s.LastTransition != "ended" ||
				s.Runtime == nil || *s.Runtime != child || s.ProviderSessionID == nil || *s.ProviderSessionID != thread ||
				s.LaunchOwner == nil || *s.LaunchOwner != intent.Owner {
				t.Fatalf("lease exit = %+v", s)
			}
			var status, preferred string
			var channel *bool
			if err := store.db.QueryRowContext(t.Context(), `SELECT (SELECT status FROM launch_observations),
				preferred_harness, channel FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).
				Scan(&status, &preferred, &channel); err != nil || status != "admitted" ||
				preferred != string(core.DriverCodex) || (channel != nil) != (attempt.Channel != nil) ||
				channel != nil && !*channel {
				t.Fatalf("lease exit observation %s, preferred %s, channel %v, %v", status, preferred, channel, err)
			}
			var closed *int64
			if err := store.db.QueryRowContext(t.Context(), `SELECT closed_ms FROM capture_batches WHERE id='prior'`).
				Scan(&closed); err != nil || closed == nil {
				t.Fatalf("earlier capture batch closed_ms = %v, %v", closed, err)
			}
		})
	}
}

// Native run.rs:900-918 with a Codex lease whose foreground proof failed
// (evidence: run 47768850015's native arm): the launcher reports the
// unconfirmed enrollment and still admits the owned child without a lease
// session, remembering the enrolled channel: Running for a live child
// (admit_launched), Ended for one that already exited (client_exit, the
// unlearned observation Settled LaunchEnded). A resume proves its lease on
// the exact resumed thread and a stopped child holds no channel: neither
// has this leaseless shape.
func TestCodexLeaseProofFailureStillAdmitsWithItsChannel(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name          string
		observed      ports.LaunchObserved
		state, status string
	}{
		{"live", ports.LaunchLive, "running", "admitted"},
		{"exited", ports.LaunchExited, "ended", "settled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			intent := ports.LaunchIntent{Expected: binding, Driver: core.DriverCodex, CreatedAtMs: 2500,
				ExpiresAtMs: 3000, Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "owner"}}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().CreateLaunchIntent(intent)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			child := core.ProcessIncarnation{PID: 602, StartIdentity: "lease-child"}
			attempt := ports.LaunchAdmission{Intent: intent, Runtime: child, ObservedAtMs: 2600,
				Observed: tc.observed, Channel: new(true)}
			// The rule itself: the same admission for a resume, or for a
			// stopped child, has no leaseless channel shape.
			resumed, stopped := attempt, attempt
			resumed.Intent.Resume = &core.ResumeExpectation{IdentityID: bindingOwnerID, Driver: core.DriverCodex,
				ProviderSession: savedResumeSession}
			stopped.Observed = ports.LaunchStopped
			if !validLaunchChannel(attempt) || validLaunchChannel(resumed) || validLaunchChannel(stopped) {
				t.Fatalf("leaseless channel shapes: fresh %t, resume %t, stopped %t", validLaunchChannel(attempt),
					validLaunchChannel(resumed), validLaunchChannel(stopped))
			}
			var got *core.Binding
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				refused, err := tx.Bindings().AdmitLaunch(stopped)
				if err != nil || refused != nil {
					t.Fatalf("stopped leaseless channel admitted %+v, %v", refused, err)
				}
				got, err = tx.Bindings().AdmitLaunch(attempt)
				return err
			})
			if got == nil {
				t.Fatal("failed-proof channel admission refused")
			}
			s := got.Session
			if s.RuntimeState != tc.state || s.Runtime == nil || *s.Runtime != child || s.ProviderSessionID != nil ||
				s.LaunchOwner == nil || *s.LaunchOwner != intent.Owner {
				t.Fatalf("failed-proof channel admission = %+v", s)
			}
			var status, preferred string
			var channel *bool
			if err := store.db.QueryRowContext(t.Context(), `SELECT (SELECT status FROM launch_observations),
				preferred_harness, channel FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).
				Scan(&status, &preferred, &channel); err != nil || status != tc.status ||
				preferred != string(core.DriverCodex) || channel == nil || !*channel {
				t.Fatalf("failed-proof observation %s, preferred %s, channel %v, %v", status, preferred, channel, err)
			}
		})
	}
}

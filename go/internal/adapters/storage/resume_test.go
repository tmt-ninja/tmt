package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const savedResumeSession = "ed3e0815-19b0-468f-897d-c4217150d2df"

func seedResumeFixture(t *testing.T, store *Storage) {
	t.Helper()
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,
		 driver_state_version,driver_state,channel)
		VALUES(?,'codex','claude','default',?,2,'{"state":"saved"}',0)`, bindingOwnerID, savedResumeSession)
}

func editResumeFixture(t *testing.T, store *Storage, sql string, args ...any) {
	t.Helper()
	if _, err := store.db.ExecContext(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func resumeFixtureSnapshot(t *testing.T, store *Storage, id core.IdentityID) *core.ResumeSnapshot {
	t.Helper()
	var result *core.ResumeSnapshot
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		result, err = tx.Bindings().ReadResume(id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return result
}

func requireResumeFailure(t *testing.T, err error, code, reason string) {
	t.Helper()
	var failure *core.RequestFailure
	if !errors.As(err, &failure) || failure.Code != code || failure.Reason != reason || failure.Message == "" {
		t.Fatalf("resume failure = %#v (%v), want %s/%s", failure, err, code, reason)
	}
}

// Native shared_mapping_requires_current_driver_session_and_refuses_ambiguity.
func TestReadBoundResumeBySessionRequiresSoleCurrentBinding(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	const session = "shared-thread"
	check := func(driver core.DriverName, thread string, want core.IdentityID) {
		t.Helper()
		before := noticeChanges(t, store)
		dbBefore, walBefore := contextTestBytes(t, store.path), contextTestBytes(t, store.path+"-wal")
		if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			got, err := tx.Bindings().ReadBoundResumeBySession(driver, thread)
			if err != nil {
				return err
			}
			if want == "" {
				if got != nil {
					t.Fatalf("lookup %q/%q selected %+v", driver, thread, got)
				}
				return nil
			}
			current, err := tx.Bindings().ReadResume(want)
			if err != nil {
				return err
			}
			if got == nil || got.Identity.ID != want || got.PriorBinding == nil ||
				got.Selected == nil || got.Selected.Driver != driver || got.Selected.ProviderSession != thread ||
				!reflect.DeepEqual(got, current) {
				t.Fatalf("lookup %q/%q = %+v, want exact snapshot %+v", driver, thread, got, current)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		requireNoNoticeWrites(t, store, before)
		if !bytes.Equal(dbBefore, contextTestBytes(t, store.path)) || !bytes.Equal(walBefore, contextTestBytes(t, store.path+"-wal")) {
			t.Fatal("provider-session lookup changed database or WAL bytes")
		}
	}
	remember := func(id core.IdentityID, driver core.DriverName) {
		t.Helper()
		editResumeFixture(t, store, `INSERT INTO identity_session_preferences
			(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id)
			VALUES (?,'pi',?,'embedded',?)`, id, driver, session)
	}
	observe := func(id core.BindingID) {
		t.Helper()
		editResumeFixture(t, store, `UPDATE bindings SET runtime_pid=20,runtime_start_identity='start',
			observed_provider_session_id=? WHERE id=?`, session, id)
	}

	check(core.DriverCodex, session, "")
	remember(bindingOwnerID, core.DriverCodex)
	check(core.DriverCodex, session, "") // Remembered without a binding.
	publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	check(core.DriverCodex, session, "") // Bound, but the thread was not observed.
	observe(bindingID1)
	check(core.DriverCodex, session, bindingOwnerID)
	check(core.DriverClaude, session, "")
	check(core.DriverCodex, "other", "")
	check(core.DriverCodex, "", "")
	check(core.DriverCodex, "thread\x00", "")
	check(core.DriverName("bad driver"), session, "")

	publishBindingFixture(t, store, reservationFixture(bindingID2, bindingOtherID, "%2"))
	observe(bindingID2)
	editResumeFixture(t, store, `INSERT INTO identity_resume_records
		(identity_id,harness,runtime_mode,provider_session_id) VALUES (?,'codex','embedded',?)`, bindingOtherID, session)
	check(core.DriverCodex, session, bindingOwnerID) // Observed with only a retained preference.
	remember(bindingOtherID, core.DriverCodex)
	check(core.DriverCodex, session, "") // Two current candidates.
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=2000 WHERE id=?", bindingOwnerID)
	check(core.DriverCodex, session, bindingOtherID) // A temporary identity with an exact current binding qualifies.
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET provider_session_id='other' WHERE identity_id=?`, bindingOtherID)
	check(core.DriverCodex, session, "")
}

func TestReadResumePinsExactActiveIdentityAndStoredEvidence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	if result := resumeFixtureSnapshot(t, store, "alice"); result != nil {
		t.Fatalf("UUID read fell back to canonical name: %+v", result)
	}
	empty := resumeFixtureSnapshot(t, store, bindingOtherID)
	if empty == nil || empty.Selected != nil || empty.PriorBinding != nil || empty.Fence.Version != resumeFenceVersion {
		t.Fatalf("unbound identity without a saved session = %+v", empty)
	}
	seedResumeFixture(t, store)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	got := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if got == nil || got.Identity.ID != bindingOwnerID || !matchBinding(got.PriorBinding, &binding, false) ||
		got.PreferredDriver == nil || *got.PreferredDriver != core.DriverCodex || got.Selected == nil {
		t.Fatalf("resume snapshot = %+v", got)
	}
	selected := got.Selected
	if selected.Driver != core.DriverClaude || selected.ProviderSession != savedResumeSession ||
		selected.Mode != "default" || selected.Channel == nil || *selected.Channel ||
		selected.State == nil || *selected.State != (core.ResumeDriverState{Version: 2, JSON: `{"state":"saved"}`}) {
		t.Fatalf("selected session = %+v", selected)
	}

	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running',runtime_pid=100,
		runtime_start_identity='new-child',observed_provider_session_id=? WHERE id=?`, savedResumeSession, bindingID1)
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Bindings().VerifyResume(*got, core.ResumePlan{})
	})
	requireResumeFailure(t, err, "RUNTIME_CONFLICT", "resume_drift")
}

func TestVerifyResumeRefusesSavedEvidenceBeforeMutation(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	prior := resumeFixtureSnapshot(t, store, bindingOwnerID)
	reservation := reservationFixture(bindingID1, bindingOwnerID, "%1")
	tests := []struct {
		name, update, reset, code, reason string
	}{
		{"stale", "stale_at_ms=2000", "stale_at_ms=NULL", "RESUME_UNAVAILABLE", "session_stale"},
		{"driver", "remembered_harness='gemini'", "remembered_harness='claude'", "RESUME_UNSUPPORTED", "unsupported_driver"},
		{"mode", "runtime_mode='unsupported'", "runtime_mode='default'", "RESUME_UNSUPPORTED", "unsupported_mode"},
		// Native drivers/pi.rs resume passes only MODE_DEFAULT.
		{"pi mode", "remembered_harness='pi',runtime_mode='shared'", "remembered_harness='claude',runtime_mode='default'", "RESUME_UNSUPPORTED", "unsupported_mode"},
		{"alias", "provider_session_id='latest'", "provider_session_id='" + savedResumeSession + "'", "RESUME_UNAVAILABLE", "invalid_session"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			editResumeFixture(t, store, "UPDATE identity_session_preferences SET "+test.update+" WHERE identity_id=?", bindingOwnerID)
			current := resumeFixtureSnapshot(t, store, bindingOwnerID)
			err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				return tx.Bindings().VerifyResume(*prior, core.ResumePlan{})
			})
			requireResumeFailure(t, err, "RUNTIME_CONFLICT", "resume_drift")
			err = store.Write(t.Context(), func(tx ports.StoreTx) error {
				if err := tx.Bindings().VerifyResume(*current, core.ResumePlan{}); err != nil {
					return err
				}
				_, err := tx.Bindings().Reserve(reservation, nil)
				return err
			})
			requireResumeFailure(t, err, test.code, test.reason)
			editResumeFixture(t, store, "UPDATE identity_session_preferences SET "+test.reset+" WHERE identity_id=?", bindingOwnerID)
		})
	}
	var pending *core.BindingReservation
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		pending, err = tx.Bindings().FindReservationByIdentity(bindingOwnerID)
		return err
	}); err != nil || pending != nil {
		t.Fatalf("refused resume left a reservation: %+v, %v", pending, err)
	}

	for _, mode := range []string{"shared", "embedded"} {
		editResumeFixture(t, store, "UPDATE identity_session_preferences SET remembered_harness='codex',runtime_mode=? WHERE identity_id=?", mode, bindingOwnerID)
		current := resumeFixtureSnapshot(t, store, bindingOwnerID)
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			return tx.Bindings().VerifyResume(*current, core.ResumePlan{})
		})
	}
	// Native PiRuntime::resume admits a remembered Pi session in its default mode.
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET remembered_harness='pi',runtime_mode='default' WHERE identity_id=?", bindingOwnerID)
	current := resumeFixtureSnapshot(t, store, bindingOwnerID)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		return tx.Bindings().VerifyResume(*current, core.ResumePlan{})
	})
}

func TestResumeFenceSurvivesActivationAndAdmissionRequiresIt(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	preset := `{"executable":"saved-wrapper","model":"opus","effort":null,"env":{},"binding":"` +
		string(bindingID1) + `","owner_pid":100,"owner_start":"start","harness":"claude","session":"` + savedResumeSession + `"}`
	editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'resume.launch',?)", bindingOwnerID, preset)
	original := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if original.ReplayPreset == nil || original.ReplayPreset.Executable != "saved-wrapper" {
		t.Fatalf("matching replay candidate = %+v", original.ReplayPreset)
	}
	replacePreset := func(document string) {
		t.Helper()
		editResumeFixture(t, store, "UPDATE identity_metadata SET value=? WHERE identity_id=? AND key='resume.launch'",
			document, bindingOwnerID)
	}
	// Native fences session preferences and resume records only
	// (binding/session.rs:112 SessionPreferences, launch_observations.rs:251):
	// a preset-only change is not drift, and the launch replays the preset
	// current at that time.
	driftedPreset := strings.Replace(preset, "saved-wrapper", "changed-wrapper", 1)
	replacePreset(driftedPreset)
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Bindings().VerifyResume(*original, core.ResumePlan{})
	}); err != nil {
		t.Fatalf("preset-only change refused the resume: %v", err)
	}
	if replay := resumeFixtureSnapshot(t, store, bindingOwnerID).ReplayPreset; replay == nil || replay.Executable != "changed-wrapper" {
		t.Fatalf("replay after a preset-only change = %+v", replay)
	}
	replacePreset(preset)
	reservation := reservationFixture(bindingID1, bindingOwnerID, "%1")
	var binding *core.Binding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		if err := tx.Bindings().VerifyResume(*original, core.ResumePlan{}); err != nil {
			return err
		}
		ok, err := tx.Bindings().Reserve(reservation, nil)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		if err := tx.Bindings().VerifyResume(*original, core.ResumePlan{}); err != nil {
			return err
		}
		var err error
		binding, err = tx.Bindings().Activate(reservation, nil, 2100)
		return err
	})
	if binding == nil {
		t.Fatal("no activated binding")
	}
	stored := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if stored.Fence != original.Fence || !matchBinding(stored.PriorBinding, binding, false) {
		t.Fatalf("activation changed preferences or lost binding: %+v", stored)
	}
	intent := ports.LaunchIntent{
		Expected: *binding, Driver: core.DriverClaude,
		Owner:       core.ProcessIncarnation{PID: 601, StartIdentity: "owner"},
		CreatedAtMs: 2500, ExpiresAtMs: 3000,
		Resume: &core.ResumeExpectation{
			IdentityID: bindingOwnerID, Driver: core.DriverClaude,
			ProviderSession: savedResumeSession, Fence: original.Fence,
		},
	}
	replacePreset(driftedPreset)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CreateLaunchIntent(intent)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	child := core.ProcessIncarnation{PID: 602, StartIdentity: "child"}
	// The launcher records its preset after the spawn (run.rs:747-813), so
	// admission may follow a preset write; it is not drift.
	replacePreset(preset)
	// Native stores one preferences fingerprint for every launch row
	// (launch_observations.rs:100-131), so the row does not tell a resume from
	// a fresh launch: the plan lives in the launcher (GO2-23).
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		replayedFresh := intent
		replayedFresh.Resume = nil
		repo := tx.Bindings().(bindingRows)
		fresh, err := repo.launchIntentFingerprint(replayedFresh, *binding)
		if err != nil {
			return err
		}
		resumed, err := repo.launchIntentFingerprint(intent, *binding)
		if err != nil || fresh != resumed {
			t.Fatalf("fresh %q and resume %q launch rows differ: %v", fresh, resumed, err)
		}
		return nil
	})
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state='new state' WHERE identity_id=?`, bindingOwnerID)
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		_, err := tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: intent, Runtime: child, ObservedAtMs: 2600})
		return err
	})
	requireResumeFailure(t, err, "RUNTIME_CONFLICT", "resume_drift")
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state='{"state":"saved"}' WHERE identity_id=?`, bindingOwnerID)

	// The exact resume admits after the launcher rewrote its preset.
	replacePreset(driftedPreset)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		observation := ports.LaunchActivityObservation{
			Expected: *binding, Owner: intent.Owner, Runtime: child, ProviderSession: "unrelated-session",
			Transition: core.LaunchTransitionResumed, ObservedAtMs: 2600,
		}
		// GO2-23: native stages any starting session under preferences_match
		// (launch_observations.rs:283-306) and admission learns it
		// (provider_hook_command.rs:2545-2590); a keyed resume refusing
		// another session is held by TestClaudeResumeStartupForAnotherSessionMatchesNative.
		ok, err := repo.ObserveLaunchActivity(observation)
		requireBindingChange(t, ok, err, true)
		got, err := repo.AdmitLaunch(ports.LaunchAdmission{Intent: intent, Runtime: child, ObservedAtMs: 2601})
		if err != nil || got == nil || got.Session.Runtime == nil || *got.Session.Runtime != child ||
			got.Session.ProviderSessionID == nil || *got.Session.ProviderSessionID != "unrelated-session" {
			t.Fatalf("exact resume admission = %+v, %v", got, err)
		}
		return nil
	})
}

func TestResumePresetProjectionAndFence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	editResumeFixture(t, store, `UPDATE identity_session_preferences
		SET driver_state_version=5,driver_state='{"model":"sonnet","observed":{"model":"later","observedAtMs":1001}}'
		WHERE identity_id=?`, bindingOwnerID)
	old := resumeFixtureSnapshot(t, store, bindingOwnerID)
	preset := `{"executable":"fixture-provider","model":"opus","effort":null,"env":{"CLAUDE_MINI_PCT":"5"},"binding":"` +
		string(bindingID1) + `","owner_pid":100,"owner_start":"start","harness":"claude","session":"` + savedResumeSession + `"}`
	editResumeFixture(t, store, "INSERT INTO identity_metadata(identity_id,key,value) VALUES(?,'resume.launch',?)", bindingOwnerID, preset)
	retainedPreset := strings.Replace(preset, "fixture-provider", "retained-wrapper", 1)
	editResumeFixture(t, store, "INSERT INTO identity_metadata(identity_id,key,value) VALUES(?,'resume.driver.claude',?)",
		bindingOwnerID, retainedPreset)
	current := resumeFixtureSnapshot(t, store, bindingOwnerID)
	projected := current.LaunchPreset
	if projected == nil || projected.Executable != "fixture-provider" || projected.Model == nil || *projected.Model != "sonnet" ||
		projected.Effort != nil || !projected.Associated || len(projected.Env) != 1 || projected.Env["CLAUDE_MINI_PCT"] != "5" ||
		!current.Selected.HasMatchingPreset || current.Fence != old.Fence ||
		current.ReplayPreset == nil || current.ReplayPreset.Executable != "fixture-provider" ||
		current.ReplayPreset.Model == nil || *current.ReplayPreset.Model != "opus" ||
		current.ResumeModel == nil || *current.ResumeModel != "sonnet" {
		t.Fatalf("preset projection = %+v, matching = %t", projected, current.Selected.HasMatchingPreset)
	}
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		return tx.Bindings().VerifyResume(*current, core.ResumePlan{})
	})
	if err != nil {
		t.Fatalf("exact matching preset refused: %v", err)
	}

	editResumeFixture(t, store, "UPDATE identity_metadata SET value=? WHERE identity_id=? AND key='resume.launch'",
		strings.Replace(preset, "CLAUDE_MINI_PCT", "UNSUPPORTED_ENV", 1), bindingOwnerID)
	rejected := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if rejected.LaunchPreset != nil || !rejected.Selected.HasMatchingPreset || rejected.Fence != current.Fence ||
		rejected.ReplayPreset == nil || rejected.ReplayPreset.Executable != "retained-wrapper" {
		t.Fatalf("disallowed env projection = %+v", rejected)
	}

	editResumeFixture(t, store, "UPDATE identity_metadata SET value=? WHERE identity_id=? AND key='resume.driver.claude'",
		strings.Replace(retainedPreset, savedResumeSession, "unrelated-session", 1), bindingOwnerID)
	unmatched := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if unmatched.LaunchPreset != nil || unmatched.ReplayPreset != nil || unmatched.Selected.HasMatchingPreset ||
		unmatched.Fence != rejected.Fence {
		t.Fatalf("unrelated retained preset = %+v", unmatched)
	}

	editResumeFixture(t, store, "UPDATE identity_metadata SET value=? WHERE identity_id=? AND key='resume.launch'",
		preset, bindingOwnerID)
	editResumeFixture(t, store, `UPDATE identity_session_preferences
		SET driver_state='{"model":"sonnet","observed":{"model":"later","observedAtMs":0}}'
		WHERE identity_id=?`, bindingOwnerID)
	unreadable := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if unreadable.ResumeModel != nil || unreadable.LaunchPreset == nil || unreadable.LaunchPreset.Model == nil ||
		*unreadable.LaunchPreset.Model != "opus" || unreadable.Fence == unmatched.Fence {
		t.Fatalf("unreadable state changed the saved display model: %+v", unreadable)
	}
}

func TestForgetResumeLaunchAndSessionKeepIndependentEvidence(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := bindingFixture(t)
	expectedBinding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	seedResumeFixture(t, store)
	editResumeFixture(t, store, `UPDATE identity_session_preferences
		SET channel=1,stale_at_ms=2200,resume_pending_at_ms=2300 WHERE identity_id=?`, bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO identity_resume_records
		(identity_id,harness,runtime_mode,provider_session_id) VALUES (?,'codex','shared','other-session')`, bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO identity_metadata (identity_id,key,value) VALUES
		(?1,'resume.launch','launch'),(?1,'resume.driver.claude','claude'),(?1,'resume.driver.codex','codex')`, bindingOwnerID)

	original := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		stale := original.Identity
		stale.Name = "Stale"
		if err := tx.Bindings().ForgetResumeLaunch(stale); !errors.Is(err, core.ErrIdentityInactive) {
			t.Fatalf("drifted preset clear = %v", err)
		}
		if _, err := tx.Bindings().ForgetResume(stale); !errors.Is(err, core.ErrIdentityInactive) {
			t.Fatalf("drifted session clear = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	afterDrift := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if afterDrift.Fence != original.Fence {
		t.Fatal("refused clears changed saved preferences or metadata")
	}
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		bindings := tx.Bindings()
		if err := bindings.ForgetResumeLaunch(original.Identity); err != nil {
			return err
		}
		return bindings.ForgetResumeLaunch(original.Identity)
	}); err != nil {
		t.Fatal(err)
	}
	afterPreset := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if afterPreset.Selected == nil || afterPreset.Selected.ProviderSession != savedResumeSession ||
		!matchBinding(afterPreset.PriorBinding, &expectedBinding, false) {
		t.Fatalf("preset clear changed remembered session or binding: %+v", afterPreset)
	}
	var remaining string
	if err := store.db.QueryRowContext(ctx, "SELECT group_concat(key,',') FROM identity_metadata WHERE identity_id=?",
		bindingOwnerID).Scan(&remaining); err != nil || remaining != "resume.driver.codex" {
		t.Fatalf("metadata after preset clear = %q, %v", remaining, err)
	}

	editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'resume.launch','independent preset')", bindingOwnerID)
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		bindings := tx.Bindings()
		driver, err := bindings.ForgetResume(original.Identity)
		if err != nil || driver == nil || *driver != core.DriverClaude {
			t.Fatalf("first session clear = %v, %v", driver, err)
		}
		driver, err = bindings.ForgetResume(original.Identity)
		if err != nil || driver != nil {
			t.Fatalf("second session clear = %v, %v", driver, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	afterSession := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if afterSession.Selected != nil || afterSession.PreferredDriver == nil || *afterSession.PreferredDriver != core.DriverCodex ||
		!matchBinding(afterSession.PriorBinding, &expectedBinding, false) {
		t.Fatalf("session clear changed preferred driver or binding: %+v", afterSession)
	}
	var channel, carried bool
	var retained, preset string
	err := store.db.QueryRowContext(ctx, `SELECT channel,driver_state IS NOT NULL OR
		driver_state_version IS NOT NULL OR stale_at_ms IS NOT NULL OR resume_pending_at_ms IS NOT NULL,
		(SELECT provider_session_id FROM identity_resume_records WHERE identity_id=?1 AND harness='codex'),
		(SELECT value FROM identity_metadata WHERE identity_id=?1 AND key='resume.launch')
		FROM identity_session_preferences WHERE identity_id=?1`, bindingOwnerID).
		Scan(&channel, &carried, &retained, &preset)
	if err != nil || !channel || carried || retained != "other-session" || preset != "independent preset" {
		t.Fatalf("state after session clear: channel %t, stale state %t, retained %q, preset %q, error %v",
			channel, carried, retained, preset, err)
	}
}

func TestResumeStateModelReadsNativeVersions(t *testing.T) {
	const usage = `"usage":{"tokens":1,"observedAtMs":2}`
	const activity = `"activity":{"session":"sess","pid":42,"start":"birth","state":"idle","turn":null,"sinceMs":1,"lastActivityMs":2}`
	const consumption = `"consumption":{"value":{"inputTokens":3,"outputTokens":2,"cachedInputTokens":1,"deltaByModel":[["opus",3,2,1,null]],"epoch":"a0be3c52-44c8-44e5-922b-44a0201a9715","sequence":1,"observedAtMs":2,"complete":true,"gap":false},"family":{"input":1,"output":1,"cached":0}}`
	for _, tc := range []struct {
		version  uint16
		document string
		want     string
	}{
		{1, `{"model":"opus"}`, "opus"},
		{2, `{"model":"opus",` + usage + `}`, "opus"},
		{3, `{"model":"opus",` + activity + `}`, "opus"},
		{4, `{"model":"opus",` + consumption + `}`, "opus"},
		{5, `{"model":"opus","observed":{"model":"later","observedAtMs":1}}`, "opus"},
		{5, `{"observed":{"model":"later","observedAtMs":1}}`, ""},
		{6, `{"model":"opus","noStartupIdle":{"session":"sess","pid":42,"start":"birth"}}`, "opus"},
		{7, `{"model":"opus"}`, ""},
		{3, `{"model":"opus"}`, ""},
		{1, `{"model":"opus","effort":"high"}`, ""},
		{1, `{"model":7}`, ""},
		{1, `{"model":"-x"}`, ""},
		{1, "not json", ""},
		{1, `{"model":"opus",` + usage + `}`, ""},
		{2, `{"model":"opus"}`, ""},
		{2, `{"model":"-x",` + usage + `}`, ""},
		{2, `{"model":"opus","usage":{"tokens":-1,"observedAtMs":2}}`, ""},
		{2, `{"model":"opus","usage":{"tokens":1}}`, ""},
		{2, `{"model":"opus","usage":{"tokens":1,"observedAtMs":2,"cost":3}}`, ""},
		{2, `{"model":"opus","usage":{"tokens":1,"windowTokens":0,"observedAtMs":2}}`, ""},
		{2, `{"model":"opus",` + usage + `,"extra":1}`, ""},
		{3, `{"model":"opus",` + strings.Replace(activity, `"turn":null,`, "", 1) + `}`, ""},
		{4, `{"model":"opus",` + strings.Replace(consumption, `"input":1`, `"input":4`, 1) + `}`, ""},
		{5, `{"model":"opus","observed":{"model":"later","observedAtMs":0}}`, ""},
		{5, `{"model":"opus","observed":{"model":"later","observedAtMs":1,"event":"Stop"}}`, ""},
		{5, `{"model":"opus","observed":null}`, ""},
		{5, `{"model":"opus"}`, ""},
		{6, `{"model":"opus","noStartupIdle":{"session":"sess","pid":0,"start":"birth"}}`, ""},
	} {
		session := &core.ResumeSession{Driver: core.DriverClaude, State: &core.ResumeDriverState{Version: tc.version, JSON: tc.document}}
		got := resumeStateModel(session)
		if tc.want == "" && got != nil || tc.want != "" && (got == nil || *got != tc.want) {
			t.Errorf("version %d, %s: model = %v, want %q", tc.version, tc.document, got, tc.want)
		}
	}
}

func TestReadPreferredDriverUsesOnlyExactActivePreference(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	read := func(id core.IdentityID) *core.DriverName {
		t.Helper()
		var driver *core.DriverName
		cursor := roomFixtureCursor(t, store)
		err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			var err error
			driver, err = tx.Bindings().ReadPreferredDriver(id)
			return err
		})
		if err != nil || roomFixtureCursor(t, store) != cursor {
			t.Fatalf("preferred driver read changed storage or failed: %v", err)
		}
		return driver
	}
	if driver := read(bindingOwnerID); driver == nil || *driver != core.DriverCodex {
		t.Fatalf("stored Codex preference missing: %v", driver)
	}
	if read("alice") != nil || read(bindingOtherID) != nil {
		t.Fatal("a name or missing preference returned a driver")
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness=NULL,channel=NULL WHERE identity_id=?", bindingOwnerID)
	if read(bindingOwnerID) != nil {
		t.Fatal("remembered Claude was inferred as preferred")
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness='codex' WHERE identity_id=?", bindingOwnerID)
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=100 WHERE id=?", bindingOwnerID)
	if read(bindingOwnerID) != nil {
		t.Fatal("retired identity returned a preference")
	}
}

func TestReadRuntimeDisplayReturnsOnlyRecordedTypedEvidence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	read := func(id core.IdentityID) *core.RuntimeDisplay {
		t.Helper()
		cursor := roomFixtureCursor(t, store)
		var display *core.RuntimeDisplay
		if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			var err error
			display, err = tx.Bindings().ReadRuntimeDisplay(id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if roomFixtureCursor(t, store) != cursor {
			t.Fatal("read changed the storage cursor")
		}
		return display
	}
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences(identity_id,preferred_harness) VALUES (?,'codex')`, bindingOtherID)
	if got := read(bindingOtherID); got != nil {
		t.Fatalf("preferred driver was promoted to remembered: %+v", got)
	}
	seedResumeFixture(t, store)
	if got := read("alice"); got != nil {
		t.Fatalf("exact ID matched a name: %+v", got)
	}

	editResumeFixture(t, store, `UPDATE identity_session_preferences SET stale_at_ms=99 WHERE identity_id=?`, bindingOwnerID)
	stale := uint64(99)
	base := core.RuntimeDisplay{Driver: core.DriverClaude, Mode: "default", Session: savedResumeSession, StaleAtMs: &stale}
	for _, unreadable := range []struct {
		version uint16
		raw     string
	}{
		{7, `{"model":"unreadable"}`},
		{5, `{"model":"plausible","observed":{"model":"later","observedAtMs":0}}`},
		{5, `{"model":"plausible","observed":{"model":"later","observedAtMs":20},"unknown":true}`},
		{5, "not JSON"},
	} {
		editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state_version=?,driver_state=? WHERE identity_id=?`,
			unreadable.version, unreadable.raw, bindingOwnerID)
		if got := read(bindingOwnerID); !reflect.DeepEqual(got, &base) {
			t.Fatalf("unreadable version %d inferred optional state: %+v", unreadable.version, got)
		}
	}

	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state_version=5,driver_state=? WHERE identity_id=?`,
		`{"observed":{"model":"observed-only","observedAtMs":20}}`, bindingOwnerID)
	want := base
	want.ObservedModel = &core.RuntimeObservedModel{Model: "observed-only", ObservedAtMs: 20}
	if got := read(bindingOwnerID); !reflect.DeepEqual(got, &want) {
		t.Fatalf("observation inferred other state: %+v", got)
	}

	const document = `{"model":"starting","observed":{"model":"actual","observedAtMs":21},"usage":{"tokens":0,"observedAtMs":22},"activity":{"session":"recorded-activity-session","pid":42,"start":"birth","state":"waiting","turn":null,"sinceMs":13,"lastActivityMs":19},"consumption":{"value":{"inputTokens":3,"outputTokens":2,"cachedInputTokens":1,"cacheWriteTokens":0,"epoch":"a0be3c52-44c8-44e5-922b-44a0201a9715","sequence":1,"observedAtMs":23,"complete":true,"gap":false},"family":{"input":1,"output":1,"cached":0}}}`
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state_version=5,driver_state=? WHERE identity_id=?`,
		document, bindingOwnerID)
	starting := "starting"
	zero := uint64(0)
	want.StartingModel = &starting
	want.ObservedModel = &core.RuntimeObservedModel{Model: "actual", ObservedAtMs: 21}
	want.Usage = &core.RuntimeUsage{Tokens: 0, ObservedAtMs: 22}
	want.Activity = &core.RuntimeActivity{
		Session: "recorded-activity-session", Runtime: core.ProcessIncarnation{PID: 42, StartIdentity: "birth"},
		Phase: core.DigestPhaseWaiting, SinceMs: 13, LastActivityMs: 19,
	}
	want.Consumption = &core.ConsumptionReading{UsageTokens: core.UsageTokens{InputTokens: 3, OutputTokens: 2, CachedInputTokens: 1},
		CacheWriteTokens: &zero, Epoch: "a0be3c52-44c8-44e5-922b-44a0201a9715", Sequence: 1, ObservedAtMs: 23, Complete: true}
	if got := read(bindingOwnerID); !reflect.DeepEqual(got, &want) {
		t.Fatalf("stored projection = %+v", got)
	}

	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=100 WHERE id=?", bindingOwnerID)
	if got := read(bindingOwnerID); got != nil {
		t.Fatalf("retired session still projected: %+v", got)
	}
}

func TestRuntimeDisplayAttachesOnlyTheExactSampledAccount(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	seedResumeFixture(t, store)
	const counts = `"inputTokens":3,"outputTokens":2,"cachedInputTokens":1,"epoch":"a0be3c52-44c8-44e5-922b-44a0201a9715","sequence":1,"observedAtMs":6000,"complete":true,"gap":false`
	const window = `[{"windowMinutes":10080,"usedPercent":40,"resetsAtMs":9000000}]`
	remembered := fmt.Sprintf(`{"consumption":{"value":{%s,"rateLimits":{"provider":"claude","observedAtMs":5500,"windows":%s}},"family":{"input":1,"output":1,"cached":0}}}`, counts, window)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET driver_state_version=4,driver_state=? WHERE identity_id=?",
		remembered, bindingOwnerID)
	editResumeFixture(t, store, "INSERT INTO consumption_sources(identity_id,binding_id,driver,session) VALUES(?,?,'claude',?)",
		bindingOwnerID, binding.ID, savedResumeSession)
	for _, test := range []struct {
		name, driver, session, provider string
		at                              uint64
		wantAccount                     bool
	}{
		{"no sample", "", "", "", 0, false},
		{"matches", "claude", savedResumeSession, "claude", 5500, true},
		{"other driver", "codex", savedResumeSession, "claude", 5500, false},
		{"other session", "claude", "earlier-session", "claude", 5500, false},
		{"other provider", "claude", savedResumeSession, "codex", 5500, false},
		{"older limits", "claude", savedResumeSession, "claude", 5499, false},
		{"newer limits", "claude", savedResumeSession, "claude", 5501, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.at != 0 {
				sample := fmt.Sprintf(`{"driver":%q,"session":%q,"consumption":{%s,"rateLimits":{"provider":%q,"observedAtMs":%d,"windows":%s,"account":{"key":"0123456789ab","label":"claude-work"}}}}`,
					test.driver, test.session, strings.Replace(counts, `"inputTokens":3`, `"inputTokens":9`, 1), test.provider, test.at, window)
				editResumeFixture(t, store, "UPDATE consumption_sources SET latest=? WHERE identity_id=?", sample, bindingOwnerID)
			}
			before := roomFixtureCursor(t, store)
			var display *core.RuntimeDisplay
			err := store.Read(t.Context(), func(tx ports.StoreTx) error {
				var err error
				display, err = tx.Bindings().ReadRuntimeDisplay(bindingOwnerID)
				return err
			})
			if err != nil || display == nil || display.Consumption == nil || display.Consumption.RateLimits == nil {
				t.Fatalf("display: %+v %v", display, err)
			}
			counters := display.Consumption
			var want *core.UsageRateAccount
			if test.wantAccount {
				want = &core.UsageRateAccount{Key: "0123456789ab", Label: "claude-work"}
			}
			if counters.InputTokens != 3 || counters.RateLimits.ObservedAtMs != 5500 ||
				!reflect.DeepEqual(counters.RateLimits.Account, want) || roomFixtureCursor(t, store) != before {
				t.Fatalf("reading replaced or changed the store: %+v, limits %+v", counters, counters.RateLimits)
			}
		})
	}
}

func pendingResumeFixture(t *testing.T, store *Storage, ownerPID, created uint64) ports.LaunchIntent {
	t.Helper()
	current := resumeFixtureSnapshot(t, store, bindingOwnerID)
	intent := ports.LaunchIntent{
		Expected: *current.PriorBinding, Driver: current.Selected.Driver,
		Owner:       core.ProcessIncarnation{PID: ownerPID, StartIdentity: "resume-owner"},
		CreatedAtMs: created, ExpiresAtMs: created + 500,
		Resume: &core.ResumeExpectation{
			IdentityID: bindingOwnerID, Driver: current.Selected.Driver,
			ProviderSession: current.Selected.ProviderSession, Fence: current.Fence,
		},
	}
	var successor *ports.LaunchIntent
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var err error
		successor, err = tx.Bindings().BeginResumeLaunch(intent)
		return err
	})
	if successor == nil || successor.Resume.PendingAtMs == nil || *successor.Resume.PendingAtMs != created ||
		successor.Resume.Fence == current.Fence || intent.Resume.PendingAtMs != nil {
		t.Fatalf("pending resume successor = %+v", successor)
	}
	next := resumeFixtureSnapshot(t, store, bindingOwnerID)
	if next.Fence != successor.Resume.Fence || next.Selected.PendingAtMs == nil || *next.Selected.PendingAtMs != created ||
		next.Selected.ProviderSession != current.Selected.ProviderSession {
		t.Fatalf("pending resume snapshot = %+v", next.Selected)
	}
	return *successor
}

func settleResumeFixture(t *testing.T, store *Storage, exit ports.ResumeLaunchExit, wantStale, noWrite bool) {
	t.Helper()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		r := tx.(records)
		var before, after int64
		if err := r.one("SELECT total_changes()").Scan(&before); err != nil {
			return err
		}
		stale, err := tx.Bindings().SettleResumeLaunch(exit)
		requireBindingChange(t, stale, err, wantStale)
		if err := r.one("SELECT total_changes()").Scan(&after); err != nil {
			return err
		}
		if (before == after) != noWrite {
			t.Fatalf("settlement wrote %d rows, want no-write=%t", after-before, noWrite)
		}
		return nil
	})
}

func TestResumeSettlementUsesNativeWaitStatus(t *testing.T) {
	parallelStorageFixture(t)
	// run_command/resume.rs::failure_is_trustworthy and binding/session.rs::
	// a_resume_goes_stale_only_when_no_start_confirmed_that_exact_session.
	for _, tc := range []struct {
		name   string
		status uint32
		hooks  bool
		stale  bool
		early  bool
	}{
		{"early exit 31", 31, true, true, true},
		{"first failure", 1, true, true, false},
		{"last nonsignal", 128, true, true, false},
		{"clean", 0, true, false, false},
		{"signal", 129, true, false, false},
		{"no installed hook", 31, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			seedResumeFixture(t, store)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			intent := pendingResumeFixture(t, store, 601, 2500)
			runtime := core.ProcessIncarnation{PID: 602, StartIdentity: "resume-child"}
			if !tc.early {
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					got, err := tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: intent, Runtime: runtime, ObservedAtMs: 2600})
					if err != nil || got == nil || got.Session.ProviderSessionID == nil || *got.Session.ProviderSessionID != savedResumeSession {
						t.Fatalf("admitted exact resume: %+v, %v", got, err)
					}
					return nil
				})
			}
			exit := ports.ResumeLaunchExit{Intent: intent, Runtime: runtime, ExitStatus: tc.status,
				HooksInstalled: tc.hooks, ObservedAtMs: 2650, BeforeAdmission: tc.early}
			settleResumeFixture(t, store, exit, tc.stale, false)
			snapshot := resumeFixtureSnapshot(t, store, bindingOwnerID)
			if snapshot.Selected.PendingAtMs != nil || (snapshot.Selected.StaleAtMs != nil) != tc.stale ||
				tc.stale && *snapshot.Selected.StaleAtMs != exit.ObservedAtMs ||
				tc.early && !recordedResumeExit(snapshot.PriorBinding, binding, exit) {
				t.Fatalf("settled resume = %+v, binding = %+v", snapshot.Selected, snapshot.PriorBinding)
			}
			settleResumeFixture(t, store, exit, false, true)
		})
	}
}

// A resume launched over a Running key whose process the CLI proved gone
// (can_admit, run_command/resume.rs:66-89) and whose child exits before its
// admission: native admit_foreground admits the exited child over that key
// (admitted_key, client_exit). The settlement ends the row with the child,
// the resumed session and the owner, clears pending and keeps the native
// stale decision; a changed row or a key already on this child is refused.
func TestResumeExitBeforeAdmissionReplacesAProvedGoneRunningKey(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name   string
		status uint32
		stale  bool
	}{
		{"trusted failure", 31, true},
		{"clean", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			seedResumeFixture(t, store)
			publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running', last_transition='started',
				runtime_pid=500, runtime_start_identity='ps-v1:prior', observed_provider_session_id=? WHERE id=?`,
				savedResumeSession, bindingID1)
			intent := pendingResumeFixture(t, store, 601, 2500)
			prior := intent.Expected
			runtime := core.ProcessIncarnation{PID: 602, StartIdentity: "resume-child"}
			exit := ports.ResumeLaunchExit{Intent: intent, Runtime: runtime, ExitStatus: tc.status,
				HooksInstalled: true, ObservedAtMs: 2650, BeforeAdmission: true}
			// The exact claimed row only: a drifted one is refused unwritten.
			drifted := exit
			drifted.Intent.Expected.PanePID++
			settleResumeFixture(t, store, drifted, false, true)
			// A key that changed after the proof (another runtime recorded on
			// the row) makes the settlement a no-op; restore it to continue.
			editResumeFixture(t, store, `UPDATE bindings SET runtime_pid=501 WHERE id=?`, bindingID1)
			settleResumeFixture(t, store, exit, false, true)
			editResumeFixture(t, store, `UPDATE bindings SET runtime_pid=500 WHERE id=?`, bindingID1)
			settleResumeFixture(t, store, exit, tc.stale, false)
			snapshot := resumeFixtureSnapshot(t, store, bindingOwnerID)
			if snapshot.Selected.PendingAtMs != nil || (snapshot.Selected.StaleAtMs != nil) != tc.stale ||
				!recordedResumeExit(snapshot.PriorBinding, prior, exit) {
				t.Fatalf("settled resume = %+v, binding = %+v", snapshot.Selected, snapshot.PriorBinding)
			}
			// The child's own key is settled: a replay writes nothing.
			settleResumeFixture(t, store, exit, false, true)
		})
	}
}

func TestResumeSettlementRefusesUnprovedSupersededAndConfirmedExit(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	old := pendingResumeFixture(t, store, 601, 2500)
	runtime := core.ProcessIncarnation{PID: 604, StartIdentity: "resume-child"}
	exit := ports.ResumeLaunchExit{Intent: old, ExitStatus: 31, HooksInstalled: true, ObservedAtMs: 2700, BeforeAdmission: true}
	settleResumeFixture(t, store, exit, false, true)

	intent := pendingResumeFixture(t, store, 603, 2550)
	exit.Runtime = runtime
	settleResumeFixture(t, store, exit, false, true)
	exit.Intent = intent
	observation := ports.LaunchActivityObservation{Expected: binding, Owner: intent.Owner, Runtime: runtime,
		ProviderSession: savedResumeSession, Transition: core.LaunchTransitionResumed, ObservedAtMs: 2590}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().ObserveLaunchActivity(observation)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	wrongRuntime := exit
	wrongRuntime.Runtime.StartIdentity = "other-child"
	settleResumeFixture(t, store, wrongRuntime, false, true)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: intent, Runtime: runtime, ObservedAtMs: 2600})
		if err != nil || got == nil {
			t.Fatalf("confirmed admission = %+v, %v", got, err)
		}
		return nil
	})
	exit.BeforeAdmission = false
	settleResumeFixture(t, store, exit, false, true)
	selected := resumeFixtureSnapshot(t, store, bindingOwnerID).Selected
	if selected.PendingAtMs != nil || selected.StaleAtMs != nil || selected.ProviderSession != savedResumeSession {
		t.Fatalf("confirmed session changed = %+v", selected)
	}
}

func TestLateClaudeStartupConfirmsExactPendingResume(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	intent := pendingResumeFixture(t, store, 601, 2500)
	runtime := core.ProcessIncarnation{PID: 602, StartIdentity: "resume-child"}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		binding, err := repo.AdmitLaunch(ports.LaunchAdmission{Intent: intent, Runtime: runtime, ObservedAtMs: 2600})
		if err != nil || binding == nil {
			t.Fatalf("admission = %+v, %v", binding, err)
		}
		observation := ports.LaunchActivityObservation{Expected: *binding, Owner: intent.Owner, Runtime: runtime,
			ProviderSession: "another-session", Transition: core.LaunchTransitionStarted, ObservedAtMs: 2650}
		// A startup of another session is refused on the keyed binding.
		ok, err := repo.ObserveLaunchActivity(observation)
		requireBindingChange(t, ok, err, false)
		// The refused start recorded admission_refused on the binding, so the
		// next hook captures it afresh.
		refused, err := repo.FindByIdentity(binding.IdentityID)
		if err != nil || refused == nil || refused.Session.StartRefusal == nil {
			t.Fatalf("refused start = %+v, %v", refused, err)
		}
		observation.Expected = *refused
		observation.ProviderSession, observation.Transition = savedResumeSession, core.LaunchTransitionResumed
		ok, err = repo.ObserveLaunchActivity(observation)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	got := resumeFixtureSnapshot(t, store, bindingOwnerID).Selected
	if got.PendingAtMs != nil || got.StaleAtMs != nil || got.ProviderSession != savedResumeSession {
		t.Fatalf("late confirmation = %+v", got)
	}
}

func TestExactResumeReselectsRememberedDriverAtOwnedAdmission(t *testing.T) {
	parallelStorageFixture(t)
	// Native SessionPreferences::launched clears another driver's channel.
	// run_command/admission.rs advances the preference fence under that owner.
	for _, outcome := range []string{"late hook", "unconfirmed exit"} {
		t.Run(outcome, func(t *testing.T) {
			store := bindingFixture(t)
			seedResumeFixture(t, store)
			editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=1 WHERE identity_id=?", bindingOwnerID)
			publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			intent := pendingResumeFixture(t, store, 601, 2500)
			before := resumeFixtureSnapshot(t, store, bindingOwnerID)
			if intent.Resume.AdmissionFence == nil {
				t.Fatal("begin resume did not mint its in-memory admission fence")
			}
			runtime := core.ProcessIncarnation{PID: 602, StartIdentity: "resume-child"}
			admission := ports.LaunchAdmission{Intent: intent, Runtime: runtime, ObservedAtMs: 2600}
			var binding *core.Binding
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				wrongOwner := admission
				wrongOwner.Intent.Owner.StartIdentity = "unrelated-owner"
				got, err := tx.Bindings().AdmitLaunch(wrongOwner)
				if err != nil || got != nil {
					t.Fatalf("wrong owner admitted: %+v, %v", got, err)
				}
				tampered := admission
				expected := *intent.Resume
				expected.AdmissionFence = new(core.ResumeFence{})
				tampered.Intent.Resume = &expected
				got, err = tx.Bindings().AdmitLaunch(tampered)
				requireResumeFailure(t, err, "RUNTIME_CONFLICT", "resume_drift")
				if got != nil {
					t.Fatalf("wrong admission fence admitted: %+v", got)
				}
				current, err := tx.Bindings().ReadResume(bindingOwnerID)
				if err != nil || current == nil || current.Fence != before.Fence ||
					!matchBinding(current.PriorBinding, before.PriorBinding, false) {
					t.Fatalf("refused admission changed the saved preferences: %+v, %v", current, err)
				}
				binding, err = tx.Bindings().AdmitLaunch(admission)
				return err
			})
			if binding == nil || binding.Session.ProviderSessionID == nil || *binding.Session.ProviderSessionID != savedResumeSession {
				t.Fatalf("exact resume admission = %+v", binding)
			}
			next := resumeFixtureSnapshot(t, store, bindingOwnerID)
			want := *before.Selected
			want.Channel = nil
			if next.Fence == before.Fence || next.PreferredDriver == nil || *next.PreferredDriver != core.DriverClaude ||
				!reflect.DeepEqual(next.Selected, &want) {
				t.Fatalf("owned reselection changed other saved evidence: before %+v, after %+v", before.Selected, next.Selected)
			}
			// The main-native probe hashes the two ordered schema-099 row sets,
			// including the pending time, and leaves that same hash after exit.
			rows := [2][][]any{
				{{bindingOwnerID, "claude", "claude", "default", savedResumeSession, `{"state":"saved"}`, 2, nil, 2500, nil}},
				{},
			}
			nativeRows, err := json.Marshal(rows)
			if err != nil {
				t.Fatal(err)
			}
			nativeDigest := fmt.Sprintf("%x", sha256.Sum256(nativeRows))
			assertNativeDigest := func() {
				t.Helper()
				var digest string
				err := store.db.QueryRowContext(t.Context(), `SELECT preferences_fingerprint FROM launch_observations
					WHERE binding_id=? AND owner_pid=? AND owner_start=? AND status='admitted'`,
					binding.ID, intent.Owner.PID, intent.Owner.StartIdentity).Scan(&digest)
				if err != nil || digest != nativeDigest {
					t.Fatalf("stored native admission digest = %q, %v, want %q", digest, err, nativeDigest)
				}
			}
			assertNativeDigest()
			exit := ports.ResumeLaunchExit{Intent: intent, Runtime: runtime, ExitStatus: 31,
				HooksInstalled: true, ObservedAtMs: 2700}
			observation := ports.LaunchActivityObservation{Expected: *binding, Owner: intent.Owner, Runtime: runtime,
				ProviderSession: savedResumeSession, Transition: core.LaunchTransitionResumed, ObservedAtMs: 2650}
			observe := func(want bool) {
				t.Helper()
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().ObserveLaunchActivity(observation)
					requireBindingChange(t, ok, err, want)
					return nil
				})
			}
			editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=0 WHERE identity_id=?", bindingOwnerID)
			observe(false)
			settleResumeFixture(t, store, exit, false, true)
			editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=NULL WHERE identity_id=?", bindingOwnerID)
			// GO2-23: settlement matches the native preferences fingerprint;
			// a caller-carried retry plan is not part of the row.
			switch outcome {
			case "late hook":
				observe(true)
				settleResumeFixture(t, store, exit, false, true)
			case "unconfirmed exit":
				settleResumeFixture(t, store, exit, true, false)
				settleResumeFixture(t, store, exit, false, true)
				assertNativeDigest()
			}
			settled := resumeFixtureSnapshot(t, store, bindingOwnerID)
			selected := settled.Selected
			if settled.PreferredDriver == nil || *settled.PreferredDriver != core.DriverClaude || selected.Channel != nil ||
				selected.PendingAtMs != nil || (selected.StaleAtMs != nil) != (outcome == "unconfirmed exit") {
				t.Fatalf("settled successor = %+v", selected)
			}
		})
	}
}

func TestResumeDriverRestoresNativeRowsAndKeepsSelectedSessionOnFailure(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	const prior = "860a0255-aab1-44e2-af7c-3c5a712e63d0"
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,channel)
		VALUES (?,'claude','claude','default',?,1)`, bindingOwnerID, prior)
	editResumeFixture(t, store, `INSERT INTO identity_resume_records
		(identity_id,harness,runtime_mode,provider_session_id,channel)
		VALUES (?,'codex','embedded',?,0)`, bindingOwnerID, savedResumeSession)

	readChoice := func(driver core.DriverName) *core.ResumeSnapshot {
		t.Helper()
		var got *core.ResumeSnapshot
		err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			var err error
			got, err = tx.Bindings().ReadResumeDriver(bindingOwnerID, driver)
			return err
		})
		if err != nil || got == nil {
			t.Fatalf("read %s choice: %+v, %v", driver, got, err)
		}
		return got
	}
	verifyRows := func(want [2][][]any) {
		t.Helper()
		if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			r := bindingRows{tx.(records)}
			got, err := r.resumeFenceRows(bindingOwnerID, "SELECT * FROM identity_session_preferences WHERE identity_id=?")
			if err != nil {
				return err
			}
			runtimeRows := [2][][]any{got[0], got[1]}
			gotBytes, err := json.Marshal(runtimeRows)
			if err != nil {
				return err
			}
			wantBytes, err := json.Marshal(want)
			if err != nil {
				return err
			}
			if string(gotBytes) != string(wantBytes) {
				t.Fatalf("stored rows: %s, want %s", gotBytes, wantBytes)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Native switching_drivers_retains_each_exact_session_and_its_channel
	// and the main-native fake Codex switch use these exact persisted rows.
	claudeRows := [2][][]any{
		{{bindingOwnerID, "claude", "claude", "default", prior, nil, nil, nil, nil, 1}},
		{{bindingOwnerID, "codex", "embedded", savedResumeSession, nil, nil, nil, nil, 0}},
	}
	codexRows := [2][][]any{
		{{bindingOwnerID, "codex", "codex", "embedded", savedResumeSession, nil, nil, nil, nil, 0}},
		{{bindingOwnerID, "claude", "default", prior, nil, nil, nil, nil, 1}},
	}
	first := readChoice(core.DriverCodex)
	if first.Selected == nil || first.Selected.ProviderSession != savedResumeSession ||
		first.Selected.Channel == nil || *first.Selected.Channel {
		t.Fatalf("retained Codex projection: %+v", first.Selected)
	}
	verifyRows(claudeRows)
	editResumeFixture(t, store, "UPDATE identity_resume_records SET channel=1 WHERE identity_id=?", bindingOwnerID)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ActivateResumeDriver(*first, binding, core.DriverCodex)
		requireRequestFailure(t, err, "IDENTITY_CONFLICT", 5)
		if got != nil {
			t.Fatalf("changed target activated: %+v", got)
		}
		return nil
	})
	editResumeFixture(t, store, "UPDATE identity_resume_records SET channel=0 WHERE identity_id=?", bindingOwnerID)
	verifyRows(claudeRows)
	var active *core.ResumeSnapshot
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		unrelated := binding
		unrelated.PaneID = "%9"
		_, err := tx.Bindings().ActivateResumeDriver(*first, unrelated, core.DriverCodex)
		requireRequestFailure(t, err, "IDENTITY_CONFLICT", 5)
		active, err = tx.Bindings().ActivateResumeDriver(*first, binding, core.DriverCodex)
		return err
	})
	if active == nil || active.Fence == first.Fence ||
		!reflect.DeepEqual(active.Selected, first.Selected) || !matchBinding(active.PriorBinding, &binding, false) {
		t.Fatalf("activated successor: %+v", active)
	}
	verifyRows(codexRows)

	intent := pendingResumeFixture(t, store, 601, 2500)
	exit := ports.ResumeLaunchExit{Intent: intent, Runtime: core.ProcessIncarnation{PID: 602, StartIdentity: "failed-child"},
		ExitStatus: 31, HooksInstalled: true, ObservedAtMs: 2700, BeforeAdmission: true}
	settleResumeFixture(t, store, exit, true, false)
	afterFailure := resumeFixtureSnapshot(t, store, bindingOwnerID).Selected
	if afterFailure == nil || afterFailure.ProviderSession != savedResumeSession || afterFailure.StaleAtMs == nil ||
		afterFailure.Channel == nil || *afterFailure.Channel || afterFailure.PendingAtMs != nil {
		t.Fatalf("failed launch lost selected session or channel: %+v", afterFailure)
	}
	original := readChoice(core.DriverClaude)
	// The exited launch was recorded (native record_launched_exit); a later
	// resume reads the current binding.
	binding = *resumeFixtureSnapshot(t, store, bindingOwnerID).PriorBinding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ActivateResumeDriver(*original, binding, core.DriverClaude)
		if err == nil && (got == nil || got.Selected == nil || got.Selected.ProviderSession != prior ||
			got.Selected.Channel == nil || !*got.Selected.Channel) {
			t.Fatalf("original Claude channel or session lost: %+v", got)
		}
		return err
	})
	claudeRows[1][0][6] = 2700
	verifyRows(claudeRows)
}

func TestResumeDriverActivationAllowsOnlySameSessionProgress(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	seedResumeFixture(t, store)
	const initial = `{"model":"opus","observed":{"model":"initial","observedAtMs":1}}`
	const progressed = `{"model":"opus","observed":{"model":"later","observedAtMs":2}}`
	const changedModel = `{"model":"sonnet","observed":{"model":"later","observedAtMs":2}}`
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET
		preferred_harness='claude',driver_state_version=5,driver_state=? WHERE identity_id=?`,
		initial, bindingOwnerID)
	var choice *core.ResumeSnapshot
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		choice, err = tx.Bindings().ReadResumeDriver(bindingOwnerID, core.DriverClaude)
		return err
	}); err != nil || choice == nil || choice.ResumeModel == nil || *choice.ResumeModel != "opus" {
		t.Fatalf("initial same-driver selection: %+v, %v", choice, err)
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET driver_state=? WHERE identity_id=?", changedModel, bindingOwnerID)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		_, err := tx.Bindings().ActivateResumeDriver(*choice, binding, core.DriverClaude)
		requireRequestFailure(t, err, "IDENTITY_CONFLICT", 5)
		return nil
	})
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET driver_state=? WHERE identity_id=?", progressed, bindingOwnerID)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ActivateResumeDriver(*choice, binding, core.DriverClaude)
		if err == nil && (got == nil || got.Selected == nil || got.Selected.State == nil ||
			got.Selected.State.JSON != progressed || got.Selected.ProviderSession != savedResumeSession) {
			t.Fatalf("same-session progress changed or lost: %+v", got)
		}
		return err
	})
}

func TestResumeDriverActivationFencesChannelWithoutRememberedSession(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,channel) VALUES (?,'codex',0)`, bindingOwnerID)
	var choice *core.ResumeSnapshot
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		var err error
		choice, err = tx.Bindings().ReadResumeDriver(bindingOwnerID, core.DriverCodex)
		return err
	}); err != nil || choice == nil || choice.Selected != nil || choice.PreferredChannel == nil || *choice.PreferredChannel {
		t.Fatalf("channel preference without a remembered session: %+v, %v", choice, err)
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=NULL WHERE identity_id=?", bindingOwnerID)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ActivateResumeDriver(*choice, binding, core.DriverCodex)
		requireRequestFailure(t, err, "IDENTITY_CONFLICT", 5)
		if got != nil {
			t.Fatalf("changed nullable channel activated: %+v", got)
		}
		return nil
	})
	if current := resumeFixtureSnapshot(t, store, bindingOwnerID); current.Selected != nil || current.PreferredChannel != nil {
		t.Fatalf("refused channel comparison changed preferences: %+v", current)
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=0 WHERE identity_id=?", bindingOwnerID)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ActivateResumeDriver(*choice, binding, core.DriverCodex)
		if err == nil && (got == nil || got.Selected != nil || got.PreferredChannel == nil || *got.PreferredChannel) {
			t.Fatalf("activation lost the unlearned driver's false channel: %+v", got)
		}
		return err
	})
}

func TestResumeRetryWaivesOnlyCapturedStaleEvidence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	capture := func() *core.ResumeSnapshot { return resumeFixtureSnapshot(t, store, bindingOwnerID) }
	verify := func(snapshot *core.ResumeSnapshot, retry bool) error {
		return store.Read(t.Context(), func(tx ports.StoreTx) error {
			return tx.Bindings().VerifyResume(*snapshot, core.ResumePlan{Retry: retry})
		})
	}

	// run_command/resume.rs::retry_and_an_undecided_probe_keep_todays_resume
	// and a_present_session_resumes_and_a_stale_one_still_needs_retry.
	before := capture()
	editResumeFixture(t, store, `UPDATE identity_session_preferences
		SET stale_at_ms=2000,resume_pending_at_ms=2100 WHERE identity_id=?`, bindingOwnerID)
	requireResumeFailure(t, verify(before, true), "RUNTIME_CONFLICT", "resume_drift")
	stale := capture()
	requireResumeFailure(t, verify(stale, false), "RESUME_UNAVAILABLE", "session_stale")
	if err := verify(stale, true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ set, restore, reason string }{
		{"remembered_harness='gemini'", "remembered_harness='claude'", "unsupported_driver"},
		{"runtime_mode='unsupported'", "runtime_mode='default'", "unsupported_mode"},
	} {
		editResumeFixture(t, store, "UPDATE identity_session_preferences SET "+tc.set+" WHERE identity_id=?", bindingOwnerID)
		requireResumeFailure(t, verify(capture(), true), "RESUME_UNSUPPORTED", tc.reason)
		editResumeFixture(t, store, "UPDATE identity_session_preferences SET "+tc.restore+" WHERE identity_id=?", bindingOwnerID)
	}

	intent := ports.LaunchIntent{
		Expected: binding, Driver: core.DriverClaude, CreatedAtMs: 2500, ExpiresAtMs: 3000,
		Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "retry-owner"},
		Resume: &core.ResumeExpectation{IdentityID: bindingOwnerID, Driver: core.DriverClaude,
			ProviderSession: savedResumeSession, Fence: stale.Fence},
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		_, err := repo.BeginResumeLaunch(intent)
		requireResumeFailure(t, err, "RESUME_UNAVAILABLE", "session_stale")
		intent.Resume.Retry = true
		_, err = repo.CreateLaunchIntent(intent)
		requireResumeFailure(t, err, "RESUME_UNAVAILABLE", "session_stale")
		return nil
	})

	runtime := core.ProcessIncarnation{PID: 602, StartIdentity: "retry-child"}
	var successor *ports.LaunchIntent
	var admitted *core.Binding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		var err error
		successor, err = repo.BeginResumeLaunch(intent)
		if err != nil || successor == nil || !successor.Resume.Retry ||
			successor.Resume.PendingAtMs == nil || *successor.Resume.PendingAtMs != intent.CreatedAtMs {
			t.Fatalf("begin exact retry = %+v, %v", successor, err)
		}
		altered := *successor
		expectation := *altered.Resume
		expectation.Retry = false
		altered.Resume = &expectation
		_, err = repo.AdmitLaunch(ports.LaunchAdmission{Intent: altered, Runtime: runtime, ObservedAtMs: 2600})
		requireResumeFailure(t, err, "RESUME_UNAVAILABLE", "session_stale")
		got, err := repo.AdmitLaunch(ports.LaunchAdmission{Intent: *successor, Runtime: runtime, ObservedAtMs: 2600})
		if err != nil || got == nil || got.Session.ProviderSessionID == nil || *got.Session.ProviderSessionID != savedResumeSession {
			t.Fatalf("retry admission = %+v, %v", got, err)
		}
		admitted = got
		ok, err := repo.ObserveLaunchActivity(ports.LaunchActivityObservation{
			Expected: *got, Owner: successor.Owner, Runtime: runtime, ProviderSession: savedResumeSession,
			ObservedAtMs: 2650, Transition: core.LaunchTransitionResumed,
		})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	selected := capture().Selected
	if selected.PendingAtMs != nil || selected.StaleAtMs != nil || selected.ProviderSession != savedResumeSession {
		t.Fatalf("confirmed retry = %+v", selected)
	}

	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().EndLaunch(ports.LaunchEnd{Expected: *admitted, Owner: intent.Owner,
			Runtime: runtime, ObservedAtMs: 2700})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET stale_at_ms=2750 WHERE identity_id=?", bindingOwnerID)
	next := capture()
	intent.Expected, intent.CreatedAtMs, intent.ExpiresAtMs = *next.PriorBinding, 2800, 3300
	intent.Owner.PID += 2
	intent.Resume.Fence = next.Fence
	runtime.PID += 2
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		var err error
		successor, err = repo.BeginResumeLaunch(intent)
		if err != nil || successor == nil {
			t.Fatalf("begin retry with early confirmation = %+v, %v", successor, err)
		}
		ok, err := repo.ObserveLaunchActivity(ports.LaunchActivityObservation{
			Expected: intent.Expected, Owner: intent.Owner, Runtime: runtime, ProviderSession: savedResumeSession,
			ObservedAtMs: 2850, Transition: core.LaunchTransitionResumed,
		})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	settleResumeFixture(t, store, ports.ResumeLaunchExit{Intent: *successor, Runtime: runtime,
		BeforeAdmission: true, HooksInstalled: true, ExitStatus: 31, ObservedAtMs: 2900}, false, false)
	after := capture()
	if after.Selected.StaleAtMs != nil || after.Selected.PendingAtMs != nil ||
		!recordedResumeExit(after.PriorBinding, *next.PriorBinding, ports.ResumeLaunchExit{Intent: *successor, Runtime: runtime}) {
		t.Fatalf("early confirmed retry = %+v, binding = %+v", after.Selected, after.PriorBinding)
	}
}

func TestReconcileResumePurgesOnlyUnregisteredSessionEvidence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	// Native storage/bindings/session.rs::sessions_of_unregistered_drivers_are_purged_with_their_state.
	// The private native probe on 13c4056c49 also cleared Gemini and an
	// unknown harness while preserving the preferred driver and Pi session.
	preferences := `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,
		 driver_state_version,driver_state,stale_at_ms,resume_pending_at_ms,channel)
		VALUES(?,'claude',?,'default',?,2,?,2250,2300,1)`
	editResumeFixture(t, store, preferences, bindingOwnerID, "gemini", savedResumeSession, `{ "state": "unknown" }`)
	editResumeFixture(t, store, preferences, bindingOtherID, "pi", savedResumeSession, `{ "state": "kept" }`)
	retained := `INSERT INTO identity_resume_records
		(identity_id,harness,runtime_mode,provider_session_id,driver_state_version,driver_state,channel)
		VALUES(?,?,'default',?,2,'{"retained":true}',0)`
	for _, driver := range []string{"agy", "claude", "codex", "cursor", "opencode", "muse", "removed-fixture-driver"} {
		editResumeFixture(t, store, retained, bindingOwnerID, driver, savedResumeSession)
	}
	editResumeFixture(t, store, retained, bindingOtherID, "retired-provider", savedResumeSession)
	editResumeFixture(t, store, `INSERT INTO identity_metadata VALUES (?,'resume.driver.gemini','raw preset')`, bindingOwnerID)

	preserved := func() [][][]any {
		t.Helper()
		var state [][][]any
		err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			r := tx.(records)
			for _, source := range []struct {
				query string
				key   any
			}{
				{"SELECT * FROM identities WHERE id<>? ORDER BY id", ""},
				{"SELECT * FROM bindings WHERE identity_id<>? ORDER BY id", ""},
				{"SELECT * FROM identity_metadata WHERE identity_id<>? ORDER BY identity_id,key", ""},
				{"SELECT * FROM identity_session_preferences WHERE identity_id=? ORDER BY identity_id", bindingOtherID},
				{"SELECT * FROM identity_resume_records WHERE identity_id<>? AND harness IN ('agy','claude','codex','pi') ORDER BY identity_id,harness", ""},
			} {
				rows, err := fingerprintRows(r, source.query, source.key)
				if err != nil {
					return err
				}
				state = append(state, rows)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := preserved()
	expected := resumeFixtureSnapshot(t, store, bindingOwnerID)
	want := []core.PurgedResumeSession{
		{IdentityID: bindingOwnerID, Name: "Alice", Driver: "cursor"},
		{IdentityID: bindingOwnerID, Name: "Alice", Driver: core.DriverGemini},
		{IdentityID: bindingOwnerID, Name: "Alice", Driver: "muse"},
		{IdentityID: bindingOwnerID, Name: "Alice", Driver: "opencode"},
		{IdentityID: bindingOwnerID, Name: "Alice", Driver: "removed-fixture-driver"},
		{IdentityID: bindingOtherID, Name: "Bob", Driver: "retired-provider"},
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		next, purged, err := tx.Bindings().ReconcileResume(expected)
		if err != nil || !reflect.DeepEqual(purged, want) {
			t.Fatalf("reconciled sessions = %+v, %v, want %+v", purged, err, want)
		}
		if next == nil || next.Identity != expected.Identity || next.Selected != nil || next.Fence == expected.Fence ||
			!matchBinding(next.PriorBinding, &binding, false) || next.PreferredDriver == nil || *next.PreferredDriver != core.DriverClaude {
			t.Fatalf("reconciled selection = %+v", next)
		}
		requireResumeFailure(t, tx.Bindings().VerifyResume(*next, core.ResumePlan{}), "RESUME_UNAVAILABLE", "no_remembered_session")
		return nil
	})
	if after := preserved(); !reflect.DeepEqual(after, before) {
		t.Fatalf("unrelated stored rows changed\nbefore: %#v\nafter:  %#v", before, after)
	}
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		r := tx.(records)
		var clean bool
		err := r.one(`SELECT remembered_harness IS NULL AND runtime_mode IS NULL AND provider_session_id IS NULL
			AND driver_state_version IS NULL AND driver_state IS NULL AND stale_at_ms IS NULL
			AND resume_pending_at_ms IS NULL AND channel IS NULL AND preferred_harness='claude'
			FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).Scan(&clean)
		if err != nil || !clean {
			t.Fatalf("remaining selected preferences: clean %t, error %v", clean, err)
		}
		var retainedCount int
		err = r.one("SELECT count(*) FROM identity_resume_records").Scan(&retainedCount)
		if err != nil || retainedCount != 3 {
			t.Fatalf("registered retained rows: count %d, error %v", retainedCount, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		r := tx.(records)
		var before, after int64
		if err := r.one("SELECT total_changes()").Scan(&before); err != nil {
			return err
		}
		next, purged, err := tx.Bindings().ReconcileResume(nil)
		if err != nil || next != nil || len(purged) != 0 {
			t.Fatalf("replayed reconciliation = %+v, %+v, %v", next, purged, err)
		}
		if err := r.one("SELECT total_changes()").Scan(&after); err != nil {
			return err
		}
		if after != before {
			t.Fatalf("replay changed %d rows", after-before)
		}
		return nil
	})
}

func TestReconcileResumeRefusesDriftAndNeverRetargetsTextMiss(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	expected := resumeFixtureSnapshot(t, store, bindingOwnerID)
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET remembered_harness='removed-fixture-driver'
		WHERE identity_id=?`, bindingOwnerID)

	missing := *expected
	missing.Identity.ID = "11111111-1111-4111-8111-111111111111"
	for _, snap := range []*core.ResumeSnapshot{expected, &missing} {
		// Native rejects an unknown UUID before reconciliation. A drifted
		// preflight also must leave the globally eligible rows untouched.
		err := store.Write(t.Context(), func(tx ports.StoreTx) error {
			r := tx.(records)
			var before, after int64
			if err := r.one("SELECT total_changes()").Scan(&before); err != nil {
				return err
			}
			next, purged, refused := tx.Bindings().ReconcileResume(snap)
			if next != nil || len(purged) != 0 {
				t.Fatalf("refused reconciliation reported effects: %+v, %+v", next, purged)
			}
			if err := r.one("SELECT total_changes()").Scan(&after); err != nil {
				return err
			}
			if after != before {
				t.Fatalf("refused reconciliation changed %d rows", after-before)
			}
			return refused
		})
		requireResumeFailure(t, err, "RUNTIME_CONFLICT", "resume_drift")
		if got := resumeFixtureSnapshot(t, store, bindingOwnerID); got.Selected == nil || got.Selected.Driver != "removed-fixture-driver" {
			t.Fatalf("refused reconciliation changed remembered session: %+v", got)
		}
	}

	// Native run_command/run.rs::selected_identity treats an absent textual
	// name as None and still reconciles. It does not select another member.
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		next, purged, err := tx.Bindings().ReconcileResume(nil)
		if err != nil || next != nil || len(purged) != 1 || purged[0].IdentityID != bindingOwnerID {
			t.Fatalf("text miss reconciliation = %+v, %+v, %v", next, purged, err)
		}
		return nil
	})
	if got := resumeFixtureSnapshot(t, store, bindingOwnerID); got.Selected != nil {
		t.Fatalf("text miss left unregistered session: %+v", got.Selected)
	}
}

func TestResumeChannelPlanFencesLeaseAndLifecycleMode(t *testing.T) {
	parallelStorageFixture(t)
	// Native channel/tests.rs::exact_resume_reuses_preference_unless_a_flag_overrides_it
	// and codex-channel.e2e.test.ts exact default resume, refusal and thread mismatch.
	// The private native probe with the experiment disabled used --no-daemon for
	// the exact remembered thread and preserved its saved channel=true.
	for _, tc := range []struct {
		name            string
		required, stage bool
		remembered      core.ResumeRuntimeMode
		observed        core.ResumeRuntimeMode
	}{
		{"saved channel", true, false, core.ResumeRuntimeEmbedded, core.ResumeRuntimeShared},
		{"experiment disabled", false, false, core.ResumeRuntimeShared, core.ResumeRuntimeEmbedded},
		{"early embedded hook", false, true, core.ResumeRuntimeShared, core.ResumeRuntimeEmbedded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			seedResumeFixture(t, store)
			editResumeFixture(t, store, `UPDATE identity_session_preferences
				SET remembered_harness='codex',runtime_mode=?,channel=1 WHERE identity_id=?`, tc.remembered, bindingOwnerID)
			captured := resumeFixtureSnapshot(t, store, bindingOwnerID)
			plan := core.ResumePlan{Channel: &tc.required}
			intent := ports.LaunchIntent{
				Expected: binding, Driver: core.DriverCodex, CreatedAtMs: 2500, ExpiresAtMs: 3000,
				Owner: core.ProcessIncarnation{PID: 601, StartIdentity: "channel-resume-owner"},
				Resume: &core.ResumeExpectation{IdentityID: bindingOwnerID, Driver: core.DriverCodex,
					ProviderSession: savedResumeSession, Fence: captured.Fence, ResumePlan: plan},
			}
			runtime := core.ProcessIncarnation{PID: 602, StartIdentity: "channel-resume-child"}
			wantLease := ""
			if tc.required {
				wantLease = savedResumeSession
			}
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				repo := tx.Bindings()
				if err := repo.VerifyResume(*captured, plan); err != nil {
					return err
				}
				pending, err := repo.BeginResumeLaunch(intent)
				if err != nil || pending == nil {
					t.Fatalf("begin channel resume = %+v, %v", pending, err)
				}
				if pending.Resume.Channel == nil || *pending.Resume.Channel != tc.required {
					t.Fatalf("successor lost channel plan: %+v", pending.Resume)
				}
				admit := ports.LaunchAdmission{Intent: *pending, Runtime: runtime, ObservedAtMs: 2600, LeaseSession: wantLease}
				rejectAdmission := func(invalid ports.LaunchAdmission, drift bool) {
					t.Helper()
					r := tx.(records)
					var before, after int64
					if err := r.one("SELECT total_changes()").Scan(&before); err != nil {
						t.Fatal(err)
					}
					got, err := repo.AdmitLaunch(invalid)
					if got != nil || (!drift && err != nil) {
						t.Fatalf("unexpected admission = %+v, %v", got, err)
					}
					if drift {
						requireResumeFailure(t, err, "RUNTIME_CONFLICT", "resume_drift")
					}
					if err := r.one("SELECT total_changes()").Scan(&after); err != nil || before != after {
						t.Fatalf("refused admission changed rows: %d -> %d, %v", before, after, err)
					}
				}
				wrongLease := admit
				wrongLease.LeaseSession = "11111111-1111-4111-8111-111111111111"
				rejectAdmission(wrongLease, false)
				conflictingProof := admit
				if tc.required {
					conflictingProof.LeaseSession = ""
				} else {
					conflictingProof.LeaseSession = savedResumeSession
				}
				rejectAdmission(conflictingProof, false)

				// GO2-23: a caller-carried plan that differs from the
				// launcher's is not refused by the row, as in native, where
				// the plan never reaches storage.
				otherPlan := !tc.required
				// An explicit flag records exactly the prepared policy (native
				// run.rs remember_channel); the opposite choice is refused.
				withPreferenceWrite := admit
				withPreferenceWrite.Channel = &otherPlan
				rejectAdmission(withPreferenceWrite, false)

				event := ports.CodexHookObservation{Expected: binding, Owner: intent.Owner, Runtime: runtime,
					Session: savedResumeSession, Mode: tc.observed, Kind: core.CodexHookResumed, ObservedAtMs: 2590}
				if tc.stage || tc.required {
					ok, err := repo.ObserveCodexHook(event)
					requireBindingChange(t, ok, err, tc.stage)
				}
				got, err := repo.AdmitLaunch(admit)
				if err != nil || got == nil || got.Session.ProviderSessionID == nil || *got.Session.ProviderSessionID != savedResumeSession {
					t.Fatalf("exact channel plan admission = %+v, %v", got, err)
				}
				snapshot, err := repo.ReadResume(bindingOwnerID)
				if err != nil || snapshot == nil || snapshot.Selected == nil {
					t.Fatalf("admitted snapshot = %+v, %v", snapshot, err)
				}
				if tc.stage {
					if snapshot.Selected.Mode != tc.observed || snapshot.Selected.PendingAtMs != nil {
						t.Fatalf("staged exact hook not confirmed: %+v", snapshot.Selected)
					}
					return nil
				}
				if snapshot.Selected.Mode != tc.remembered || snapshot.Selected.PendingAtMs == nil {
					t.Fatalf("foreground proof learned mode before hook: %+v", snapshot.Selected)
				}
				event.Expected, event.ObservedAtMs = *got, 2650
				// GO2-23: the hook's mode is host evidence in both runtimes and
				// is learned, never compared with the launch plan (native
				// drivers/codex.rs:1059-1083); the later hook's mode wins.
				otherMode := event
				otherMode.Mode = tc.remembered
				ok, err := repo.ObserveCodexHook(otherMode)
				requireBindingChange(t, ok, err, true)
				ok, err = repo.ObserveCodexHook(event)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			got := resumeFixtureSnapshot(t, store, bindingOwnerID).Selected
			if got.PendingAtMs != nil || got.Channel == nil || !*got.Channel ||
				got.Mode != tc.observed || got.ProviderSession != savedResumeSession {
				t.Fatalf("confirmed resume changed saved preference or thread: %+v", got)
			}
		})
	}
}

// Native run.rs resume_mode lets an explicit --channel or --no-channel
// override any remembered choice, for any preferred driver, so storage admits
// both policies; the plan still fences drift through the resume digest.
func TestVerifyResumeAdmitsEitherChannelPolicyLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET
		preferred_harness='claude',remembered_harness='codex',runtime_mode='embedded',channel=1 WHERE identity_id=?`, bindingOwnerID)
	required, plain := true, false
	verify := func() {
		t.Helper()
		snapshot := resumeFixtureSnapshot(t, store, bindingOwnerID)
		if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			repo := tx.Bindings()
			if err := repo.VerifyResume(*snapshot, core.ResumePlan{Channel: &required}); err != nil {
				return err
			}
			return repo.VerifyResume(*snapshot, core.ResumePlan{Channel: &plain})
		}); err != nil {
			t.Fatal(err)
		}
	}
	verify()
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET
		preferred_harness='codex',channel=0 WHERE identity_id=?`, bindingOwnerID)
	verify()
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=NULL WHERE identity_id=?", bindingOwnerID)
	verify()
}

// Native run_command/run.rs marks the exact resume pending for a resumed Pi
// as for any harness (mark_resume_pending); a Pi resume intent begins.
func TestPiResumeIntentBeginsLikeAnyHarness(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET remembered_harness='pi',runtime_mode='default' WHERE identity_id=?", bindingOwnerID)
	publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	if current := resumeFixtureSnapshot(t, store, bindingOwnerID); current.Selected.Driver != "pi" {
		t.Fatalf("fixture driver = %q", current.Selected.Driver)
	}
	pending := pendingResumeFixture(t, store, 4242, 7000)
	if pending.Driver != "pi" || pending.Resume.Driver != "pi" {
		t.Fatalf("Pi resume intent = %+v", pending)
	}
}

// Native run_command/admission.rs admit_foreground: an exact Pi resume keys
// the remembered session (admitted_key) and records Resumed (admit_launched).
func TestPiResumeAdmissionRecordsResumedLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET remembered_harness='pi',runtime_mode='default' WHERE identity_id=?", bindingOwnerID)
	publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	intent := pendingResumeFixture(t, store, 4242, 7000)
	admission := ports.LaunchAdmission{Intent: intent, ObservedAtMs: 7100,
		Runtime: core.ProcessIncarnation{PID: 4343, StartIdentity: "resumed-pi"}}
	var admitted *core.Binding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var err error
		admitted, err = tx.Bindings().AdmitLaunch(admission)
		return err
	})
	if admitted == nil || admitted.Session.RuntimeState != "running" ||
		admitted.Session.ProviderSessionID == nil || *admitted.Session.ProviderSessionID != intent.Resume.ProviderSession {
		t.Fatalf("Pi resume admission = %+v", admitted)
	}
	var transition string
	if err := store.db.QueryRowContext(t.Context(), "SELECT last_transition FROM bindings WHERE id=?", admitted.ID).Scan(&transition); err != nil ||
		transition != string(core.PiHookResumed) {
		t.Fatalf("Pi resume transition = %q, %v", transition, err)
	}
	// A fresh Pi launch still needs an empty binding.
	fresh := ports.LaunchIntent{Expected: *admitted, Owner: core.ProcessIncarnation{PID: 4444, StartIdentity: "fresh-owner"},
		Driver: piDriver, CreatedAtMs: 7200, ExpiresAtMs: 7700}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CreateLaunchIntent(fresh)
		requireBindingChange(t, ok, err, false)
		return nil
	})
}

// Native resume.rs verifies the exact remembered record: a Pi resume naming
// another provider session is refused before any launch intent.
func TestPiResumeRefusesAnotherSessionLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET remembered_harness='pi',runtime_mode='default' WHERE identity_id=?", bindingOwnerID)
	publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	current := resumeFixtureSnapshot(t, store, bindingOwnerID)
	intent := ports.LaunchIntent{
		Expected: *current.PriorBinding, Driver: piDriver,
		Owner:       core.ProcessIncarnation{PID: 4242, StartIdentity: "resume-owner"},
		CreatedAtMs: 7000, ExpiresAtMs: 7500,
		Resume: &core.ResumeExpectation{IdentityID: bindingOwnerID, Driver: piDriver,
			ProviderSession: "22222222-2222-4222-8222-222222222222", Fence: current.Fence},
	}
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		successor, err := tx.Bindings().BeginResumeLaunch(intent)
		if err == nil && successor != nil {
			t.Fatalf("mismatched Pi resume began: %+v", successor)
		}
		return err
	})
	requireResumeFailure(t, err, "RUNTIME_CONFLICT", "resume_drift")
}

// Native run.rs remember_channel and admission.rs:295: an explicit --channel
// on an exact resume records the enrolled choice at admission; the resume
// then confirms through its successor fence like any admitted resume.
func TestExplicitResumeChannelIsRecordedAndSettlesLikeNative(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	seedResumeFixture(t, store)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness='claude',channel=0 WHERE identity_id=?", bindingOwnerID)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	current := resumeFixtureSnapshot(t, store, bindingOwnerID)
	required := true
	intent := ports.LaunchIntent{
		Expected: binding, Driver: core.DriverClaude, CreatedAtMs: 2500, ExpiresAtMs: 3000,
		Owner: core.ProcessIncarnation{PID: 701, StartIdentity: "explicit-channel-owner"},
		Resume: &core.ResumeExpectation{IdentityID: bindingOwnerID, Driver: core.DriverClaude,
			ProviderSession: savedResumeSession, Fence: current.Fence, ResumePlan: core.ResumePlan{Channel: &required}},
	}
	runtime := core.ProcessIncarnation{PID: 702, StartIdentity: "explicit-channel-child"}
	var pending *ports.LaunchIntent
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var err error
		pending, err = tx.Bindings().BeginResumeLaunch(intent)
		return err
	})
	if pending == nil {
		t.Fatal("explicit channel resume did not begin")
	}
	var admitted *core.Binding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var err error
		admitted, err = tx.Bindings().AdmitLaunch(ports.LaunchAdmission{Intent: *pending, Runtime: runtime,
			ObservedAtMs: 2600, Channel: &required})
		return err
	})
	if admitted == nil {
		t.Fatal("explicit channel resume was not admitted")
	}
	if got := resumeFixtureSnapshot(t, store, bindingOwnerID).Selected; got.Channel == nil || !*got.Channel {
		t.Fatalf("explicit choice not recorded: %+v", got)
	}
	// Native settle_resume matches the admitted runtime and the remembered
	// session, never a fence alone: the recorded fingerprint settles nothing else.
	refuse := func(name string, exit ports.ResumeLaunchExit) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().SettleResumeLaunch(exit)
			if ok || err != nil {
				t.Fatalf("%s settled: %v, %v", name, ok, err)
			}
			return nil
		})
		if got := resumeFixtureSnapshot(t, store, bindingOwnerID).Selected; got.PendingAtMs == nil {
			t.Fatalf("%s cleared the pending resume", name)
		}
	}
	exit := ports.ResumeLaunchExit{Intent: *pending, Runtime: runtime, ObservedAtMs: 2700, ExitStatus: 1, HooksInstalled: true}
	other := exit
	other.Runtime = core.ProcessIncarnation{PID: 703, StartIdentity: "another-runtime"}
	refuse("another runtime", other)
	owner := exit
	owner.Intent.Owner = core.ProcessIncarnation{PID: 704, StartIdentity: "another-owner"}
	refuse("another admission owner", owner)
	before := exit
	before.BeforeAdmission = true
	refuse("before admission", before)
	for _, change := range []struct{ name, set, reset string }{
		{"another provider session", "UPDATE bindings SET observed_provider_session_id='11111111-1111-4111-8111-111111111111' WHERE identity_id=?",
			"UPDATE bindings SET observed_provider_session_id='" + savedResumeSession + "' WHERE identity_id=?"},
		{"another remembered mode", "UPDATE identity_session_preferences SET runtime_mode='shared' WHERE identity_id=?",
			"UPDATE identity_session_preferences SET runtime_mode='default' WHERE identity_id=?"},
		{"another remembered harness", "UPDATE identity_session_preferences SET remembered_harness='codex' WHERE identity_id=?",
			"UPDATE identity_session_preferences SET remembered_harness='claude' WHERE identity_id=?"},
	} {
		editResumeFixture(t, store, change.set, bindingOwnerID)
		refuse(change.name, exit)
		editResumeFixture(t, store, change.reset, bindingOwnerID)
	}
	var stale bool
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var err error
		stale, err = tx.Bindings().SettleResumeLaunch(ports.ResumeLaunchExit{Intent: *pending, Runtime: runtime,
			ObservedAtMs: 2700, ExitStatus: 0})
		return err
	})
	if got := resumeFixtureSnapshot(t, store, bindingOwnerID).Selected; stale || got.PendingAtMs != nil {
		t.Fatalf("explicit channel resume did not settle: stale %v, %+v", stale, got)
	}
}

// recordedResumeExit is native record_launched_exit on prior: the exited
// incarnation, its launch owner and the resumed session, Ended.
func recordedResumeExit(current *core.Binding, prior core.Binding, exit ports.ResumeLaunchExit) bool {
	want := prior
	ended := "ended"
	session := exit.Intent.Resume.ProviderSession
	runtime, owner := exit.Runtime, exit.Intent.Owner
	want.Session.RuntimeState, want.Session.LastTransition = ended, &ended
	want.Session.Runtime, want.Session.LaunchOwner, want.Session.ProviderSessionID = &runtime, &owner, &session
	want.Session.PlainProgram = nil
	return current != nil && reflect.DeepEqual(*current, want)
}

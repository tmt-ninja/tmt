package storage

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestDigestIdleBindingRequiresExactIdleAndNoOpenContinuation(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	seedDigestRequest(t, store, 1, false)
	if _, err := store.db.ExecContext(ctx, `UPDATE bindings SET runtime_state='running',last_transition='started',
		runtime_pid=601,runtime_start_identity='runtime',launch_owner_pid=600,launch_owner_start_identity='owner',
		observed_provider_session_id='session' WHERE id=?`, binding.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
		VALUES (?,'claude','claude','default','session',3,
		'{"activity":{"session":"session","pid":601,"start":"runtime","state":"idle","turn":null,"sinceMs":10000,"lastActivityMs":10000}}')`,
		bindingOwnerID); err != nil {
		t.Fatal(err)
	}
	idle, err := store.DigestIdleBinding(ctx, bindingOwnerID)
	if err != nil || idle == nil || idle.Driver != core.DriverClaude || idle.ProviderSession != "session" ||
		idle.Expected.ID != binding.ID || idle.Expected.Session.Runtime == nil || idle.Expected.Session.Runtime.PID != 601 {
		t.Fatalf("idle launch = %+v, %v", idle, err)
	}
	for _, id := range []core.IdentityID{"unknown-identity", bindingOtherID} {
		if got, err := store.DigestIdleBinding(ctx, id); err != nil || got != nil {
			t.Fatalf("unbound or missing identity = %+v, %v", got, err)
		}
	}
	for _, change := range []struct{ field, rejected, restored string }{
		{"driver_state_version", "7", "3"},
		{"provider_session_id", "'different-session'", "'session'"},
		{"driver_state", "json_set(driver_state,'$.activity.state','working')", "json_set(driver_state,'$.activity.state','idle')"},
	} {
		if _, err := store.db.ExecContext(ctx, "UPDATE identity_session_preferences SET "+change.field+"="+change.rejected+" WHERE identity_id=?", bindingOwnerID); err != nil {
			t.Fatal(err)
		}
		if got, err := store.DigestIdleBinding(ctx, bindingOwnerID); err != nil || got != nil {
			t.Fatalf("ineligible %s = %+v, %v", change.field, got, err)
		}
		if _, err := store.db.ExecContext(ctx, "UPDATE identity_session_preferences SET "+change.field+"="+change.restored+" WHERE identity_id=?", bindingOwnerID); err != nil {
			t.Fatal(err)
		}
	}

	claim := core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
		Opportunity: core.DigestOpportunityTurnBoundary, Kind: core.DigestProjectionFull, NowMs: 12000, Launch: idle}
	if got, err := store.Claim(ctx, claim); err != nil || got == nil {
		t.Fatalf("turn-boundary claim = %+v, %v", got, err)
	}
	settle := core.DigestSettlement{IdentityID: claim.IdentityID, ChecklistID: claim.ChecklistID, AttemptToken: claim.AttemptToken,
		Outcome: core.DigestStateUncertain, NowMs: 12100}
	if changed, err := store.Settle(ctx, settle); err != nil || !changed {
		t.Fatalf("settle continuation = %v, %v", changed, err)
	}
	if got, err := store.DigestIdleBinding(ctx, bindingOwnerID); err != nil || got != nil {
		t.Fatalf("open continuation admitted an idle launch: %+v, %v", got, err)
	}

	end := ports.LaunchEnd{Expected: idle.Expected, Owner: *idle.Expected.Session.LaunchOwner,
		Runtime: *idle.Expected.Session.Runtime, ObservedAtMs: 12200}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		wrong := end
		wrong.Runtime.PID++
		ok, err := tx.Bindings().EndLaunch(wrong)
		requireBindingChange(t, ok, err, false)
		return nil
	})
	var confirmed *uint64
	if err := store.db.QueryRowContext(ctx, "SELECT confirmed_at_ms FROM focus_checklists WHERE id=?", claim.ChecklistID).Scan(&confirmed); err != nil || confirmed != nil {
		t.Fatalf("superseded runtime confirmed continuation: %v, %v", confirmed, err)
	}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().EndLaunch(end)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	if err := store.db.QueryRowContext(ctx, "SELECT confirmed_at_ms FROM focus_checklists WHERE id=?", claim.ChecklistID).Scan(&confirmed); err != nil ||
		confirmed == nil || *confirmed != end.ObservedAtMs {
		t.Fatalf("exact launch end did not confirm continuation: %v, %v", confirmed, err)
	}
}

func TestDigestIdleBindingReadsNativeAgyAndPiActivity(t *testing.T) {
	for _, driver := range []core.DriverName{"agy", "pi"} {
		t.Run(string(driver), func(t *testing.T) {
			parallelStorageFixture(t)
			store := bindingFixture(t)
			seedAdvisoryWakeActivity(t, store, "idle")
			ctx := t.Context()
			editResumeFixture(t, store, `UPDATE identity_session_preferences SET preferred_harness=?1,
				remembered_harness=?1,driver_state=json_set(driver_state,'$.activity.turn',NULL) WHERE identity_id=?2`, driver, bindingOwnerID)
			idle := func() *core.DigestLaunchFence {
				t.Helper()
				fence, err := store.DigestIdleBinding(ctx, bindingOwnerID)
				if err != nil {
					t.Fatal(err)
				}
				return fence
			}
			before := roomFixtureCursor(t, store)
			if fence := idle(); fence == nil || fence.Driver != driver || fence.ProviderSession != "captured-session" ||
				fence.Expected.Session.Runtime == nil || fence.Expected.Session.Runtime.PID != 120 ||
				roomFixtureCursor(t, store) != before {
				t.Fatalf("exact %s idle fence = %+v", driver, fence)
			}
			editResumeFixture(t, store, "UPDATE bindings SET observed_provider_session_id='another-session' WHERE identity_id=?", bindingOwnerID)
			if fence := idle(); fence != nil {
				t.Fatalf("different provider session inherited idle: %+v", fence)
			}
			editResumeFixture(t, store, "UPDATE bindings SET observed_provider_session_id='captured-session',runtime_start_identity='reused-pid' WHERE identity_id=?", bindingOwnerID)
			if fence := idle(); fence != nil {
				t.Fatalf("same PID with different start inherited idle: %+v", fence)
			}
			editResumeFixture(t, store, "UPDATE bindings SET runtime_start_identity='runtime-start' WHERE identity_id=?", bindingOwnerID)
			editResumeFixture(t, store, "UPDATE identity_session_preferences SET driver_state_version=4 WHERE identity_id=?", bindingOwnerID)
			if fence := idle(); fence != nil {
				t.Fatalf("version-four state missing required counters inherited idle: %+v", fence)
			}
			editResumeFixture(t, store, "UPDATE identity_session_preferences SET driver_state_version=7 WHERE identity_id=?", bindingOwnerID)
			if fence := idle(); fence != nil {
				t.Fatalf("unreadable future version inherited idle: %+v", fence)
			}
			editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state_version=3,
				driver_state=json_set(driver_state,'$.activity.state','working') WHERE identity_id=?`, bindingOwnerID)
			if fence := idle(); fence != nil {
				t.Fatalf("working activity was admitted as idle: %+v", fence)
			}
		})
	}
}

func TestNonTmuxDigestIdleClaimKeepsSavedRuntimeAndStopFence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	seedDigestRequest(t, store, 1, false)
	editResumeFixture(t, store, `UPDATE bindings SET transport='pty',pane_id='pty_fixture',runtime_state='ended',
		last_transition='ended',runtime_pid=601,runtime_start_identity='runtime',observed_provider_session_id='session' WHERE id=?`, binding.ID)
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state_version,driver_state)
		VALUES (?,'claude','claude','default','session',3,
		'{"activity":{"session":"session","pid":601,"start":"runtime","state":"idle","turn":null,"sinceMs":10000,"lastActivityMs":10000}}')`,
		bindingOwnerID)
	if _, err := store.MarkDue(ctx, core.DigestDueQuery{IdentityID: bindingOwnerID, NowMs: 12000}); err != nil {
		t.Fatal(err)
	}
	fence, err := store.DigestIdleBinding(ctx, bindingOwnerID)
	if err != nil || fence == nil || fence.Expected.Session.RuntimeState != "ended" || fence.Expected.Session.LaunchOwner != nil {
		t.Fatalf("ended ownerless candidate = %+v, %v", fence, err)
	}
	claim := core.DigestClaim{IdentityID: bindingOwnerID, ChecklistID: digestTestChecklist, AttemptToken: digestTestToken,
		Opportunity: core.DigestOpportunityTurnBoundary, Kind: core.DigestProjectionFull, NowMs: 12000, Launch: fence}
	if got, err := store.Claim(ctx, claim); got != nil || !errors.Is(err, DigestLaunchBindingChanged) {
		t.Fatalf("Stop admitted the idle-only row: %+v, %v", got, err)
	}
	claim.Opportunity = core.DigestOpportunityIdle
	editResumeFixture(t, store, "UPDATE bindings SET last_transition='started' WHERE id=?", binding.ID)
	if got, err := store.Claim(ctx, claim); got != nil || !errors.Is(err, DigestLaunchBindingChanged) {
		t.Fatalf("idle claim admitted exact row drift: %+v, %v", got, err)
	}
	editResumeFixture(t, store, "UPDATE bindings SET last_transition='ended' WHERE id=?", binding.ID)
	for _, flags := range [][2]any{{11000, nil}, {nil, 11001}, {11000, 11001}} {
		editResumeFixture(t, store, "UPDATE identity_session_preferences SET stale_at_ms=?,resume_pending_at_ms=? WHERE identity_id=?",
			flags[0], flags[1], bindingOwnerID)
		if got, err := store.DigestIdleBinding(ctx, bindingOwnerID); err != nil || !reflect.DeepEqual(got, fence) {
			t.Fatalf("freshness flags %v hid remembered activity: %+v, %v", flags, got, err)
		}
	}
	handOverDigestContinuation(t, store, digestTestNext, digestTestNextToken, core.DigestStateDelivered)
	if got, err := store.Claim(ctx, claim); got != nil || !errors.Is(err, DigestLaunchBindingChanged) {
		t.Fatalf("idle claim admitted a new open continuation: %+v, %v", got, err)
	}
	if got, err := store.DigestIdleBinding(ctx, bindingOwnerID); got != nil || err != nil {
		t.Fatalf("idle reader admitted an open continuation: %+v, %v", got, err)
	}
	editResumeFixture(t, store, "UPDATE focus_checklists SET confirmed_at_ms=11900 WHERE id=?", digestTestNext)

	if got, err := store.Claim(ctx, claim); got == nil || err != nil {
		t.Fatalf("idle claim = %+v, %v", got, err)
	}
	after, err := store.DigestIdleBinding(ctx, bindingOwnerID)
	if err != nil || !reflect.DeepEqual(after, fence) {
		t.Fatalf("idle claim rewrote saved runtime: before %+v, after %+v, %v", fence, after, err)
	}
}

func TestNonTmuxIdleActivityUsesExactDecodedRememberedState(t *testing.T) {
	const raw = `{"activity":{"session":"session","pid":601,"start":"runtime","state":"idle","turn":null,"sinceMs":10000,"lastActivityMs":10000}}`
	const session = "session"
	remembered, preferred := core.DriverClaude, core.DriverCodex
	version := uint16(3)
	binding := core.Binding{
		Server:  core.ServerEvidence{Host: "pty"},
		Session: core.BindingSessionState{Runtime: &core.ProcessIncarnation{PID: 601, StartIdentity: "runtime"}, ProviderSessionID: new(session)},
	}
	for _, tc := range []struct {
		name, raw          string
		remembered         *core.DriverName
		usageCurrent, idle bool
	}{
		{"current", raw, &remembered, true, true},
		{"usage is not current", raw, &remembered, false, true},
		{"preferred only", raw, nil, false, false},
		{"missing activity", `{}`, &remembered, true, false},
		{"malformed activity", strings.Replace(raw, `"turn":null,`, "", 1), &remembered, true, false},
		{"unknown fields", strings.Replace(raw, `{"activity"`, `{"other":1,"activity"`, 1), &remembered, true, false},
		{"working", strings.Replace(raw, `"idle"`, `"working"`, 1), &remembered, true, false},
		{"different session", strings.Replace(raw, `"session":"session"`, `"session":"foreign"`, 1), &remembered, true, false},
		{"reused PID", strings.Replace(raw, `"start":"runtime"`, `"start":"replacement"`, 1), &remembered, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recipient := digestRecipient{binding: &binding, driver: &preferred, rememberedDriver: tc.remembered,
				rememberedSession: new(session), stateVersion: &version, rawState: []byte(tc.raw), currentUsage: tc.usageCurrent}
			driver, activity := recipient.savedIdleActivity()
			if (activity != nil) != tc.idle || tc.idle && driver != remembered || !tc.idle && driver != "" {
				t.Fatalf("driver %q, activity %+v, want idle %v", driver, activity, tc.idle)
			}
		})
	}
}

// A managed resume can already be admitted while the provider has not
// confirmed its remembered thread. Only this runtime's activity can be idle.
func TestDigestIdleOnAdmittedResumeRequiresCurrentActivity(t *testing.T) {
	for _, driver := range []core.DriverName{core.DriverCodex, core.DriverAgy} {
		t.Run(string(driver), func(t *testing.T) {
			store := resumedDigestMember(t, driver)
			ctx := t.Context()
			check := func(want bool) {
				t.Helper()
				got, err := store.DigestIdleBinding(ctx, bindingOwnerID)
				if err != nil || (got != nil) != want || got != nil && (got.Driver != driver || got.ProviderSession != "captured-session") {
					t.Fatalf("idle fence = %+v, %v, want idle %v", got, err, want)
				}
			}
			check(true)
			for _, row := range []struct{ table, set, restore string }{
				{"launch_observations", "status='intent'", "status='admitted'"},
				{"launch_observations", "owner_start='reused'", "owner_start='owner-start'"},
				{"launch_observations", "driver='claude'", "driver='" + string(driver) + "'"},
				{"identity_session_preferences", "resume_pending_at_ms=11000", "resume_pending_at_ms=9000"},
				{"identity_session_preferences", "stale_at_ms=11000", "stale_at_ms=NULL"},
				{"identity_session_preferences", "driver_state=json_set(driver_state,'$.activity.pid',119)", "driver_state=json_set(driver_state,'$.activity.pid',120)"},
				{"identity_session_preferences", "driver_state=json_set(driver_state,'$.activity.state','working')", "driver_state=json_set(driver_state,'$.activity.state','idle')"},
			} {
				editResumeFixture(t, store, "UPDATE "+row.table+" SET "+row.set)
				check(false)
				editResumeFixture(t, store, "UPDATE "+row.table+" SET "+row.restore)
				check(true)
			}
		})
	}
}

// A resumed Codex has reported nothing yet: its stored activity is that of the
// process before it. Only the admitted start of this process counts, and any
// report of this process ends it.
func TestDigestFirstTurnBindingNeedsTheAdmittedStartAndNoTurn(t *testing.T) {
	store := resumedDigestMember(t, core.DriverCodex)
	ctx := t.Context()
	const old = "driver_state=json_set(driver_state,'$.activity.pid',77,'$.activity.start','old-start')"
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET "+old)
	check := func(label string, want bool) {
		t.Helper()
		got, err := store.DigestFirstTurnBinding(ctx, bindingOwnerID)
		if err != nil || (got != nil) != want || got != nil && (!got.BeforeFirstTurn || got.Driver != core.DriverCodex || got.ProviderSession != "captured-session") {
			t.Fatalf("%s: first turn fence = %+v, %v, want %v", label, got, err, want)
		}
		if idle, err := store.DigestIdleBinding(ctx, bindingOwnerID); idle != nil || err != nil {
			t.Fatalf("%s: a start counts as idle: %+v, %v", label, idle, err)
		}
	}
	check("resumed", true)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET resume_pending_at_ms=NULL")
	check("resume without a pending start", false)
	editResumeFixture(t, store, "UPDATE bindings SET last_transition='started'")
	check("new session", true)
	editResumeFixture(t, store, "UPDATE bindings SET last_transition='resumed'")
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET resume_pending_at_ms=9000")
	for _, row := range []struct{ table, set, restore string }{
		{"launch_observations", "status='intent'", "status='admitted'"},
		{"launch_observations", "owner_start='reused'", "owner_start='owner-start'"},
		{"launch_observations", "driver='agy'", "driver='codex'"},
		{"bindings", "launch_owner_pid=NULL,launch_owner_start_identity=NULL", "launch_owner_pid=119,launch_owner_start_identity='owner-start'"},
		{"bindings", "runtime_state='unknown'", "runtime_state='running'"},
		{"bindings", "observed_provider_session_id='other'", "observed_provider_session_id='captured-session'"},
		{"identity_session_preferences", "resume_pending_at_ms=11000", "resume_pending_at_ms=9000"},
		{"identity_session_preferences", "stale_at_ms=11000", "stale_at_ms=NULL"},
		{"identity_session_preferences", "driver_state_version=99", "driver_state_version=3"},
		{"identity_session_preferences", "driver_state=json_set(driver_state,'$.activity.pid',120,'$.activity.start','runtime-start','$.activity.state','working')",
			"driver_state=json_set(driver_state,'$.activity.pid',77,'$.activity.start','old-start','$.activity.state','idle')"},
	} {
		editResumeFixture(t, store, "UPDATE "+row.table+" SET "+row.set)
		check(row.set, false)
		editResumeFixture(t, store, "UPDATE "+row.table+" SET "+row.restore)
		check(row.restore, true)
	}
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverAgy, "pi"} {
		other := resumedDigestMember(t, driver)
		editResumeFixture(t, other, "UPDATE identity_session_preferences SET "+old)
		got, err := other.DigestFirstTurnBinding(ctx, bindingOwnerID)
		if err != nil || (got != nil) != (driver == core.DriverClaude) || got != nil && (got.Driver != driver || !got.BeforeFirstTurn || got.ProviderSession != "captured-session") {
			t.Fatalf("%s first turn = %+v, %v", driver, got, err)
		}
	}
}

func resumedDigestMember(t *testing.T, driver core.DriverName) *Storage {
	t.Helper()
	store := bindingFixture(t)
	seedAdvisoryWakeActivity(t, store, "idle")
	editResumeFixture(t, store, "UPDATE bindings SET last_transition='resumed' WHERE id=?", bindingID1)
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET preferred_harness=?1,remembered_harness=?1,
		runtime_mode=CASE WHEN ?1='codex' THEN 'embedded' ELSE 'default' END,
		driver_state=json_set(driver_state,'$.activity.turn',NULL),resume_pending_at_ms=9000 WHERE identity_id=?2`, driver, bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO launch_observations(binding_id,owner_pid,owner_start,driver,created_at_ms,expires_at_ms,preferences_fingerprint,status)
		VALUES(?,119,'owner-start',?,9120,10000,?,'admitted')`, bindingID1, driver, strings.Repeat("a", 64))
	return store
}

func TestDigestFirstTurnBindingWithoutConversation(t *testing.T) {
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex, core.DriverAgy, "pi"} {
		t.Run(string(driver), func(t *testing.T) {
			s := resumedDigestMember(t, driver)
			editResumeFixture(t, s, "UPDATE bindings SET observed_provider_session_id=NULL,last_transition='started'")
			editResumeFixture(t, s, "UPDATE identity_session_preferences SET remembered_harness=NULL,provider_session_id=NULL,runtime_mode=NULL,resume_pending_at_ms=NULL,driver_state=NULL,driver_state_version=NULL")
			if driver == core.DriverAgy || driver == "pi" {
				editResumeFixture(t, s, "UPDATE launch_observations SET status='intent'")
			}
			check := func(want bool) {
				t.Helper()
				got, err := s.DigestFirstTurnBinding(t.Context(), bindingOwnerID)
				if err != nil || (got != nil) != want || got != nil && (got.Driver != driver || got.ProviderSession != "" || !got.BeforeFirstTurn) {
					t.Fatalf("launch = %+v, %v", got, err)
				}
			}
			check(true)
			editResumeFixture(t, s, "UPDATE launch_observations SET owner_start='other-owner'")
			check(false)
		})
	}
}

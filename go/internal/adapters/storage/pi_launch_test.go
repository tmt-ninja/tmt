package storage

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func piManagedFixture(t *testing.T) (*Storage, core.EndpointKey, ports.LaunchAdmission, ports.PiHookObservation) {
	t.Helper()
	store, key := piHookFixture(t)
	start := piHookEvent(t, store, key, core.PiHookStarted, "pi-one", 10_000)
	owner := core.ProcessIncarnation{PID: 42, StartIdentity: "owner-start"}
	start.Owner = &owner
	start.Model = "fixture/model"
	start.StartupInput, start.StartupReady = true, true
	intent := ports.LaunchIntent{Expected: start.Expected, Owner: owner, Driver: piDriver,
		CreatedAtMs: 9000, ExpiresAtMs: 86409000}
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().CreateLaunchIntent(intent)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	return store, key, ports.LaunchAdmission{Intent: intent, Runtime: start.Runtime, ObservedAtMs: 11000, Channel: new(false)}, start
}

func piAdmitFixture(t *testing.T, store *Storage, in ports.LaunchAdmission) *core.Binding {
	t.Helper()
	var binding *core.Binding
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		var err error
		binding, err = tx.Bindings().AdmitLaunch(in)
		return err
	})
	return binding
}

func requirePiUnlearned(t *testing.T, store *Storage, key core.EndpointKey) {
	t.Helper()
	target := piHookTarget(t, store, key)
	var count uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM identity_session_preferences").Scan(&count); err != nil {
		t.Fatal(err)
	}
	state := target.Binding.Session
	if count != 0 || state.RuntimeState != "unknown" || state.Runtime != nil || state.LaunchOwner != nil ||
		state.ProviderSessionID != nil {
		t.Fatalf("staging learned preferences or binding: %d %+v", count, state)
	}
}

// Native session_learning.rs::Learning::{defer,ended} keeps the exact staged
// row, including the original readiness document, until foreground admission.
func TestManagedPiPendingReplayEndAndConflictMatchNativeRows(t *testing.T) {
	parallelStorageFixture(t)
	var recorded strings.Builder
	for _, end := range []bool{true, false} {
		store, key, admission, start := piManagedFixture(t)
		observePiFixture(t, store, start, true)
		requirePiUnlearned(t, store, key)
		recorded.WriteString("pending " + piStoredRow(t, store, "launch_observations") + "\n")
		before := noticeChanges(t, store)
		replay := start
		replay.ObservedAtMs++
		replay.Model = "ignored/model"
		observePiFixture(t, store, replay, true)
		requireNoNoticeWrites(t, store, before)
		replay.Kind, replay.Session = core.PiHookEnded, "wrong-session"
		observePiFixture(t, store, replay, false)
		requireNoNoticeWrites(t, store, before)
		if end {
			replay.Session = start.Session
			observePiFixture(t, store, replay, true)
			requirePiUnlearned(t, store, key)
			recorded.WriteString("early-end " + piStoredRow(t, store, "launch_observations") + "\n")
			binding := piAdmitFixture(t, store, admission)
			if binding == nil || binding.Session.RuntimeState != "unknown" || binding.Session.LastTransition == nil ||
				*binding.Session.LastTransition != "ended" || binding.Session.ProviderSessionID == nil ||
				*binding.Session.ProviderSessionID != start.Session ||
				!sameOptionalIncarnation(binding.Session.LaunchOwner, start.Owner) {
				t.Fatalf("early-end foreground binding = %+v", binding)
			}
			for _, table := range []string{"bindings", "identity_session_preferences", "launch_observations"} {
				recorded.WriteString("admitted " + piStoredRow(t, store, table) + "\n")
			}
		} else {
			replay.Kind = core.PiHookStarted
			observePiFixture(t, store, replay, false)
			requirePiUnlearned(t, store, key)
			recorded.WriteString("conflict " + piStoredRow(t, store, "launch_observations") + "\n")
			if got := piAdmitFixture(t, store, admission); got != nil {
				t.Fatalf("conflicting Pi start admitted: %+v", got)
			}
		}
	}
	want, err := os.ReadFile("testdata/pi_launch_native_rows.txt")
	if err != nil {
		t.Fatal(err)
	}
	if recorded.String() != string(want) {
		t.Fatalf("managed Pi rows differ\nGo:\n%sNative:\n%s", recorded.String(), want)
	}
}

func TestManagedPiReadinessRequiresBothExactSignals(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name         string
		input, ready bool
	}{
		{"neither", false, false},
		{"hook_only", false, true},
		{"launch_only", true, false},
		{"both", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, key, admission, start := piManagedFixture(t)
			start.StartupInput, start.StartupReady = tc.input, tc.ready
			observePiFixture(t, store, start, true)
			requirePiUnlearned(t, store, key)
			admitted := piAdmitFixture(t, store, admission)
			if admitted == nil || admitted.Session.RuntimeState != "running" ||
				admitted.Session.ProviderSessionID == nil || *admitted.Session.ProviderSessionID != start.Session {
				t.Fatalf("Pi exact foreground = %+v", admitted)
			}
			var version uint16
			var state string
			if err := store.db.QueryRowContext(t.Context(), "SELECT driver_state_version,driver_state FROM identity_session_preferences").Scan(&version, &state); err != nil {
				t.Fatal(err)
			}
			idle := tc.input && tc.ready
			if idle != strings.Contains(state, `"state":"idle"`) ||
				idle == strings.Contains(state, `"noStartupIdle"`) ||
				(idle && version != 5) || (!idle && version != 6) {
				t.Fatalf("readiness version %d state %s", version, state)
			}
		})
	}
}

func TestManagedPiForegroundWithoutStageKeepsExactLateStartupIntent(t *testing.T) {
	parallelStorageFixture(t)
	store, key, admission, _ := piManagedFixture(t)
	binding := piAdmitFixture(t, store, admission)
	if binding == nil || binding.Session.ProviderSessionID != nil || binding.Session.RuntimeState != "running" {
		t.Fatalf("sessionless Pi foreground = %+v", binding)
	}
	late := piHookEvent(t, store, key, core.PiHookStarted, "pi-late", 12_000)
	late.StartupInput, late.StartupReady = true, true
	if late.Owner == nil || *late.Owner != admission.Intent.Owner {
		t.Fatalf("wrong late owner: %+v", late.Owner)
	}
	before := noticeChanges(t, store)
	wrong := late
	wrong.Runtime.StartIdentity = "different-incarnation"
	observePiFixture(t, store, wrong, false)
	requireNoNoticeWrites(t, store, before)
	observePiFixture(t, store, late, true)
	named := piHookTarget(t, store, key).Binding
	if named.Session.ProviderSessionID == nil || *named.Session.ProviderSessionID != late.Session ||
		named.Session.Runtime == nil || *named.Session.Runtime != late.Runtime {
		t.Fatalf("late binding = %+v", named)
	}
	var state, intentStatus string
	if err := store.db.QueryRowContext(t.Context(), `SELECT driver_state,(SELECT status FROM launch_observations)
		FROM identity_session_preferences`).Scan(&state, &intentStatus); err != nil ||
		!strings.Contains(state, `"state":"idle"`) || intentStatus != "admitted" {
		t.Fatalf("late Pi state = %s, status %s, %v", state, intentStatus, err)
	}
}

// #9487: a start read the binding before its launch was admitted and waited for
// the writer until after it.
func TestManagedPiStartThatWaitedThroughItsAdmissionIsLearned(t *testing.T) {
	parallelStorageFixture(t)
	for name, tc := range map[string]struct {
		change func(*ports.PiHookObservation)
		want   bool
	}{
		"the launch's own start": {func(*ports.PiHookObservation) {}, true},
		"another process":        {func(e *ports.PiHookObservation) { e.Runtime.StartIdentity = "different-incarnation" }, false},
		"another launch": {func(e *ports.PiHookObservation) {
			e.Owner = &core.ProcessIncarnation{PID: 43, StartIdentity: "owner-start"}
		}, false},
		"an end":    {func(e *ports.PiHookObservation) { e.Kind = core.PiHookEnded }, false},
		"no launch": {func(e *ports.PiHookObservation) { e.Owner = nil }, false},
	} {
		t.Run(name, func(t *testing.T) {
			store, key, admission, start := piManagedFixture(t)
			tc.change(&start)
			if binding := piAdmitFixture(t, store, admission); binding == nil || binding.Session.ProviderSessionID != nil {
				t.Fatalf("sessionless Pi foreground = %+v", binding)
			}
			observePiFixture(t, store, start, tc.want)
			session := piHookTarget(t, store, key).Binding.Session
			if learned := session.ProviderSessionID != nil; learned != tc.want || learned && *session.ProviderSessionID != start.Session ||
				session.RuntimeState != "running" || *session.Runtime != admission.Runtime {
				t.Fatalf("binding after the start = %+v", session)
			}
		})
	}
}

func TestManagedPiRefusesDriftAndUnsupportedAdmission(t *testing.T) {
	parallelStorageFixture(t)
	store, key, admission, start := piManagedFixture(t)
	refuse := func(event ports.PiHookObservation) {
		t.Helper()
		before := noticeChanges(t, store)
		observePiFixture(t, store, event, false)
		requireNoNoticeWrites(t, store, before)
	}
	wrong := start
	wrong.Owner = &core.ProcessIncarnation{PID: 42, StartIdentity: "reused-owner"}
	refuse(wrong)
	wrong = start
	wrong.ObservedAtMs = admission.Intent.ExpiresAtMs
	refuse(wrong)
	for _, invalid := range []func(*ports.LaunchAdmission){
		func(p *ports.LaunchAdmission) { p.LeaseSession = "a-session" },
		func(p *ports.LaunchAdmission) { p.Observed = ports.LaunchStopped },
	} {
		in := admission
		invalid(&in)
		before := noticeChanges(t, store)
		if got := piAdmitFixture(t, store, in); got != nil {
			t.Fatalf("unsupported Pi foreground admitted: %+v", got)
		}
		requireNoNoticeWrites(t, store, before)
	}
	// A Pi resume is admitted only for its own pending remembered session
	// (TestPiResumeAdmissionRecordsResumedLikeNative); a fresh intent
	// replayed with a resume expectation is drift, as for every driver.
	replayed := admission
	replayed.Intent.Resume = &core.ResumeExpectation{}
	before := noticeChanges(t, store)
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		got, err := tx.Bindings().AdmitLaunch(replayed)
		if got != nil {
			t.Fatalf("replayed Pi resume admitted: %+v", got)
		}
		return err
	})
	requireResumeFailure(t, err, "RUNTIME_CONFLICT", "resume_drift")
	requireNoNoticeWrites(t, store, before)
	observePiFixture(t, store, start, true)
	requirePiUnlearned(t, store, key)
	editResumeFixture(t, store, "INSERT INTO identity_session_preferences(identity_id,preferred_harness) VALUES (?,'claude')", bindingOwnerID)
	refuse(start)
	before = noticeChanges(t, store)
	if got := piAdmitFixture(t, store, admission); got != nil {
		t.Fatalf("drifted Pi foreground admitted: %+v", got)
	}
	requireNoNoticeWrites(t, store, before)
}

func TestManagedPiMismatchedForegroundCannotLearn(t *testing.T) {
	parallelStorageFixture(t)
	store, key, admission, start := piManagedFixture(t)
	observePiFixture(t, store, start, true)
	admission.Runtime.StartIdentity = "reused-child"
	if got := piAdmitFixture(t, store, admission); got != nil {
		t.Fatalf("mismatched Pi foreground admitted: %+v", got)
	}
	requirePiUnlearned(t, store, key)
	var status, reason string
	if err := store.db.QueryRowContext(t.Context(), "SELECT status,reason FROM launch_observations").
		Scan(&status, &reason); err != nil || status != "settled" || reason != "conflict" {
		t.Fatalf("pending Pi consequence = %s %s %v", status, reason, err)
	}
}

// Native run_command/admission.rs stores input.channel for every driver, and a
// Pi channel lease never supplies a lease session: Pi run --channel admits with
// channel=true, while a lease session or an exited foreground stays refused.
func TestManagedPiChannelLaunchAdmitsAndRemembersTheChannel(t *testing.T) {
	parallelStorageFixture(t)
	store, _, admission, start := piManagedFixture(t)
	observePiFixture(t, store, start, true)
	for _, invalid := range []func(*ports.LaunchAdmission){
		func(p *ports.LaunchAdmission) { p.LeaseSession = "a-session" },
		func(p *ports.LaunchAdmission) { p.Observed = ports.LaunchStopped },
	} {
		in := admission
		in.Channel = new(true)
		invalid(&in)
		before := noticeChanges(t, store)
		if got := piAdmitFixture(t, store, in); got != nil {
			t.Fatalf("unsupported Pi channel foreground admitted: %+v", got)
		}
		requireNoNoticeWrites(t, store, before)
	}
	admission.Channel = new(true)
	binding := piAdmitFixture(t, store, admission)
	if binding == nil || binding.Session.ProviderSessionID == nil || *binding.Session.ProviderSessionID != start.Session {
		t.Fatalf("Pi channel foreground binding = %+v", binding)
	}
	var harness string
	var channel *bool
	if err := store.db.QueryRowContext(t.Context(),
		"SELECT preferred_harness, channel FROM identity_session_preferences WHERE identity_id=?", bindingOwnerID).Scan(&harness, &channel); err != nil {
		t.Fatal(err)
	}
	if harness != string(piDriver) || channel == nil || !*channel {
		t.Fatalf("remembered %s channel %v", harness, channel)
	}
}

// A fresh Pi child that exited before admission (admission.rs:168-174,
// record_launched_exit): the child is keyed without a session and ended
// with its owner, the observation settles as LaunchEnded, Pi is the
// preferred driver with the launch's channel choice, and a replay changes
// nothing. A resume keeps its own settlement and is refused here.
func TestManagedPiExitBeforeAdmissionEndsTheExactChild(t *testing.T) {
	parallelStorageFixture(t)
	store, _, admission, start := piManagedFixture(t)
	admission.Observed = ports.LaunchExited
	resumed := admission
	resumed.Intent.Resume = &core.ResumeExpectation{}
	if got := piAdmitFixture(t, store, resumed); got != nil {
		t.Fatalf("exited Pi resume admitted %+v", got.Session)
	}
	got := piAdmitFixture(t, store, admission)
	if got == nil {
		t.Fatal("exited fresh Pi refused")
	}
	s := got.Session
	if s.RuntimeState != "ended" || s.LastTransition == nil || *s.LastTransition != "ended" ||
		s.Runtime == nil || *s.Runtime != start.Runtime || s.ProviderSessionID != nil ||
		s.LaunchOwner == nil || *s.LaunchOwner != admission.Intent.Owner || s.PlainProgram != nil {
		t.Fatalf("exited Pi = %+v", s)
	}
	var status, reason, preferred string
	var channel *bool
	if err := store.db.QueryRowContext(t.Context(), `SELECT (SELECT status FROM launch_observations),
		(SELECT reason FROM launch_observations), preferred_harness, channel FROM identity_session_preferences`).
		Scan(&status, &reason, &preferred, &channel); err != nil || status != "settled" || reason != "launch_ended" ||
		preferred != string(piDriver) || channel == nil || *channel {
		t.Fatalf("exited Pi observation %s/%s, preferred %s, channel %v, %v", status, reason, preferred, channel, err)
	}
	if replay := piAdmitFixture(t, store, admission); replay != nil {
		t.Fatalf("exited Pi replay = %+v", replay.Session)
	}
}

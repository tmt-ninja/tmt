package storage

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func piUIFixture(t *testing.T) (*Storage, core.EndpointKey) {
	t.Helper()
	store, key := piReplacementFixture(t, "running", "started")
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state_version=6,
		driver_state='{"model":"fixture/start","noStartupIdle":{"session":"pi-one","pid":120,"start":"pi-runtime"}}'`)
	return store, key
}

func piUIEvent(t *testing.T, store *Storage, key core.EndpointKey) ports.PiActivityObservation {
	t.Helper()
	target := piHookTarget(t, store, key)
	return ports.PiActivityObservation{Expected: target.Binding, PreferencesFingerprint: target.PreferencesFingerprint,
		Owner: target.Binding.Session.LaunchOwner, Runtime: piFixtureRuntime, Session: "pi-one",
		Kind: ports.PiActivityInputPrompt, InitialPrompt: true, ObservedAtMs: 12_000}
}

func observePiUIFixture(t *testing.T, store *Storage, event ports.PiActivityObservation, want bool) {
	t.Helper()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		got, err := tx.Bindings().ObservePiActivity(event)
		requireBindingChange(t, got, err, want)
		return nil
	})
}

func TestPiUIActivityMatchesNativeState(t *testing.T) {
	parallelStorageFixture(t)
	oracle, err := os.ReadFile("testdata/pi_activity_native_rows.txt")
	if err != nil {
		t.Fatal(err)
	}
	var actual strings.Builder
	for _, tc := range []struct {
		kind  ports.PiActivityKind
		model string
		now   uint64
	}{
		{ports.PiActivityInputPrompt, "fixture/wait", 12_000},
		{ports.PiActivityTurnEnded, "", 13_000},
		{ports.PiActivityToolFinished, "fixture/tool", 14_000},
	} {
		store, key := piUIFixture(t)
		binding := piStoredRow(t, store, "bindings")
		capture := piStoredRow(t, store, "capture_batches")
		waiting := piUIEvent(t, store, key)
		waiting.Model = "fixture/wait"
		observePiUIFixture(t, store, waiting, true)
		if tc.kind != ports.PiActivityInputPrompt {
			event := piUIEvent(t, store, key)
			event.Kind, event.Model, event.ObservedAtMs, event.InitialPrompt = tc.kind, tc.model, tc.now, false
			observePiUIFixture(t, store, event, true)
		}
		if piStoredRow(t, store, "bindings") != binding || piStoredRow(t, store, "capture_batches") != capture {
			t.Fatal("Pi UI activity changed binding or capture")
		}
		var version uint16
		var doc string
		if err := store.db.QueryRowContext(t.Context(), "SELECT driver_state_version,driver_state FROM identity_session_preferences").
			Scan(&version, &doc); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&actual, "%d %s\n", version, doc)
	}
	if actual.String() != string(oracle) {
		t.Fatalf("Pi UI state differs from native\nGo:\n%sNative:\n%s", actual.String(), oracle)
	}
}

func TestPiUIActivityRefusalsAreReadOnly(t *testing.T) {
	parallelStorageFixture(t)
	store, key := piUIFixture(t)
	refuse := func(t *testing.T, event ports.PiActivityObservation) {
		t.Helper()
		before := noticeChanges(t, store)
		observePiUIFixture(t, store, event, false)
		requireNoNoticeWrites(t, store, before)
	}
	event := piUIEvent(t, store, key)
	for _, tc := range []struct {
		name   string
		change func(*ports.PiActivityObservation)
	}{
		{"invalid zero kind", func(p *ports.PiActivityObservation) { p.Kind = ""; p.InitialPrompt = false }},
		{"unproved owner", func(p *ports.PiActivityObservation) { p.Owner = nil }},
		{"wrong runtime", func(p *ports.PiActivityObservation) { p.Runtime.PID++ }},
		{"wrong session", func(p *ports.PiActivityObservation) { p.Session = "other" }},
		{"changed binding", func(p *ports.PiActivityObservation) { p.Expected.PanePID++ }},
		{"first noninitial", func(p *ports.PiActivityObservation) { p.InitialPrompt = false }},
		{"first end", func(p *ports.PiActivityObservation) { p.Kind = ports.PiActivityTurnEnded; p.InitialPrompt = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := event
			tc.change(&bad)
			refuse(t, bad)
		})
	}
	t.Run("changed preferences", func(t *testing.T) {
		editResumeFixture(t, store, "UPDATE identity_session_preferences SET channel=1")
		refuse(t, event)
	})
	observePiUIFixture(t, store, piUIEvent(t, store, key), true)
	t.Run("replayed old fence", func(t *testing.T) { refuse(t, event) })
	t.Run("duplicate with model", func(t *testing.T) {
		event := piUIEvent(t, store, key)
		event.Model, event.ObservedAtMs = "fixture/rejected", 12_100
		refuse(t, event)
	})
	t.Run("backwards clock", func(t *testing.T) {
		event := piUIEvent(t, store, key)
		event.Kind, event.InitialPrompt, event.ObservedAtMs = ports.PiActivityToolFinished, false, 11_999
		refuse(t, event)
	})
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='shared'")
	t.Run("wrong remembered mode", func(t *testing.T) { refuse(t, piUIEvent(t, store, key)) })
}

func TestPiUIActivityCanUseExactIndependentSession(t *testing.T) {
	parallelStorageFixture(t)
	store, key := piUIFixture(t)
	editResumeFixture(t, store, "UPDATE bindings SET launch_owner_pid=NULL,launch_owner_start_identity=NULL")
	event := piUIEvent(t, store, key)
	if event.Owner != nil || event.Runtime != (core.ProcessIncarnation{PID: 120, StartIdentity: "pi-runtime"}) {
		t.Fatalf("independent event: %+v", event)
	}
	observePiUIFixture(t, store, event, true)
}

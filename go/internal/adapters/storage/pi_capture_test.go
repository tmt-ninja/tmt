package storage

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func piCaptureFixture(t *testing.T, independent bool) (*Storage, core.EndpointKey, ports.HookCapturePreparation) {
	t.Helper()
	store, key := piUIFixture(t)
	if independent {
		editResumeFixture(t, store, "UPDATE bindings SET launch_owner_pid=NULL,launch_owner_start_identity=NULL")
	}
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET driver_state_version=6,
		driver_state='{"model":"fixture/start","activity":{"session":"pi-one","pid":120,"start":"pi-runtime","state":"working","turn":null,"sinceMs":12000,"lastActivityMs":12000},"noStartupIdle":{"session":"pi-one","pid":120,"start":"pi-runtime"}}'`)
	target := piHookTarget(t, store, key)
	input := ports.HookCapturePreparation{
		Expected: target.Binding, Runtime: piFixtureRuntime, Driver: piDriver,
		ProviderSession: "pi-one", ObservedAtMs: 13_000,
		CaptureSelectionFingerprint: target.CaptureSelectionFingerprint,
	}
	if target.Binding.Session.LaunchOwner != nil {
		input.Owner = *target.Binding.Session.LaunchOwner
	}
	return store, key, input
}

func TestPiCaptureSelectionRequiresExactAuthority(t *testing.T) {
	parallelStorageFixture(t)
	store, key, input := piCaptureFixture(t, true)
	refuse := func(t *testing.T, input ports.HookCapturePreparation) {
		t.Helper()
		before := noticeChanges(t, store)
		event, err := store.PrepareHookCapture(t.Context(), input)
		if err != nil || event != nil {
			t.Fatalf("refused Pi capture: %+v, %v", event, err)
		}
		requireNoNoticeWrites(t, store, before)
	}
	for _, tc := range []struct {
		name  string
		drift func(*ports.HookCapturePreparation)
	}{
		{"empty selection", func(p *ports.HookCapturePreparation) { p.CaptureSelectionFingerprint = "" }},
		{"wrong owner", func(p *ports.HookCapturePreparation) {
			p.Owner = core.ProcessIncarnation{PID: 1, StartIdentity: "wrong"}
		}},
		{"wrong runtime", func(p *ports.HookCapturePreparation) { p.Runtime.StartIdentity = "wrong" }},
		{"wrong session", func(p *ports.HookCapturePreparation) { p.ProviderSession = "wrong" }},
		{"stale binding", func(p *ports.HookCapturePreparation) { p.Expected.PanePID++ }},
		{"provider turn", func(p *ports.HookCapturePreparation) { turn := "invented"; p.Turn = &turn }},
		{"continuation", func(p *ports.HookCapturePreparation) { p.Continuation = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drifted := input
			tc.drift(&drifted)
			refuse(t, drifted)
		})
	}

	for _, tc := range []struct {
		name, change, restore string
	}{
		{"channel", "UPDATE identity_session_preferences SET channel=NULL", "UPDATE identity_session_preferences SET channel=0"},
		{"preferred", "UPDATE identity_session_preferences SET preferred_harness='codex'", "UPDATE identity_session_preferences SET preferred_harness='pi'"},
		{"stale", "UPDATE identity_session_preferences SET stale_at_ms=123", "UPDATE identity_session_preferences SET stale_at_ms=NULL"},
		{"pending", "UPDATE identity_session_preferences SET resume_pending_at_ms=123", "UPDATE identity_session_preferences SET resume_pending_at_ms=NULL"},
		{"retained record", `INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id)
			SELECT identity_id,'codex','embedded','retained-thread' FROM identity_session_preferences`,
			"DELETE FROM identity_resume_records WHERE harness='codex'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			editResumeFixture(t, store, tc.change)
			refuse(t, input)
			editResumeFixture(t, store, tc.restore)
		})
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='shared'")
	refuse(t, input)
	input.CaptureSelectionFingerprint = piHookTarget(t, store, key).CaptureSelectionFingerprint
	refuse(t, input) // A fresh wrong-mode selection is still outside Pi capture.
}

func TestPiCaptureLatestActivityAndExactBatchMatchNativeRows(t *testing.T) {
	parallelStorageFixture(t)
	store, key, input := piCaptureFixture(t, true)
	editResumeFixture(t, store, `UPDATE identity_session_preferences
		SET driver_state_version=3,driver_state=json_remove(driver_state,'$.noStartupIdle')`)
	input.CaptureSelectionFingerprint = piHookTarget(t, store, key).CaptureSelectionFingerprint
	// Native prepare tolerates changes to the current activity document and
	// computes admission from the latest state, while keeping the exact batch.
	editResumeFixture(t, store, `UPDATE identity_session_preferences
		SET driver_state_version=6,driver_state=json_set(driver_state,'$.activity.state','waiting',
			'$.activity.lastActivityMs',12001,'$.noStartupIdle',json_object('session','pi-one','pid',120,'start','pi-runtime'))`)
	model := "fixture/settled"
	input.Model = &model
	input.Final = &core.HookFinalText{Text: "Pi final 🐈", OriginalBytes: uint64(len("Pi final 🐈"))}
	prepared, err := store.PrepareHookCapture(t.Context(), input)
	if err != nil || prepared == nil || prepared.Capture.Admitted != core.HookCaptureCommitted ||
		prepared.Capture.Provisional || prepared.Capture.Batch == nil || *prepared.Capture.Batch != "old-pi-capture" {
		t.Fatalf("independent admission: %+v, %v", prepared, err)
	}
	receipt, err := store.CommitCapture(t.Context(), *prepared)
	if err != nil || receipt.Outcome != core.HookCaptureCommitted {
		t.Fatalf("commit Pi capture: %+v, %v", receipt, err)
	}
	before := noticeChanges(t, store)
	replay, err := store.CommitCapture(t.Context(), *prepared)
	if err != nil || replay.Outcome != core.HookCaptureCommitted || replay.CommittedAtMs != receipt.CommittedAtMs {
		t.Fatalf("replay Pi capture: %+v, %v", replay, err)
	}
	requireNoNoticeWrites(t, store, before)
	assertPiFinalRows(t, store)
}

func assertPiFinalRows(t *testing.T, store *Storage) {
	t.Helper()
	want, err := os.ReadFile("testdata/pi_capture_native_rows.txt")
	if err != nil {
		t.Fatal(err)
	}
	var actual strings.Builder
	for _, table := range []string{"identity_session_preferences", "recent_responses", "capture_entries"} {
		fmt.Fprintln(&actual, piStoredRow(t, store, table))
	}
	if actual.String() != string(want) {
		t.Fatalf("Pi settled rows differ from native\nGo:\n%sNative:\n%s", &actual, want)
	}
}

func TestPiCaptureManagedInterruptPublishesNoText(t *testing.T) {
	parallelStorageFixture(t)
	store, _, input := piCaptureFixture(t, false)
	bad := input
	bad.Owner = core.ProcessIncarnation{}
	if prepared, err := store.PrepareHookCapture(t.Context(), bad); err != nil || prepared != nil {
		t.Fatalf("unproved managed capture: %+v, %v", prepared, err)
	}
	input.Interrupted = true
	input.Final = &core.HookFinalText{Text: "ignored", OriginalBytes: 7}
	transcript := "ignored"
	input.FollowUp = core.HookCaptureFollowUp{Usage: true, Transcript: &transcript}
	prepared, err := store.PrepareHookCapture(t.Context(), input)
	if err != nil || prepared == nil || prepared.Capture.Admitted != core.HookCaptureCommitted ||
		prepared.Capture.Response != nil || prepared.FollowUp.Usage || prepared.FollowUp.Transcript != nil {
		t.Fatalf("managed interruption: %+v, %v", prepared, err)
	}
	if receipt, err := store.CommitCapture(t.Context(), *prepared); err != nil || receipt.Outcome != core.HookCaptureCommitted {
		t.Fatalf("commit interruption: %+v, %v", receipt, err)
	}
	var count int
	if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM recent_responses").Scan(&count); err != nil || count != 0 {
		t.Fatalf("interruption retained %d rows, %v", count, err)
	}
}

func TestLegacyCaptureDriversIgnorePiSelection(t *testing.T) {
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		t.Run(string(driver), func(t *testing.T) {
			parallelStorageFixture(t)
			store, input := capturePreparationFixture(t)
			input.Driver = driver
			editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness=?1,remembered_harness=?1", driver)
			if driver == core.DriverCodex {
				// The Codex batch proves its own selection independently of the Pi field.
				if err := store.transact(t.Context(), false, func(r records) error {
					_, err := beginPromptBatch(r, promptBoundary{
						binding: input.Expected, driver: driver, runtime: input.Runtime,
						session: input.ProviderSession, turn: input.Turn, now: input.ObservedAtMs - 1,
					})
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			for _, fingerprint := range []string{"", "not a Pi selection"} {
				input.CaptureSelectionFingerprint = fingerprint
				event, err := store.PrepareHookCapture(t.Context(), input)
				if err != nil || event == nil || event.Capture.Admitted != core.HookCaptureCommitted {
					t.Fatalf("%s capture rejected with irrelevant selection: %+v, %v", driver, event, err)
				}
			}
			input.Owner = core.ProcessIncarnation{}
			if event, err := store.PrepareHookCapture(t.Context(), input); err != nil || event != nil {
				t.Fatalf("%s capture accepted missing owner: %+v, %v", driver, event, err)
			}
		})
	}
}

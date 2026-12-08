package storage

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const hookUsageBatch = "1f2f8c9c-ecc4-46e5-9230-e08a7bf54f61"
const hookUsageBaseline = `{"inputTokens":0,"outputTokens":0,"cachedInputTokens":0,"coveredMs":0,"readAtMs":6000}`

func hookUsageFixture(t *testing.T) (*Storage, core.HookCaptureEvent) {
	t.Helper()
	store := runtimeUsageFixture(t)
	editResumeFixture(t, store, `INSERT INTO capture_batches
		(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		VALUES(?1,?2,?3,'claude','fixture-session',13,'runtime',6500)`, hookUsageBatch, bindingOwnerID, bindingID1)
	capture := &core.HookPendingCapture{
		Identity: bindingOwnerID, Binding: bindingID1, Batch: new(hookUsageBatch),
		Provider: "claude", Session: "fixture-session", PID: 13, Start: "runtime", NowMs: 10000,
		Admitted: core.HookCaptureCommitted,
	}
	if err := store.transact(t.Context(), true, func(r records) error {
		var err error
		capture.BindingFingerprint, err = captureBindingFingerprint(r, bindingOwnerID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	event := core.HookCaptureEvent{ID: hookID1, Version: 1, Capture: capture, FollowUp: core.HookCaptureFollowUp{Usage: true}}
	receipt, err := store.CommitCapture(t.Context(), event)
	if err != nil || receipt.Outcome != core.HookCaptureCommitted {
		t.Fatalf("durable capture = %+v, %v", receipt, err)
	}
	return store, event
}

func hookUsageReading(sequence, at uint64, tokens core.UsageTokens) *core.ConsumptionReading {
	return &core.ConsumptionReading{UsageTokens: tokens, CacheWriteTokens: new(uint64(0)),
		Epoch: "33333333-3333-4333-8333-333333333333", Sequence: sequence, ObservedAtMs: at, Complete: true}
}

func hookUsageWakeRows(t *testing.T, store *Storage) string {
	t.Helper()
	var rows string
	err := store.db.QueryRowContext(t.Context(), `SELECT json_group_array(json_array(started_ms,ended_ms,
		input_tokens,output_tokens,cached_input_tokens,models,measured,baseline) ORDER BY started_ms)
		FROM wake_turns WHERE identity_id=?`, bindingOwnerID).Scan(&rows)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func readHookUsageForTest(t *testing.T, store *Storage, event core.HookCaptureEvent) core.HookUsageTarget {
	t.Helper()
	target, err := store.ReadHookUsageTarget(t.Context(), event)
	if err != nil || target == nil || target.WakeEndedAtMs == nil || *target.WakeEndedAtMs != event.Capture.NowMs {
		t.Fatalf("queued usage target = %+v, %v", target, err)
	}
	return *target
}

// Native wake_ended_boundary_fences_newer_turns_and_closes_unreadable_or_unconsented_stops_unmeasured.
// The baseline/end sequence was run through Rust Storage::commit_runtime_observation
// on a private root using the main-derived native library, with WakeEnded only
// on the second sample. The fixture records raw selected SQLite row bytes.
func TestMeasuredHookUsageMatchesNativeRowsAndLeavesNewerWakeOpen(t *testing.T) {
	store, event := hookUsageFixture(t)
	ctx := t.Context()
	reading := hookUsageReading(1, 6000, core.UsageTokens{InputTokens: 100, OutputTokens: 50, CachedInputTokens: 10})
	locator := "project/session.jsonl"
	first := core.RuntimeUsageObservation{Expected: runtimeUsageTarget(t, store), Reading: reading, ObservedAtMs: 6000, Locator: &locator}
	if ok, err := store.CommitRuntimeUsage(ctx, first); err != nil || !ok {
		t.Fatalf("baseline read = %v, %v", ok, err)
	}
	editResumeFixture(t, store, `INSERT INTO wake_turns(identity_id,started_ms,baseline)
		VALUES(?1,6500,?2),(?1,10500,NULL)`, bindingOwnerID, hookUsageBaseline)

	target := readHookUsageForTest(t, store, event)
	end := hookUsageReading(2, 11000, core.UsageTokens{InputTokens: 110, OutputTokens: 55, CachedInputTokens: 11})
	end.DeltaByModel = []core.UsageModel{{ModelID: "opus", CacheWriteTokens: new(uint64(0)),
		UsageTokens: core.UsageTokens{InputTokens: 10, OutputTokens: 5, CachedInputTokens: 1}}}
	sample := core.RuntimeUsageObservation{Expected: target.Usage, Reading: end, ObservedAtMs: 11000, Locator: &locator}
	if ok, err := store.CommitHookUsage(ctx, target, &sample); err != nil || !ok {
		t.Fatalf("measured Stop = %v, %v", ok, err)
	}
	want, err := os.ReadFile("testdata/hook_usage_native_rows.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	got := runtimeUsageRows(t, store) + "\n" + hookUsageWakeRows(t, store) + "\n"
	if got != string(want) {
		t.Fatalf("measured Stop row bytes differ from native:\n%s\nwant:\n%s", got, want)
	}
}

// These are the two unmeasured branches in the same native WakeEnded test.
func TestHookUsageUnconsentedAndUnreadableStopsCloseWithoutMeasurement(t *testing.T) {
	for _, name := range []string{"unconsented", "unreadable"} {
		t.Run(name, func(t *testing.T) {
			store, event := hookUsageFixture(t)
			ctx := t.Context()
			editResumeFixture(t, store, `INSERT INTO wake_turns(identity_id,started_ms,baseline)
				VALUES(?1,6500,?2),(?1,10500,NULL)`, bindingOwnerID, hookUsageBaseline)
			target := readHookUsageForTest(t, store, event)
			var sample *core.RuntimeUsageObservation
			if name == "unreadable" {
				sample = &core.RuntimeUsageObservation{Expected: target.Usage, ObservedAtMs: 11000}
			}
			if ok, err := store.CommitHookUsage(ctx, target, sample); err != nil || !ok {
				t.Fatalf("unmeasured Stop = %v, %v", ok, err)
			}
			want := `[[6500,10000,0,0,0,null,0,"{\"inputTokens\":0,\"outputTokens\":0,\"cachedInputTokens\":0,\"coveredMs\":0,\"readAtMs\":6000}"],[10500,null,null,null,null,null,0,null]]`
			if got := hookUsageWakeRows(t, store); got != want {
				t.Fatalf("unmeasured Stop rows = %s, want %s", got, want)
			}
			var count int
			var sampledAt *uint64
			if err := store.db.QueryRowContext(ctx, "SELECT count(*),max(sampled_at_ms) FROM consumption_sources").Scan(&count, &sampledAt); err != nil {
				t.Fatal(err)
			}
			if sample == nil && (count != 0 || sampledAt != nil) ||
				sample != nil && (count != 1 || sampledAt == nil || *sampledAt != sample.ObservedAtMs) {
				t.Fatalf("sampled gap evidence = %d, %v", count, sampledAt)
			}
		})
	}
}

func TestHookUsageRequiresReceiptAndRefusesStaleFenceWithoutWrites(t *testing.T) {
	for _, drift := range []struct {
		name, sql string
	}{
		{"batch", "UPDATE capture_batches SET closed_ms=10001 WHERE identity_id=?"},
		{"thread", "UPDATE bindings SET observed_provider_session_id='successor' WHERE identity_id=?"},
		{"preferences", "UPDATE identity_session_preferences SET driver_state_version=1,driver_state='{}' WHERE identity_id=?"},
	} {
		t.Run(drift.name, func(t *testing.T) {
			store, event := hookUsageFixture(t)
			ctx := t.Context()
			uncommitted := event
			uncommitted.ID = hookID2
			if result, err := store.ReadHookUsageTarget(ctx, uncommitted); result != nil || !errors.Is(err, errQueuedHookReceipt) {
				t.Fatalf("missing receipt = %+v, %v", result, err)
			}
			content := event
			content.FollowUp.Transcript = new("not part of the storage seam")
			if result, err := store.ReadHookUsageTarget(ctx, content); result != nil || !errors.Is(err, errUsageEvidence) {
				t.Fatalf("content-bearing event = %+v, %v", result, err)
			}

			target := readHookUsageForTest(t, store, event)
			editResumeFixture(t, store, `INSERT INTO wake_turns(identity_id,started_ms,baseline)
				VALUES(?1,6500,?2)`, bindingOwnerID, hookUsageBaseline)
			editResumeFixture(t, store, drift.sql, bindingOwnerID)
			before := runtimeUsageRows(t, store) + "\n" + hookUsageWakeRows(t, store)
			cursor := roomFixtureCursor(t, store)
			if ok, err := store.CommitHookUsage(ctx, target, &core.RuntimeUsageObservation{
				Expected: target.Usage, ObservedAtMs: 11000, Locator: new("safe/source.jsonl"),
			}); err != nil || ok {
				t.Fatalf("drifted queued usage = %v, %v", ok, err)
			}
			after := runtimeUsageRows(t, store) + "\n" + hookUsageWakeRows(t, store)
			if after != before || roomFixtureCursor(t, store) != cursor {
				t.Fatalf("drift wrote rows:\n%s\nwant:\n%s", after, before)
			}
			if !strings.Contains(after, "[[6500,null,") {
				t.Fatalf("original wake was closed: %s", after)
			}
		})
	}
}

func TestDirectUsageOnlyHookSampleKeepsReceiptAndWakeUntouched(t *testing.T) {
	for _, row := range []struct {
		name, drift string
		batch       bool
	}{
		{name: "current batch", batch: true},
		{name: "no batch"},
		{name: "closed batch", batch: true, drift: "UPDATE capture_batches SET closed_ms=3000"},
		{name: "replaced owner", batch: true, drift: "UPDATE bindings SET launch_owner_start_identity='new-owner'"},
		{name: "replaced runtime", batch: true, drift: "UPDATE bindings SET runtime_start_identity='new-runtime'"},
		{name: "different remembered session", batch: true, drift: "UPDATE identity_session_preferences SET provider_session_id='other-session'"},
		{name: "refreshed usage snapshot", batch: true, drift: "UPDATE identity_session_preferences SET driver_state='{}'"},
	} {
		t.Run(row.name, func(t *testing.T) {
			store, intent, start := codexHookFixture(t)
			ctx := t.Context()
			createCodexHookIntent(t, store, intent)
			observeCodexFixture(t, store, start, true)
			binding := admitCodexFixture(t, store, intent, start.Runtime)
			if binding == nil {
				t.Fatal("Codex launch was not admitted")
			}
			if row.batch {
				turn := start
				turn.Expected, turn.Kind, turn.Turn, turn.ObservedAtMs = *binding, core.CodexHookTurnStarted, "turn-one", 2850
				observeCodexFixture(t, store, turn, true)
			}
			current := resumeFixtureSnapshot(t, store, binding.IdentityID)
			event, err := store.PrepareHookCapture(ctx, ports.HookCapturePreparation{
				Expected: *current.PriorBinding, Owner: start.Owner, Runtime: start.Runtime, Driver: core.DriverCodex,
				ProviderSession: start.Session, ObservedAtMs: 2900, UsageOnly: true,
				FollowUp: core.HookCaptureFollowUp{Usage: true},
			})
			if err != nil || event == nil || event.Capture == nil || (event.Capture.Batch != nil) != row.batch {
				t.Fatalf("prepared usage-only event = %+v (%v)", event, err)
			}
			if target, err := store.ReadHookUsageTarget(ctx, *event); target != nil || !errors.Is(err, errQueuedHookReceipt) {
				t.Fatalf("queued reader accepted receipt-free event: %+v (%v)", target, err)
			}
			target, err := store.ReadDirectUsageOnlyHookTarget(ctx, *event)
			if err != nil || target == nil {
				t.Fatalf("direct target without receipt = %+v (%v)", target, err)
			}
			ordinary := *event
			capture := *event.Capture
			capture.Turn = new("turn-one")
			ordinary.Capture = &capture
			if target, err := store.ReadDirectUsageOnlyHookTarget(ctx, ordinary); target != nil || !errors.Is(err, errUsageEvidence) {
				t.Fatalf("direct reader accepted a correlated Stop: %+v (%v)", target, err)
			}
			editResumeFixture(t, store, `INSERT INTO wake_turns(identity_id,started_ms,baseline)
				VALUES(?,?,NULL)`, binding.IdentityID, 2800)
			wake := hookUsageWakeRows(t, store)
			if row.drift != "" {
				editResumeFixture(t, store, row.drift)
			}
			before := runtimeUsageRows(t, store)
			sample := core.RuntimeUsageObservation{Expected: *target, ObservedAtMs: 3100,
				Reading: hookUsageReading(1, 3100, core.UsageTokens{InputTokens: 10}), Locator: new("project/session.jsonl")}
			committed, err := store.CommitDirectUsageOnlyHookSample(ctx, *event, sample)
			if err != nil || committed != (row.drift == "") {
				t.Fatalf("direct sample = %t (%v), drift %q", committed, err, row.drift)
			}
			if after := runtimeUsageRows(t, store); (after != before) != committed {
				t.Fatalf("unexpected telemetry rows after commit=%t: %s", committed, after)
			}
			if got := hookUsageWakeRows(t, store); got != wake {
				t.Fatalf("wake rows changed: %s, want %s", got, wake)
			}
			var receipts, finals int
			if err := store.db.QueryRowContext(ctx, `SELECT
				(SELECT count(*) FROM hook_capture_receipts), (SELECT count(*) FROM recent_responses)`).
				Scan(&receipts, &finals); err != nil || receipts != 0 || finals != 0 {
				t.Fatalf("direct usage wrote receipts=%d or responses=%d (%v)", receipts, finals, err)
			}
		})
	}
}

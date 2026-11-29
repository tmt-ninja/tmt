package storage

import (
	"encoding/json/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func runtimeUsageFixture(t *testing.T) *Storage {
	t.Helper()
	parallelStorageFixture(t)
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	editResumeFixture(t, store, `UPDATE bindings SET runtime_state='running', runtime_pid=13, runtime_start_identity='runtime',
		observed_provider_session_id='fixture-session', launch_owner_pid=12, launch_owner_start_identity='owner' WHERE id=?`, binding.ID)
	editResumeFixture(t, store, `INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id) VALUES (?,'claude','claude','default','fixture-session')`,
		bindingOwnerID)
	return store
}

func runtimeUsageTarget(t *testing.T, store *Storage) core.RuntimeUsageTarget {
	t.Helper()
	target, err := store.ReadRuntimeUsageTarget(t.Context(), bindingOwnerID)
	if err != nil || target == nil || target.Driver != core.DriverClaude || target.Mode != "default" || target.Session != "fixture-session" ||
		target.Binding.Session.LaunchOwner == nil || target.Binding.Session.Runtime == nil || len(target.Fence) != 64 {
		t.Fatalf("runtime usage target = %+v, %v", target, err)
	}
	return *target
}

func runtimeUsageRows(t *testing.T, store *Storage) string {
	t.Helper()
	var result []string
	for _, query := range []string{
		"SELECT from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous,sampled_at_ms,latest,details FROM consumption_buckets ORDER BY from_ms",
		"SELECT from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous,sampled_at_ms,limits,details,credits,service_tier FROM consumption_tier5m ORDER BY from_ms",
		"SELECT driver,session,locator,sampled_at_ms,latest FROM consumption_sources",
	} {
		rows, err := store.db.QueryContext(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		var values [][]any
		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			t.Fatal(err)
		}
		for rows.Next() {
			value := make([]any, len(columns))
			destinations := make([]any, len(value))
			for i := range value {
				destinations[i] = &value[i]
			}
			if err := rows.Scan(destinations...); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			values = append(values, value)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		result = append(result, string(encoded))
	}
	return strings.Join(result, "\n")
}

func TestRuntimeUsageSamplesMatchNativeBucketBytes(t *testing.T) {
	store := runtimeUsageFixture(t)
	const epoch = "33333333-3333-4333-8333-333333333333"
	const newEpoch = "44444444-4444-4444-8444-444444444444"
	reading := func(input, output, cached, sequence, observed uint64, epoch string) *core.ConsumptionReading {
		return &core.ConsumptionReading{
			UsageTokens:      core.UsageTokens{InputTokens: input, OutputTokens: output, CachedInputTokens: cached},
			CacheWriteTokens: new(uint64(0)), Epoch: epoch, Sequence: sequence, ObservedAtMs: observed, Complete: true,
		}
	}
	second := reading(110, 55, 11, 2, 11000, epoch)
	second.DeltaByModel = []core.UsageModel{{ModelID: "opus", CacheWriteTokens: new(uint64(0)),
		UsageTokens: core.UsageTokens{InputTokens: 10, OutputTokens: 5, CachedInputTokens: 1}}}
	second.RateLimits = &core.UsageRateLimits{Provider: "claude", ObservedAtMs: 11000, Windows: []core.UsageRateWindow{
		{WindowMinutes: 300, UsedPercent: 12, ResetsAtMs: 360000},
	}}
	second.Credits = &core.UsageCredits{ObservedAtMs: 11000, Balance: "3.50", HasCredits: true}
	second.ServiceTier = new("priority")
	locator := "project/session.jsonl"
	for _, sample := range []struct {
		at      uint64
		reading *core.ConsumptionReading
	}{
		{6000, reading(100, 50, 10, 1, 6000, epoch)}, {11000, second}, {12000, second}, {13000, nil},
		{16000, reading(114, 57, 12, 3, 16000, epoch)}, {21000, reading(4, 2, 1, 1, 21000, newEpoch)},
	} {
		target := runtimeUsageTarget(t, store)
		ok, err := store.CommitRuntimeUsage(t.Context(), core.RuntimeUsageObservation{
			Expected: target, Reading: sample.reading, ObservedAtMs: sample.at, Locator: &locator,
		})
		if err != nil || !ok {
			t.Fatalf("sample at %d = %t, %v", sample.at, ok, err)
		}
	}
	// Rust Storage::commit_runtime_observation on a private schema-099 root,
	// linked from the lead's main-derived build. It uses the native
	// duplicate_read_is_zero_and_failure_never_bridges_coverage sequence
	// with added model/account columns and an epoch discontinuity.
	if got := runtimeUsageRows(t, store); got != nativeRuntimeUsageRows {
		t.Fatalf("stored rows differ from native:\n%s\nwant:\n%s", got, nativeRuntimeUsageRows)
	}
}

func TestRuntimeUsageRejectsDriftAndRollsBackAllSampleRows(t *testing.T) {
	store := runtimeUsageFixture(t)
	target := runtimeUsageTarget(t, store)
	sample := core.RuntimeUsageObservation{Expected: target, ObservedAtMs: 6000, Locator: new("first.jsonl"),
		NextState: &core.ResumeDriverState{Version: 1, JSON: `{"model":"opus"}`}}
	ok, err := store.CommitRuntimeUsage(t.Context(), sample)
	if err != nil || !ok {
		t.Fatalf("establishing source = %t, %v", ok, err)
	}
	current := runtimeUsageTarget(t, store)
	if current.State == nil || current.State.JSON != sample.NextState.JSON || current.Locator == nil || *current.Locator != *sample.Locator ||
		current.Fence == target.Fence {
		t.Fatalf("new state and locator = %+v", current)
	}
	rows, cursor := runtimeUsageRows(t, store), roomFixtureCursor(t, store)
	sample.ObservedAtMs = 11000
	ok, err = store.CommitRuntimeUsage(t.Context(), sample)
	if err != nil || ok {
		t.Fatalf("stale preference fence = %t, %v", ok, err)
	}
	sample.Expected = current
	sample.Expected.Binding.PaneID = "%99"
	ok, err = store.CommitRuntimeUsage(t.Context(), sample)
	if err != nil || ok || roomFixtureCursor(t, store) != cursor || runtimeUsageRows(t, store) != rows {
		t.Fatalf("drifted binding changed storage: %t, %v", ok, err)
	}

	editResumeFixture(t, store, `CREATE TRIGGER refuse_usage_source BEFORE UPDATE OF sampled_at_ms ON consumption_sources
		BEGIN SELECT RAISE(ABORT,'fixture end-of-sample failure'); END`)
	sample.Expected, sample.NextState, sample.Locator = current, &core.ResumeDriverState{Version: 1, JSON: `{"model":"sonnet"}`}, new("second.jsonl")
	ok, err = store.CommitRuntimeUsage(t.Context(), sample)
	if ok || err == nil || !strings.Contains(err.Error(), "fixture end-of-sample failure") ||
		roomFixtureCursor(t, store) != cursor || runtimeUsageRows(t, store) != rows ||
		!reflect.DeepEqual(runtimeUsageTarget(t, store), current) {
		t.Fatalf("failed sample did not roll back: %t, %v", ok, err)
	}
}

func TestRememberRuntimeUsageSourceDoesNotSample(t *testing.T) {
	store := runtimeUsageFixture(t)
	ctx := t.Context()
	target := runtimeUsageTarget(t, store)
	// The project file has not been created. Native startup admits the locator
	// lexically and leaves all source I/O to the sampler.
	first := "not-created/session.jsonl"
	ok, err := store.RememberRuntimeUsageSource(ctx, target, &first)
	if err != nil || !ok {
		t.Fatalf("remember first source = %t, %v", ok, err)
	}
	target.Locator = &first
	if got := runtimeUsageTarget(t, store); !reflect.DeepEqual(got, target) {
		t.Fatalf("first source changed the expected target: %+v", got)
	}
	if got := runtimeUsageRows(t, store); got != "[]\n[]\n[[\"claude\",\"fixture-session\",\"not-created/session.jsonl\",null,null]]" {
		t.Fatalf("remembering a locator wrote sample data: %s", got)
	}

	sample := core.RuntimeUsageObservation{Expected: target, ObservedAtMs: 6000,
		Reading: &core.ConsumptionReading{
			UsageTokens: core.UsageTokens{InputTokens: 10, OutputTokens: 2},
			Epoch:       "33333333-3333-4333-8333-333333333333", Sequence: 1, ObservedAtMs: 6000, Complete: true,
		},
		NextState: &core.ResumeDriverState{Version: 1, JSON: `{"model":"opus"}`},
	}
	ok, err = store.CommitRuntimeUsage(ctx, sample)
	if err != nil || !ok {
		t.Fatalf("commit sample = %t, %v", ok, err)
	}
	target = runtimeUsageTarget(t, store)
	second := "another-project/session.jsonl"
	before := runtimeUsageRows(t, store)
	ok, err = store.RememberRuntimeUsageSource(ctx, target, &second)
	if err != nil || !ok {
		t.Fatalf("remember replacement source = %t, %v", ok, err)
	}
	want := strings.Replace(before, `"not-created/session.jsonl"`, `"another-project/session.jsonl"`, 1)
	target.Locator = &second
	if got := runtimeUsageTarget(t, store); !reflect.DeepEqual(got, target) || runtimeUsageRows(t, store) != want {
		t.Fatalf("replacing a locator changed sample or provider state: %+v", got)
	}
	ok, err = store.RememberRuntimeUsageSource(ctx, target, nil)
	if err != nil || !ok || runtimeUsageRows(t, store) != want {
		t.Fatalf("same-key nil failed to preserve source: %t, %v", ok, err)
	}

	editResumeFixture(t, store, "UPDATE bindings SET observed_provider_session_id='next-session' WHERE id=?", target.Binding.ID)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET provider_session_id='next-session' WHERE identity_id=?", target.Binding.IdentityID)
	next, err := store.ReadRuntimeUsageTarget(ctx, target.Binding.IdentityID)
	if err != nil || next == nil || next.Session != "next-session" || next.Locator != nil {
		t.Fatalf("next target = %+v, %v", next, err)
	}
	ok, err = store.RememberRuntimeUsageSource(ctx, *next, nil)
	want = strings.Replace(want, `["claude","fixture-session","another-project/session.jsonl",`, `["claude","next-session",null,`, 1)
	after, readErr := store.ReadRuntimeUsageTarget(ctx, target.Binding.IdentityID)
	if err != nil || !ok || readErr != nil || !reflect.DeepEqual(after, next) || runtimeUsageRows(t, store) != want {
		t.Fatalf("next-key nil did not replace only source coordinates: %t, %v, %+v, %v", ok, err, after, readErr)
	}
}

func TestRememberRuntimeUsageSourceRefusesDriftWithoutWriting(t *testing.T) {
	store := runtimeUsageFixture(t)
	ctx := t.Context()
	target := runtimeUsageTarget(t, store)
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET driver_state=?,driver_state_version=1 WHERE identity_id=?",
		`{"model":"opus"}`, target.Binding.IdentityID)
	drifted := runtimeUsageTarget(t, store)
	drifted.Binding.PaneID = "%99"
	rows := runtimeUsageRows(t, store)
	var cursor uint64
	if err := store.db.QueryRowContext(ctx, "SELECT value FROM usage_cursor WHERE id=1").Scan(&cursor); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []core.RuntimeUsageTarget{target, drifted} {
		ok, err := store.RememberRuntimeUsageSource(ctx, expected, new("project/session.jsonl"))
		if err != nil || ok {
			t.Fatalf("drifted target = %t, %v", ok, err)
		}
	}
	var after uint64
	if err := store.db.QueryRowContext(ctx, "SELECT value FROM usage_cursor WHERE id=1").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != cursor || runtimeUsageRows(t, store) != rows {
		t.Fatal("refused locator changed source rows, sample data or usage cursor")
	}
}

const nativeRuntimeUsageRows = `[[5000,0,0,0,4000,1,1,0,6000,"{\"driver\":\"claude\",\"session\":\"fixture-session\",\"consumption\":{\"inputTokens\":100,\"outputTokens\":50,\"cachedInputTokens\":10,\"cacheWriteTokens\":0,\"epoch\":\"33333333-3333-4333-8333-333333333333\",\"sequence\":1,\"observedAtMs\":6000,\"complete\":true,\"gap\":false}}","{}"],[10000,10,5,1,2000,0,1,0,13000,null,"{\"cacheWriteTokens\":0,\"byModel\":[{\"modelId\":\"opus\",\"inputTokens\":10,\"outputTokens\":5,\"cachedInputTokens\":1,\"cacheWriteTokens\":0}],\"byDriver\":[{\"driver\":\"claude\",\"inputTokens\":10,\"outputTokens\":5,\"cachedInputTokens\":1}]}"],[15000,0,0,0,0,1,1,0,16000,"{\"driver\":\"claude\",\"session\":\"fixture-session\",\"consumption\":{\"inputTokens\":114,\"outputTokens\":57,\"cachedInputTokens\":12,\"cacheWriteTokens\":0,\"epoch\":\"33333333-3333-4333-8333-333333333333\",\"sequence\":3,\"observedAtMs\":16000,\"complete\":true,\"gap\":false}}","{}"],[20000,0,0,0,0,1,1,1,21000,"{\"driver\":\"claude\",\"session\":\"fixture-session\",\"consumption\":{\"inputTokens\":4,\"outputTokens\":2,\"cachedInputTokens\":1,\"cacheWriteTokens\":0,\"epoch\":\"44444444-4444-4444-8444-444444444444\",\"sequence\":1,\"observedAtMs\":21000,\"complete\":true,\"gap\":false}}","{}"]]
[[0,10,5,1,6000,0,1,1,21000,"{\"provider\":\"claude\",\"observedAtMs\":11000,\"windows\":[{\"windowMinutes\":300,\"usedPercent\":12.0,\"resetsAtMs\":360000}]}","{\"cacheWriteTokens\":0,\"byModel\":[{\"modelId\":\"opus\",\"inputTokens\":10,\"outputTokens\":5,\"cachedInputTokens\":1,\"cacheWriteTokens\":0}],\"byDriver\":[{\"driver\":\"claude\",\"inputTokens\":10,\"outputTokens\":5,\"cachedInputTokens\":1}]}","{\"observedAtMs\":11000,\"balance\":\"3.50\",\"hasCredits\":true,\"unlimited\":false}","priority"]]
[["claude","fixture-session","project/session.jsonl",21000,"{\"driver\":\"claude\",\"session\":\"fixture-session\",\"consumption\":{\"inputTokens\":4,\"outputTokens\":2,\"cachedInputTokens\":1,\"cacheWriteTokens\":0,\"epoch\":\"44444444-4444-4444-8444-444444444444\",\"sequence\":1,\"observedAtMs\":21000,\"complete\":true,\"gap\":false}}"]]`

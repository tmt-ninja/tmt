package storage

import (
	"encoding/json/v2"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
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

// Native prune_tests.rs covers rollup entry and expiry for a retired identity.
func TestRuntimeUsagePrunesAtRollupEntryAndRollsBackWithTheSample(t *testing.T) {
	store := runtimeUsageFixture(t)
	const retired core.IdentityID = "8ca0e78a-2049-48c5-b556-40e64ec2991d"
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{
			ID: retired, Name: "Retired", CanonicalName: "retired", Lifetime: core.LifetimeSaved,
		}, 1000)
	})
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=2000 WHERE id=?", retired)
	sample := func(at uint64, locator string) (bool, error) {
		return store.CommitRuntimeUsage(t.Context(), core.RuntimeUsageObservation{
			Expected: runtimeUsageTarget(t, store), ObservedAtMs: at, Locator: &locator,
		})
	}
	const slot = usageRollupRetention + 270*usageRollupWidth
	const at = slot + 7000 // The two tiers align this observation independently.
	if ok, err := sample(slot-10000, "first.jsonl"); !ok || err != nil {
		t.Fatalf("initial sample = %t, %v", ok, err)
	}
	tiers := []struct {
		table  string
		width  uint64
		cutoff uint64
	}{
		{"consumption_buckets", usageFineWidth, slot + usageFineWidth - usageFineRetention},
		{"consumption_tier5m", usageRollupWidth, slot - usageRollupRetention},
	}
	for _, tier := range tiers {
		for _, self := range []bool{true, false} {
			editResumeFixture(t, store, `WITH RECURSIVE fixture(n) AS (
				SELECT 1 UNION ALL SELECT n+1 FROM fixture WHERE n<260
			) INSERT INTO `+tier.table+`(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous)
				SELECT CASE WHEN ?1 THEN ?2 WHEN n%2=0 THEN ?3 ELSE ?4 END,
				?5-(261-n)*?6,n,0,0,0,1,0,0 FROM fixture`,
				self, bindingOwnerID, bindingOtherID, retired, tier.cutoff, tier.width)
		}
		for _, id := range []core.IdentityID{bindingOwnerID, bindingOtherID, retired} {
			editResumeFixture(t, store, "INSERT INTO "+tier.table+`
				(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous)
				VALUES (?1,?2,900,0,0,0,1,0,0),(?1,?3,901,0,0,0,1,0,0)`, id, tier.cutoff, tier.cutoff+tier.width)
		}
	}
	if ok, err := sample(slot-5000, "same-rollup.jsonl"); !ok || err != nil {
		t.Fatalf("same-slot sample = %t, %v", ok, err)
	}
	for _, tier := range tiers {
		var count int
		if err := store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+tier.table+" WHERE from_ms<?",
			tier.cutoff).Scan(&count); err != nil || count != 520 {
			t.Fatalf("%s pruned inside the same rollup: %d, %v", tier.table, count, err)
		}
	}
	usageCursor := func() (value uint64) {
		t.Helper()
		if err := store.db.QueryRowContext(t.Context(), "SELECT value FROM usage_cursor WHERE id=1").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before, target, cursor := runtimeUsageRows(t, store), runtimeUsageTarget(t, store), usageCursor()
	// Fail in the last statement, after the preceding deletes and sample writes.
	editResumeFixture(t, store, `CREATE TRIGGER refuse_usage_prune BEFORE DELETE ON consumption_tier5m
		WHEN OLD.identity_id<>'`+string(bindingOwnerID)+`'
		BEGIN SELECT RAISE(ABORT,'fixture final prune failure'); END`)
	if ok, err := sample(at, "rolled-back.jsonl"); ok || err == nil || !strings.Contains(err.Error(), "fixture final prune failure") {
		t.Fatalf("triggered prune = %t, %v", ok, err)
	}
	if runtimeUsageRows(t, store) != before || usageCursor() != cursor || !reflect.DeepEqual(runtimeUsageTarget(t, store), target) {
		t.Fatal("prune failure did not roll back both tiers, source and cursor")
	}
	editResumeFixture(t, store, "DROP TRIGGER refuse_usage_prune")

	if ok, err := sample(at, "committed.jsonl"); !ok || err != nil {
		t.Fatalf("new-slot sample = %t, %v", ok, err)
	}
	for _, tier := range tiers {
		var expiredCount int
		var expired string
		query := "SELECT count(*),COALESCE(group_concat(input_tokens,','),'') FROM " +
			"(SELECT input_tokens FROM " + tier.table + " WHERE identity_id<>? AND from_ms<? ORDER BY from_ms)"
		if err := store.db.QueryRowContext(t.Context(), query, bindingOwnerID, tier.cutoff).Scan(&expiredCount, &expired); err != nil ||
			expiredCount != 4 || expired != "257,258,259,260" {
			t.Fatalf("%s retained other expired rows = %d/%q, %v", tier.table, expiredCount, expired, err)
		}
		if err := store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+tier.table+
			" WHERE identity_id=? AND from_ms<?", bindingOwnerID, tier.cutoff).Scan(&expiredCount); err != nil || expiredCount != 0 {
			t.Fatalf("%s retained owner expired rows = %d, %v", tier.table, expiredCount, err)
		}
		for _, id := range []core.IdentityID{bindingOwnerID, bindingOtherID, retired} {
			for _, boundary := range []struct {
				from uint64
				want int
			}{
				{tier.cutoff, 900}, {tier.cutoff + tier.width, 901},
			} {
				var tokens int
				if err := store.db.QueryRowContext(t.Context(), "SELECT input_tokens FROM "+tier.table+
					" WHERE identity_id=? AND from_ms=?", id, boundary.from).Scan(&tokens); err != nil || tokens != boundary.want {
					t.Fatalf("%s boundary row %s/%d = %d, %v", tier.table, id, boundary.from, tokens, err)
				}
			}
		}
	}
}

// Mirrors the native consumption_history/tests.rs::family storage round trip.
func TestRuntimeUsageFamilyCommitsNativeRowsAndRollsBackWithSample(t *testing.T) {
	store := runtimeUsageFixture(t)
	other := publishBindingFixture(t, store, reservationFixture(bindingID2, bindingOtherID, "%2"))
	editResumeFixture(t, store, `INSERT INTO consumption_sources(identity_id,binding_id,driver,session)
		VALUES (?,?,'codex','other-session')`, bindingOtherID, other.ID)
	editResumeFixture(t, store, `UPDATE identity_session_preferences
		SET preferred_harness='codex',remembered_harness='codex',runtime_mode='embedded' WHERE identity_id=?`, bindingOwnerID)

	target := func() core.RuntimeUsageTarget {
		t.Helper()
		got, err := store.ReadRuntimeUsageTarget(t.Context(), bindingOwnerID)
		if err != nil || got == nil || got.Family == nil || !reflect.DeepEqual(got.Family.OtherSessions, []string{"other-session"}) {
			t.Fatalf("Codex family target = %+v, %v", got, err)
		}
		return *got
	}
	observe := func(at uint64, expected core.RuntimeUsageTarget, family *core.UsageFamilyWrite) (bool, error) {
		return store.CommitRuntimeUsage(t.Context(), core.RuntimeUsageObservation{
			Expected: expected, ObservedAtMs: at, Family: family,
		})
	}
	member := func(suffix string) core.UsageFamilyMember {
		child := "00000000-0000-4000-8000-0000000000" + suffix
		return core.UsageFamilyMember{
			File:  "2026/10/19/rollout-2026-10-19T09-10-" + suffix + "-" + child + ".jsonl",
			Child: child, Parent: "00000000-0000-4000-8000-0000000000ff",
			Base: core.UsageCounts{Input: 1}, TouchedMs: 7000,
			State: core.UsageCounterState{
				Value: core.ConsumptionReading{
					UsageTokens:  core.UsageTokens{InputTokens: 100, OutputTokens: 1},
					DeltaByModel: []core.UsageModel{{ModelID: "gpt-5", UsageTokens: core.UsageTokens{InputTokens: 2, OutputTokens: 1}}},
					RateLimits: &core.UsageRateLimits{Provider: "codex", ObservedAtMs: 7000, Windows: []core.UsageRateWindow{
						{WindowMinutes: 300, UsedPercent: 12, ResetsAtMs: 360000, ObservedAtMs: new(uint64(7000))},
					}},
					Epoch: "33333333-3333-4333-8333-333333333333", Sequence: 2, ObservedAtMs: 7000, Complete: true,
				},
				Cursor: &core.UsageSourceCursor{Device: 1, Inode: 2, Offset: 900},
			},
		}
	}
	first, second := member("01"), member("02")
	header := core.UsageFamilyHeader{Session: "fixture-session", Scan: new("2026-10-19T09-10-00"),
		Edge: []string{first.File}, Closed: core.UsageCounts{Input: 5, Output: 1}}
	write := &core.UsageFamilyWrite{Header: &header, Upserts: []core.UsageFamilyMember{second, first}}
	initial := target()
	if initial.Family.Stored != nil || initial.Family.Corrupt {
		t.Fatal("missing family was not empty")
	}
	if ok, err := observe(7000, initial, write); err != nil || !ok {
		t.Fatalf("family sample = %t, %v", ok, err)
	}
	var edge, closed, base, state string
	if err := store.db.QueryRowContext(t.Context(), "SELECT edge,closed FROM consumption_family WHERE identity_id=?", bindingOwnerID).
		Scan(&edge, &closed); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(t.Context(), "SELECT base,state FROM consumption_family_files WHERE identity_id=? AND file=?", bindingOwnerID, first.File).
		Scan(&base, &state); err != nil {
		t.Fatal(err)
	}
	if edge != `["`+first.File+`"]` || closed != `{"input":5,"output":1,"cached":0}` ||
		base != `{"input":1,"output":0,"cached":0}` || state != nativeUsageFamilyCounter {
		t.Fatalf("stored native bytes differ: %s %s %s\n%s\nwant counter:\n%s", edge, closed, base, state, nativeUsageFamilyCounter)
	}
	held := target()
	family := held.Family.Stored
	if family == nil || !reflect.DeepEqual(family.Header, header) || len(family.Members) != 2 ||
		family.Members[0].File != first.File || family.Members[1].File != second.File {
		t.Fatalf("ordered family = %+v", family)
	}
	cursor := func() (value uint64) {
		t.Helper()
		if err := store.db.QueryRowContext(t.Context(), "SELECT value FROM usage_cursor WHERE id=1").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before, sampled := cursor(), runtimeUsageRows(t, store)
	for _, replay := range []*core.UsageFamilyWrite{nil, write} {
		if ok, err := observe(7000, held, replay); err != nil || !ok || cursor() != before {
			t.Fatalf("identical or nil family update changed the cursor: %t, %v", ok, err)
		}
	}
	stale := held
	stale.Fence = "stale"
	if ok, err := observe(10000, stale, &core.UsageFamilyWrite{Reset: true}); err != nil || ok || cursor() != before {
		t.Fatalf("stale fence admitted a reset: %t, %v", ok, err)
	}
	refusals := []core.UsageFamilyMember{first, first, first, first}
	refusals[0].File = "../escape.jsonl"
	refusals[1].Child = second.Child
	refusals[2].Parent = "invalid"
	refusals[3].Base.Input = 101
	for _, bad := range refusals {
		if ok, err := observe(10000, held, &core.UsageFamilyWrite{Upserts: []core.UsageFamilyMember{bad}}); ok || !errors.Is(err, errUsageFamily) {
			t.Fatalf("malformed member was accepted: %t, %v", ok, err)
		}
	}
	editResumeFixture(t, store, `CREATE TRIGGER refuse_family_member BEFORE INSERT ON consumption_family_files
		WHEN NEW.file LIKE '%02.jsonl' BEGIN SELECT RAISE(ABORT,'fixture member failure'); END`)
	if ok, err := observe(10000, held, &core.UsageFamilyWrite{
		Reset: true, Header: &header, Upserts: []core.UsageFamilyMember{first, second},
	}); ok || err == nil || !strings.Contains(err.Error(), "fixture member failure") {
		t.Fatalf("failed member statement = %t, %v", ok, err)
	}
	if cursor() != before || runtimeUsageRows(t, store) != sampled || !reflect.DeepEqual(target(), held) {
		t.Fatal("failed family write did not roll back the sample and family together")
	}
	editResumeFixture(t, store, "DROP TRIGGER refuse_family_member")

	// A native state can lack a cursor. An exact member delete and update
	// preserve the header and leave only the requested member.
	first.State.Cursor = nil
	if ok, err := observe(10000, held, &core.UsageFamilyWrite{
		Deletes: []string{second.File}, Upserts: []core.UsageFamilyMember{first},
	}); err != nil || !ok {
		t.Fatalf("member update = %t, %v", ok, err)
	}
	one := target()
	if one.Family.Stored == nil || len(one.Family.Stored.Members) != 1 ||
		one.Family.Stored.Members[0].File != first.File || one.Family.Stored.Members[0].State.Cursor != nil ||
		!reflect.DeepEqual(one.Family.Stored.Header, header) {
		t.Fatalf("member update did not retain the exact header and row: %+v", one.Family)
	}

	if ok, err := observe(10000, one, &core.UsageFamilyWrite{Upserts: []core.UsageFamilyMember{second}}); err != nil || !ok {
		t.Fatalf("restore second member = %t, %v", ok, err)
	}
	editResumeFixture(t, store, `UPDATE consumption_family_files SET state='{"value":1}' WHERE identity_id=? AND file=?`,
		bindingOwnerID, second.File)
	broken := target()
	if !broken.Family.Corrupt || broken.Family.Stored != nil {
		t.Fatalf("corrupt family returned a partial snapshot: %+v", broken.Family)
	}
	replacement := header
	replacement.Scan = nil
	replacement.Edge = nil
	if ok, err := observe(11000, broken, &core.UsageFamilyWrite{
		Reset: true, Header: &replacement, Upserts: []core.UsageFamilyMember{second},
	}); err != nil || !ok {
		t.Fatalf("corrupt family replacement = %t, %v", ok, err)
	}
	replaced := target().Family
	if replaced.Corrupt || replaced.Stored == nil || len(replaced.Stored.Header.Edge) != 0 ||
		len(replaced.Stored.Members) != 1 || replaced.Stored.Members[0].File != second.File {
		t.Fatalf("replacement family = %+v", replaced)
	}
	editResumeFixture(t, store, "DELETE FROM consumption_sources WHERE identity_id=?", bindingOwnerID)
	if absent := target().Family; absent.Stored != nil || absent.Corrupt {
		t.Fatalf("source cascade left a family: %+v", absent)
	}
}

// Native State::document and serde_json from the main-derived adapter, with
// the consumption_history family-test counters and compact metadata.
const nativeUsageFamilyCounter = `{"value":{"inputTokens":100,"outputTokens":1,"cachedInputTokens":0,"deltaByModel":[["gpt-5",2,1,0,null]],"rateLimits":{"provider":"codex","observedAtMs":7000,"windows":[{"windowMinutes":300,"usedPercent":12.0,"resetsAtMs":360000}]},"epoch":"33333333-3333-4333-8333-333333333333","sequence":2,"observedAtMs":7000,"complete":true,"gap":false},"cursor":{"dev":1,"ino":2,"offset":900}}`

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

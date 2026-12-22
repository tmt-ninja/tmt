package storage

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestConsumptionHistoryKeepsClosedSeedAndSourceEvidence(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	const seed = `{"driver":"pi","session":"historical-session","consumption":{"inputTokens":120,"outputTokens":30,"cachedInputTokens":50,"cacheWriteTokens":0,"epoch":"1f2f8c9c-ecc4-46e5-9230-e08a7bf54f61","sequence":8,"observedAtMs":4198000,"complete":true,"gap":false}}`
	const details = `{"cacheWriteTokens":0,"byModel":[{"modelId":"past/model","inputTokens":10,"outputTokens":2,"cachedInputTokens":4,"cacheWriteTokens":0}],"byDriver":[{"driver":"agy","inputTokens":10,"outputTokens":2,"cachedInputTokens":4}]}`
	_, err := store.db.ExecContext(ctx, `INSERT INTO consumption_buckets
		(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous,sampled_at_ms,latest,details)
		VALUES (?1,4195000,10,2,4,5000,1,0,1,4198000,?2,?3),
		(?1,4200000,99,2,4,5000,1,0,0,4203000,?2,NULL)`, bindingOwnerID, seed, details)
	if err != nil {
		t.Fatal(err)
	}
	const earlier = `{"observedAtMs":3800000,"windows":[{"windowMinutes":300,"usedPercent":20,"resetsAtMs":5000000}]}`
	const later = `{"provider":"agy","observedAtMs":4100000,"windows":[{"windowMinutes":300,"usedPercent":25,"resetsAtMs":5200000}]}`
	_, err = store.db.ExecContext(ctx, `INSERT INTO consumption_tier5m
		(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous,sampled_at_ms,limits,details,credits,service_tier)
		VALUES (?1,3600000,10,2,4,300000,1,0,0,3800000,?2,?4,
		'{"observedAtMs":3800000,"balance":"42.00","hasCredits":true,"unlimited":false}','default'),
		(?1,3900000,10,2,4,1000,0,1,1,4100000,?3,?4,NULL,'priority')`, bindingOwnerID, earlier, later, details)
	if err != nil {
		t.Fatal(err)
	}
	cut := uint64(4200000)
	query := core.ConsumptionHistoryQuery{IdentityIDs: []core.IdentityID{bindingOtherID, "missing", bindingOwnerID, bindingOtherID},
		WindowsMs: []uint64{10000, 4200000}, MaxBuckets: 1, NowMs: 4209999, ThroughMs: &cut}
	page, err := store.ConsumptionHistory(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	if page.AsOfMs != query.NowMs || page.ThroughMs != cut || page.ResolutionMs != 5000 || page.RetainedFromMs != 0 ||
		len(page.Identities) != 4 || page.Identities[0].ID != bindingOtherID || page.Identities[1].Found ||
		page.Identities[3].ID != bindingOtherID || page.Identities[0].Cause == nil || *page.Identities[0].Cause != core.ConsumptionNoBinding {
		t.Fatalf("page bounds and identity order = %+v", page)
	}
	h := page.Identities[2]
	if !h.Found || !h.Reporting || h.Cause != nil || h.AvailableFromMs == nil || *h.AvailableFromMs != 4198000 ||
		h.LastSampleAtMs == nil || *h.LastSampleAtMs != 4198000 || h.Latest == nil || h.Latest.Driver != core.DriverName("pi") ||
		h.Latest.Session != "historical-session" || h.Latest.Consumption.Sequence != 8 || h.Latest.Consumption.ObservedAtMs != 4198000 ||
		h.Latest.Consumption.CacheWriteTokens == nil || *h.Latest.Consumption.CacheWriteTokens != 0 {
		t.Fatalf("closed seed = %+v", h)
	}
	if len(h.Windows) != 2 || h.Windows[0].WindowMs != 10000 || h.Windows[1].WindowMs != 4200000 {
		t.Fatalf("window order = %+v", h.Windows)
	}
	fine := h.Windows[0].Buckets[0]
	if fine.InputTokens != 10 || fine.CoveredMs != 5000 || fine.Complete || !fine.Gap || !fine.Discontinuous ||
		fine.CacheWriteTokens == nil || *fine.CacheWriteTokens != 0 || len(fine.ByDriver) != 1 || fine.ByDriver[0].Driver != core.DriverName("agy") {
		t.Fatalf("fine bucket = %+v", fine)
	}
	rollup := h.Windows[1]
	merged := rollup.Buckets[0]
	if rollup.AvailableFromMs == nil || *rollup.AvailableFromMs != 3600000 || rollup.ResolutionMs == nil || *rollup.ResolutionMs != 300000 ||
		rollup.RetainedFromMs == nil || *rollup.RetainedFromMs != 3600000 || merged.InputTokens != 20 || merged.CoveredMs != 301000 ||
		merged.Complete || !merged.Gap || !merged.Discontinuous || len(merged.ByModel) != 1 || merged.ByModel[0].InputTokens != 20 ||
		merged.ByModel[0].CacheWriteTokens == nil || *merged.ByModel[0].CacheWriteTokens != 0 ||
		merged.RateLimits == nil || merged.RateLimits.Provider != "agy" || merged.Credits == nil || merged.Credits.Balance != "42.00" ||
		merged.ServiceTier == nil || *merged.ServiceTier != "priority" {
		t.Fatalf("rollup = %+v", rollup)
	}
	// Legacy limits without a provider field keep their Codex provenance.
	query.WindowsMs = []uint64{4200000}
	query.MaxBuckets = 14
	page, err = store.ConsumptionHistory(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	legacy := page.Identities[2].Windows[0].Buckets[12].RateLimits
	if legacy == nil || legacy.Provider != "codex" {
		t.Fatalf("legacy limits: %+v", legacy)
	}
	invalidCut := cut + 1
	query.ThroughMs = &invalidCut
	if _, err := store.ConsumptionHistory(ctx, query); !errors.Is(err, errUsageQuery) {
		t.Fatalf("unaligned pin = %v", err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE consumption_tier5m SET credits='{\"balance\":\"bad\"}'"); err != nil {
		t.Fatal(err)
	}
	query.ThroughMs = &cut
	if _, err := store.ConsumptionHistory(ctx, query); !errors.Is(err, errUsageEvidence) {
		t.Fatalf("corrupted credits = %v", err)
	}
}

func TestRetiredUsageAndWakeTurnPages(t *testing.T) {
	parallelStorageFixture(t)
	store, svc, _ := seedRequestService(t)
	ctx := t.Context()
	request := inboxRequest("req_1f2f8c9c-ecc4-46e5-9230-e08a7bf54f61")
	if _, err := svc.Enqueue(ctx, request); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO request_turns (request_id,started_ms,ended_ms) VALUES (?,11000,13000)", []any{request.RequestID}},
		{`INSERT INTO wake_turns(identity_id,started_ms,ended_ms,input_tokens,output_tokens,cached_input_tokens,models,measured)
		VALUES ('receiver',11000,13000,10,2,3,'[{"modelId":"historical","inputTokens":10,"outputTokens":2,"cachedInputTokens":3,"cacheWriteTokens":0}]',0),
		('other',12000,14000,NULL,NULL,NULL,NULL,0)`, nil},
		{"UPDATE identities SET retired_at_ms=15000 WHERE id IN ('receiver','other')", nil},
		{`INSERT INTO consumption_tier5m(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous)
		VALUES ('receiver',300000,0,0,0,0,0,1,0),('other',600000,0,0,0,0,0,1,0)`, nil},
	}
	for _, step := range steps {
		if _, err := store.db.ExecContext(ctx, step.sql, step.args...); err != nil {
			t.Fatal(err)
		}
	}
	q := core.RetiredRollupQuery{FromMs: 400000, NowMs: 1200000, Limit: 1}
	retired, err := store.RetiredWithRollup(ctx, q)
	if err != nil || !retired.More || !reflect.DeepEqual(retired.IdentityIDs, []core.IdentityID{"other"}) {
		t.Fatalf("retired page = %+v, %v", retired, err)
	}
	q.FromMs = 600000
	retired, err = store.RetiredWithRollup(ctx, q)
	if err != nil || retired.More || !reflect.DeepEqual(retired.IdentityIDs, []core.IdentityID{"other"}) {
		t.Fatalf("strict bucket-end bound = %+v, %v", retired, err)
	}
	history := core.ConsumptionHistoryQuery{IdentityIDs: []core.IdentityID{"receiver"}, NowMs: q.NowMs, MaxBuckets: 1}
	page, err := store.ConsumptionHistory(ctx, history)
	if err != nil || page.Identities[0].Found {
		t.Fatalf("retired hidden = %+v, %v", page, err)
	}
	history.IncludeRetired = true
	page, err = store.ConsumptionHistory(ctx, history)
	if err != nil || !page.Identities[0].Found || !page.Identities[0].Retired {
		t.Fatalf("retired requested = %+v, %v", page, err)
	}

	wq := core.WakeTurnQuery{FromMs: 13000, ThroughMs: 14000, Limit: 1}
	wake, err := store.WakeTurns(ctx, wq)
	if err != nil || !wake.More || len(wake.Turns) != 1 {
		t.Fatalf("wake page = %+v, %v", wake, err)
	}
	turn := wake.Turns[0]
	if turn.IdentityID != "receiver" || turn.StartedAtMs != 11000 || turn.EndedAtMs != 13000 || turn.Measured ||
		turn.Tokens == nil || turn.Tokens.InputTokens != 10 || !reflect.DeepEqual(turn.RequestIDs, []core.RequestID{request.RequestID}) ||
		len(turn.ByModel) != 1 || turn.ByModel[0].CacheWriteTokens == nil || *turn.ByModel[0].CacheWriteTokens != 0 {
		t.Fatalf("unmeasured turn still carries evidence = %+v", turn)
	}
	wq.IdentityIDs = []core.IdentityID{"other"}
	wake, err = store.WakeTurns(ctx, wq)
	if err != nil || wake.More || len(wake.Turns) != 1 || wake.Turns[0].IdentityID != "other" ||
		wake.Turns[0].Tokens != nil || wake.Turns[0].ByModel != nil {
		t.Fatalf("filtered turn with absent tokens = %+v, %v", wake, err)
	}
}

func TestUnmeasuredWakeTurnKeepsPartialUsageAndFencesNewerTurns(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	const baseline = `{"inputTokens":80,"outputTokens":5,"cachedInputTokens":5,"coveredMs":500,"readAtMs":9000,"models":[{"modelId":"first","inputTokens":80,"outputTokens":5,"cachedInputTokens":5,"cacheWriteTokens":30}]}`
	editResumeFixture(t, store, `INSERT INTO wake_turns(identity_id,started_ms,baseline)
		VALUES (?1,10001,?2),(?1,15000,?2),(?3,10001,?2)`, bindingOwnerID, baseline, bindingOtherID)
	editResumeFixture(t, store, `INSERT INTO consumption_buckets
		(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous,details)
		VALUES (?1,5000,120,18,10,1000,0,1,0,'{"byModel":[{"modelId":"first","inputTokens":100,"outputTokens":10,"cachedInputTokens":8,"cacheWriteTokens":40}]}'),
		       (?1,10000,60,20,10,500,0,1,0,'{"byModel":[{"modelId":"first","inputTokens":40,"outputTokens":12,"cachedInputTokens":8},{"modelId":"second","inputTokens":20,"outputTokens":8,"cachedInputTokens":2,"cacheWriteTokens":0}]}'),
		       (?1,15000,800,600,300,5000,1,0,0,NULL),
		       (?2,5000,100,200,10,500,0,1,0,NULL)`, bindingOwnerID, bindingOtherID)
	closeTurn := func(id core.IdentityID, at uint64) {
		t.Helper()
		if err := store.transact(ctx, false, func(r records) error {
			return closeWakeTurn(r, id, at, nil)
		}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []core.WakeTurn {
		t.Helper()
		page, err := store.WakeTurns(ctx, core.WakeTurnQuery{FromMs: 0, ThroughMs: 30000, Limit: 5})
		if err != nil {
			t.Fatal(err)
		}
		return page.Turns
	}
	closeTurn(bindingOwnerID, 10000)
	if got := read(); len(got) != 0 {
		t.Fatalf("older Stop closed a newer turn: %+v", got)
	}
	closeTurn(bindingOwnerID, 14999)
	got := read()
	if len(got) != 1 || got[0].IdentityID != bindingOwnerID || got[0].StartedAtMs != 10001 ||
		got[0].EndedAtMs != 14999 || got[0].Measured || got[0].Tokens == nil ||
		*got[0].Tokens != (core.UsageTokens{InputTokens: 100, OutputTokens: 33, CachedInputTokens: 15}) {
		t.Fatalf("partial wake turn = %+v", got)
	}
	models := got[0].ByModel
	if len(models) != 2 || models[0].ModelID != "first" || models[0].InputTokens != 60 || models[0].OutputTokens != 17 ||
		models[0].CachedInputTokens != 11 || models[0].CacheWriteTokens != nil ||
		models[1].ModelID != "second" || models[1].CacheWriteTokens == nil || *models[1].CacheWriteTokens != 0 {
		t.Fatalf("partial model evidence = %+v", models)
	}
	closeTurn(bindingOwnerID, 14999)
	if again := read(); !reflect.DeepEqual(got, again) {
		t.Fatalf("repeated Stop rewrote the turn: %+v", again)
	}
	// A rewritten start bucket can no longer account for the baseline.
	editResumeFixture(t, store, "UPDATE consumption_buckets SET covered_ms=0 WHERE identity_id=?", bindingOtherID)
	closeTurn(bindingOtherID, 15001)
	got = read()
	if len(got) != 2 || got[1].IdentityID != bindingOtherID || got[1].Measured ||
		got[1].Tokens != nil || got[1].ByModel != nil {
		t.Fatalf("inconsistent wake usage was reported as evidence: %+v", got)
	}
	var stillOpen int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM wake_turns WHERE identity_id=? AND ended_ms IS NULL", bindingOwnerID).
		Scan(&stillOpen); err != nil || stillOpen != 1 {
		t.Fatalf("newer wake turn open count = %d, %v", stillOpen, err)
	}
}

func TestWakeModelsSubtractNativeOptionalCacheWriteEvidence(t *testing.T) {
	count := func(number uint64) *uint64 { return &number }
	model := func(id string, input uint64, cachedWrites *uint64) core.UsageModel {
		return core.UsageModel{ModelID: id, UsageTokens: core.UsageTokens{InputTokens: input, OutputTokens: 10}, CacheWriteTokens: cachedWrites}
	}
	for _, sample := range []struct {
		name               string
		total, start, want *uint64
	}{
		{"both reported", count(300), count(100), count(200)},
		{"zero is evidence", count(100), count(100), count(0)},
		{"total unknown", nil, count(100), nil},
		{"start unknown", count(300), nil, nil},
		{"both unknown", nil, nil, nil},
		{"underflow", count(50), count(100), nil},
	} {
		t.Run(sample.name, func(t *testing.T) {
			got := subtractWakeModels(
				[]core.UsageModel{model("claude", 1000, sample.total), model("other", 50, count(7))},
				[]core.UsageModel{model("claude", 400, sample.start)},
			)
			if len(got) != 2 || got[0].InputTokens != 600 || got[0].OutputTokens != 0 ||
				!reflect.DeepEqual(got[0].CacheWriteTokens, sample.want) ||
				got[1].CacheWriteTokens == nil || *got[1].CacheWriteTokens != 7 {
				t.Fatalf("model delta = %+v", got)
			}
		})
	}
	if got := subtractWakeModels([]core.UsageModel{model("other", 50, nil)}, []core.UsageModel{model("claude", 10, nil)}); got != nil {
		t.Fatalf("missing baseline model was attributed to another model: %+v", got)
	}
}

func TestCloseWakeTurnPrunesOldestClosedRows(t *testing.T) {
	store := bindingFixture(t)
	const stopMs uint64 = 30*24*60*60*1000 + 258
	editResumeFixture(t, store, `WITH RECURSIVE history(ms) AS (
		SELECT 259 UNION ALL SELECT ms-1 FROM history WHERE ms>1
	)
	INSERT INTO wake_turns(identity_id,started_ms,ended_ms)
	SELECT CASE WHEN ms%2=0 THEN ?1 ELSE ?2 END,ms,ms FROM history`, bindingOwnerID, bindingOtherID)
	editResumeFixture(t, store, `INSERT INTO wake_turns(identity_id,started_ms)
		VALUES (?1,300),(?1,?3-2),(?1,?3-1),(?2,?3+1)`, bindingOwnerID, bindingOtherID, stopMs)

	closeTurn := func(id core.IdentityID, at uint64) {
		t.Helper()
		if err := store.transact(t.Context(), false, func(r records) error {
			return closeWakeTurn(r, id, at, nil)
		}); err != nil {
			t.Fatal(err)
		}
	}
	assertHistory := func(first, count, open int) {
		t.Helper()
		var gotFirst, gotCount, gotOpen int
		err := store.db.QueryRowContext(t.Context(), `SELECT min(ended_ms),count(*) FROM wake_turns WHERE ended_ms<=259`).Scan(&gotFirst, &gotCount)
		if err != nil || gotFirst != first || gotCount != count {
			t.Fatalf("historical turns = min %d, count %d, err %v, want min %d, count %d", gotFirst, gotCount, err, first, count)
		}
		err = store.db.QueryRowContext(t.Context(), `SELECT count(*) FROM wake_turns WHERE ended_ms IS NULL`).Scan(&gotOpen)
		if err != nil || gotOpen != open {
			t.Fatalf("open turns = %d, %v, want %d", gotOpen, err, open)
		}
	}

	closeTurn(bindingOwnerID, 300) // An end before the retention window saturates the cutoff at zero.
	assertHistory(1, 259, 3)
	closeTurn(bindingOtherID, stopMs) // Its only open turn started later.
	assertHistory(1, 259, 3)
	closeTurn(bindingOwnerID, stopMs)
	if flavor.NativeCompatible && !flavor.Trial {
		assertHistory(257, 3, 2)
		closeTurn(bindingOwnerID, stopMs)
		assertHistory(258, 2, 1)
	} else {
		assertHistory(1, 259, 2)
		closeTurn(bindingOwnerID, stopMs)
		assertHistory(1, 259, 1)
	}
}

func TestCloseWakeTurnPruneErrorRollsBackTransaction(t *testing.T) {
	store := bindingFixture(t)
	const stopMs uint64 = 30*24*60*60*1000 + 100
	editResumeFixture(t, store, `INSERT INTO wake_turns(identity_id,started_ms,ended_ms)
		VALUES (?1,1,1),(?1,2,2),(?2,500,NULL)`, bindingOwnerID, bindingOtherID)
	editResumeFixture(t, store, `CREATE TRIGGER refuse_wake_prune BEFORE DELETE ON wake_turns
		BEGIN SELECT RAISE(ABORT,'fixture prune refused'); END`)
	err := store.transact(t.Context(), false, func(r records) error {
		if _, err := r.exec(`UPDATE wake_turns SET ended_ms=3 WHERE identity_id=? AND started_ms=2`, bindingOwnerID); err != nil {
			return err
		}
		return closeWakeTurn(r, bindingOtherID, stopMs, nil)
	})
	merged := flavor.NativeCompatible && !flavor.Trial
	if merged && (err == nil || !strings.Contains(err.Error(), "fixture prune refused")) || !merged && err != nil {
		t.Fatalf("close transaction = %v, merged = %v", err, merged)
	}
	var prior uint64
	var closed sql.NullInt64
	err = store.db.QueryRowContext(t.Context(), `SELECT
		(SELECT ended_ms FROM wake_turns WHERE identity_id=?1 AND started_ms=2),
		(SELECT ended_ms FROM wake_turns WHERE identity_id=?2 AND started_ms=500)`, bindingOwnerID, bindingOtherID).Scan(&prior, &closed)
	if err != nil || merged && (prior != 2 || closed.Valid) || !merged && (prior != 3 || !closed.Valid || uint64(closed.Int64) != stopMs) {
		t.Fatalf("stored turn ends = %d and %+v, %v, merged = %v", prior, closed, err, merged)
	}
}

func TestWakeTurnsUsesStartIndexAndPreservesSharedStartIsolation(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()

	// Seed two identities sharing the exact same started_ms, one with two requests.
	// Also seed unrelated request_attempts to verify the planner chooses
	// request_turns_by_start rather than a recipient scan on request_attempts.
	editResumeFixture(t, store, `INSERT INTO request_attempts(
		attempt_id,request_id,route_kind,wait_active,status,inject_preamble,cadence_reserved,
		prepared_at_ms,sending_at_ms,settled_at_ms,expires_at_ms,retention_days,retention_expires_at_ms,
		originator_kind,originator_identity_id,recipient_identity_id,request_kind,wake_state
	) VALUES
		('att_1','req_1','inbox',0,'queued',0,0,9000,9000,9500,90000,30,90000,'verified',?2,?1,'request','sent'),
		('att_2','req_2','inbox',0,'queued',0,0,9100,9100,9600,90000,30,90000,'verified',?2,?1,'request','sent'),
		('att_3','req_3','inbox',0,'queued',0,0,9200,9200,9700,90000,30,90000,'verified',?1,?2,'request','sent')`,
		bindingOwnerID, bindingOtherID)
	editResumeFixture(t, store, `WITH RECURSIVE extra(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM extra WHERE n<20)
		INSERT INTO request_attempts(
			attempt_id,request_id,route_kind,wait_active,status,inject_preamble,cadence_reserved,
			prepared_at_ms,sending_at_ms,settled_at_ms,expires_at_ms,retention_days,retention_expires_at_ms,
			originator_kind,originator_identity_id,recipient_identity_id,request_kind,wake_state
		) SELECT 'att_extra_'||n,'req_extra_'||n,'inbox',0,'queued',0,0,9000+n,9000+n,9500+n,90000,30,90000,
			'verified',?2,?1,'request','sent' FROM extra`,
		bindingOwnerID, bindingOtherID)
	editResumeFixture(t, store, `INSERT INTO request_turns(request_id,started_ms,ended_ms) VALUES
		('req_1',10000,12000),('req_2',10000,12000),('req_3',10000,13000)`)
	editResumeFixture(t, store, `INSERT INTO wake_turns(identity_id,started_ms,ended_ms,measured) VALUES
		(?1,10000,12000,0),(?2,10000,13000,0)`, bindingOwnerID, bindingOtherID)

	for _, tc := range []struct {
		name string
		ids  string
	}{
		{"all identities", "[]"},
		{"filtered identity", `["` + string(bindingOwnerID) + `"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := store.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+wakeTurnsSQL, 0, 20000, tc.ids, 1001)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var plan []string
			for rows.Next() {
				var id, parent, notused int
				var detail string
				if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(plan, "\n")
			if !strings.Contains(joined, "USING COVERING INDEX request_turns_by_start (started_ms=?)") {
				t.Fatalf("wakeTurns plan does not seek request_turns_by_start:\n%s", joined)
			}
			if strings.Contains(joined, "recipient_identity_id=?") {
				t.Fatalf("wakeTurns plan still scans request_attempts by recipient:\n%s", joined)
			}
			if strings.Contains(joined, "SCAN t") || strings.Contains(joined, "SCAN a") {
				t.Fatalf("wakeTurns plan performs a full scan:\n%s", joined)
			}
		})
	}

	page, err := store.WakeTurns(ctx, core.WakeTurnQuery{FromMs: 0, ThroughMs: 20000, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Turns) != 2 {
		t.Fatalf("turns = %+v, want 2", page.Turns)
	}
	if page.Turns[0].IdentityID != bindingOwnerID || !reflect.DeepEqual(page.Turns[0].RequestIDs, []core.RequestID{"req_1", "req_2"}) {
		t.Fatalf("owner turn = %+v", page.Turns[0])
	}
	if page.Turns[1].IdentityID != bindingOtherID || !reflect.DeepEqual(page.Turns[1].RequestIDs, []core.RequestID{"req_3"}) {
		t.Fatalf("other turn = %+v", page.Turns[1])
	}
}

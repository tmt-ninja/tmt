package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func creditReading(session string, sequence uint64, in, out uint64, credit *core.UsageTokens) *core.ConsumptionLatest {
	return &core.ConsumptionLatest{Driver: core.DriverCodex, Session: session, Consumption: core.ConsumptionReading{
		UsageTokens: core.UsageTokens{InputTokens: in, OutputTokens: out}, StartCredit: credit,
		Epoch: "11111111-1111-4111-8111-111111111111", Sequence: sequence, ObservedAtMs: 1000, Complete: true,
		DeltaByModel: []core.UsageModel{{ModelID: "gpt-6.3-astra", UsageTokens: core.UsageTokens{InputTokens: 400, OutputTokens: 30}}},
	}}
}

func TestStartCreditCountsOnlyANewSessionOnce(t *testing.T) {
	credit := &core.UsageTokens{InputTokens: 400, OutputTokens: 30}
	first := creditReading("s2", 1, 1500, 90, credit)
	for name, previous := range map[string]*core.ConsumptionLatest{
		"the ledger's first sample":   nil,
		"a different earlier session": creditReading("s1", 7, 50, 5, nil),
	} {
		delta := usageSampleDelta(previous, first, false)
		if delta == nil || delta.InputTokens != 400 || delta.OutputTokens != 30 || len(delta.ByModel) != 1 || delta.ByModel[0].InputTokens != 400 {
			t.Fatalf("%s: delta = %+v", name, delta)
		}
	}
	// The same session already in the ledger is never credited again, whatever
	// the epoch (a state that lost its counter must not double count).
	if delta := usageSampleDelta(creditReading("s2", 3, 900, 50, nil), first, true); delta != nil {
		t.Fatalf("same session credited again: %+v", delta)
	}
	// A reading without a credit keeps the old rule: a new session is a gap.
	if delta := usageSampleDelta(creditReading("s1", 7, 50, 5, nil), creditReading("s2", 1, 1500, 90, nil), false); delta != nil {
		t.Fatalf("uncredited new session = %+v", delta)
	}
}

func TestStartCreditMustFitItsCounter(t *testing.T) {
	over := creditReading("s2", 1, 100, 10, &core.UsageTokens{InputTokens: 400, OutputTokens: 30})
	if validConsumptionReading(over) {
		t.Fatal("a credit above its own counter was accepted")
	}
	later := creditReading("s2", 2, 1500, 90, &core.UsageTokens{InputTokens: 400, OutputTokens: 30})
	if validConsumptionReading(later) {
		t.Fatal("a credit on a later reading was accepted")
	}
	if !validConsumptionReading(creditReading("s2", 1, 1500, 90, &core.UsageTokens{InputTokens: 400, OutputTokens: 30})) {
		t.Fatal("a valid first-reading credit was refused")
	}
}

// A session already in the ledger is never credited again, even when another
// session came between (A -> B -> A with the state of A lost).
func TestStartCreditIsGivenOncePerSessionAcrossSwitches(t *testing.T) {
	store := runtimeUsageFixture(t)
	commit := func(session string, at uint64, epoch string, in uint64, credit uint64) {
		t.Helper()
		editResumeFixture(t, store, `UPDATE bindings SET observed_provider_session_id=? WHERE identity_id=?`, session, bindingOwnerID)
		editResumeFixture(t, store, `UPDATE identity_session_preferences SET provider_session_id=?, driver_state=NULL, driver_state_version=NULL WHERE identity_id=?`, session, bindingOwnerID)
		target, err := store.ReadRuntimeUsageTarget(t.Context(), bindingOwnerID)
		if err != nil || target == nil || target.Session != session {
			t.Fatalf("target for %s = %+v, %v", session, target, err)
		}
		reading := &core.ConsumptionReading{UsageTokens: core.UsageTokens{InputTokens: in}, Epoch: epoch, Sequence: 1,
			ObservedAtMs: at, Complete: true, StartCredit: &core.UsageTokens{InputTokens: credit}}
		if ok, err := store.CommitRuntimeUsage(t.Context(), core.RuntimeUsageObservation{Expected: *target, Reading: reading, ObservedAtMs: at, Locator: new("a.jsonl")}); err != nil || !ok {
			t.Fatalf("commit %s = %t, %v", session, ok, err)
		}
	}
	commit("session-a", 6000, "11111111-1111-4111-8111-111111111111", 1500, 400)
	commit("session-b", 11000, "22222222-2222-4222-8222-222222222222", 200, 100)
	commit("session-a", 16000, "33333333-3333-4333-8333-333333333333", 1600, 50)
	var credited uint64
	if err := store.db.QueryRowContext(t.Context(), "SELECT COALESCE(SUM(input_tokens),0) FROM consumption_tier5m").Scan(&credited); err != nil {
		t.Fatal(err)
	}
	if credited != 500 {
		t.Fatalf("credited input = %d, want 500 (400 for A once, 100 for B)", credited)
	}
}

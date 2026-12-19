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
		delta := usageSampleDelta(previous, first)
		if delta == nil || delta.InputTokens != 400 || delta.OutputTokens != 30 || len(delta.ByModel) != 1 || delta.ByModel[0].InputTokens != 400 {
			t.Fatalf("%s: delta = %+v", name, delta)
		}
	}
	// The same session already in the ledger is never credited again, whatever
	// the epoch (a state that lost its counter must not double count).
	if delta := usageSampleDelta(creditReading("s2", 3, 900, 50, nil), first); delta != nil {
		t.Fatalf("same session credited again: %+v", delta)
	}
	// A reading without a credit keeps the old rule: a new session is a gap.
	if delta := usageSampleDelta(creditReading("s1", 7, 50, 5, nil), creditReading("s2", 1, 1500, 90, nil)); delta != nil {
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

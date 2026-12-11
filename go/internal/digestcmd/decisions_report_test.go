package digestcmd

import (
	"encoding/json"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func TestDecisionReportMatchesEachRuleOnceAndProjectsMissingWakeMeasurements(t *testing.T) {
	const id = "member-a"
	delivered, idle := "delivered", "idle"
	first, second, count := uint64(25), uint64(40), uint64(2)
	makeEvent := func(claimed, settled uint64) digesthistory.TimedSettlement {
		return digesthistory.TimedSettlement{Identity: id, Event: digesthistory.Settlement{
			ClaimedAtMs: claimed, SettledAtMs: &settled, SealedCount: &count, Outcome: delivered,
			MembershipComplete: true, Items: []digesthistory.SettlementInput{
				{CreatedAtMs: claimed - 5, PhaseAtArrival: &idle}, {CreatedAtMs: claimed - 1},
			},
		}}
	}
	document := buildDecisionsReport("24h", 0, 100, []digesthistory.TimedSettlement{
		makeEvent(20, first), makeEvent(35, second),
	}, []digesthistory.Decision{{Identity: id, AtMs: 36, Rule: "interval", Outcome: &delivered}},
		nil, nil, nil, nil, pricing.ReadOnly(t.TempDir()), &recomputePlan{Interval: 10, Flush: 2})
	if len(document.Members) != 1 {
		t.Fatalf("members = %+v", document.Members)
	}
	member := document.Members[0]
	if member.Messages != 4 || member.TurnsSaved != 2 || member.Actual.Rules["interval"] != 1 ||
		member.Actual.Rules["unrecorded"] != 1 || member.Recomputed.Deliveries != 2 {
		t.Fatalf("member = %+v", member)
	}
	body, err := output.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	var projected struct {
		Members    []map[string]json.RawMessage
		WakeMethod struct {
			Pricing map[string]json.RawMessage
		}
	}
	if err := json.Unmarshal(body, &projected); err != nil {
		t.Fatal(err)
	}
	if len(projected.Members) != 1 || string(projected.Members[0]["wakeUps"]) != "null" ||
		string(projected.WakeMethod.Pricing["fetchedAtMs"]) != "null" {
		t.Fatalf("unexpected projection: %s", body)
	}
}

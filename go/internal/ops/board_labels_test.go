package ops

import (
	"os"
	"testing"
)

func digestVectors(t *testing.T) any {
	t.Helper()
	data, err := os.ReadFile("../../../extensions/tmt-digest/contracts/vectors/status-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestEveryDigestStatusVectorParsesIntoLabelsAndStatus(t *testing.T) {
	vectors, _ := Arr(Path(digestVectors(t), "status"))
	if len(vectors) == 0 {
		t.Fatal("no status vectors")
	}
	for _, vector := range vectors {
		name, _ := Str(Path(vector, "name"))
		response := Path(vector, "response")
		supplied := labelsFromDocument("digest", response, false)
		status, stale, ok := supplied.digest()
		members, _ := Arr(Path(response, "members"))
		if !ok || stale || len(status.members) != len(members) {
			t.Fatalf("%s: digest status not admitted", name)
		}
		for _, member := range members {
			id, _ := Str(Path(member, "identityId"))
			labels := supplied.of(id)
			if len(labels) == 0 {
				t.Fatalf("%s: %s has no labels", name, id)
			}
			if labels[0].label.action == nil {
				t.Fatalf("%s: %s offers no choose action", name, id)
			}
		}
	}
}

func TestSavingsSumOneWindowAndRefuseMixedPrices(t *testing.T) {
	document, _ := Decode([]byte(`{"version":1,"observedAtMs":5,"members":[
	 {"identityId":"10000000-0000-4000-8000-000000000001","name":"a","mode":"auto","intervalMs":null,"settingSource":"default","settingValue":"default","heldCount":0,"statsObservedAtMs":null,"nextSendAtMs":null,"timeToSendMs":null,"labels":[{"text":"Auto","colorClass":"text"}],
	  "savings":{"method":"context-input-avoided-v1","window":"24h","fromMs":0,"throughMs":1000,"estimatedInputTokensAvoided":18200,"complete":true,"gap":null,
	   "cost":{"usdMicros":12398600,"modelId":"m","modelObservedAtMs":1,"pricingVersion":"v1","usdMicrosPerMillion":{"input":2000000},"lowerBound":false}}},
	 {"identityId":"10000000-0000-4000-8000-000000000002","name":"b","mode":"off","intervalMs":null,"settingSource":"member","settingValue":"off","heldCount":null,"statsObservedAtMs":null,"nextSendAtMs":null,"timeToSendMs":null,"labels":[{"text":"Off","colorClass":"dim"}],
	  "savings":{"method":"context-input-avoided-v1","window":"24h","fromMs":500,"throughMs":1000,"estimatedInputTokensAvoided":100,"complete":false,"gap":null,
	   "cost":{"usdMicros":200,"modelId":"m","modelObservedAtMs":1,"pricingVersion":"v2","usdMicrosPerMillion":{"input":2000000},"lowerBound":false}}}]}`))
	supplied := labelsFromDocument("digest", document, false)
	status, stale, held := supplied.digest()
	summary := summarizeSavings(status, stale, held, []string{"10000000-0000-4000-8000-000000000001", "10000000-0000-4000-8000-000000000002", "10000000-0000-4000-8000-000000000002"}, DigestDay)
	if summary.tokens == nil || *summary.tokens != 18_300 || summary.included != 2 || summary.total != 2 {
		t.Fatalf("summary = %+v", summary)
	}
	if !summary.cost.conflict || summary.cost.value != nil {
		t.Fatalf("mixed pricing versions must not sum: %+v", summary.cost)
	}
	if week := summarizeSavings(status, stale, held, []string{"10000000-0000-4000-8000-000000000001"}, DigestWeek); week.tokens != nil {
		t.Fatalf("another window has no savings: %+v", week)
	}
}

func TestDeliveryIsOptional(t *testing.T) {
	vectors, _ := Arr(Path(digestVectors(t), "status"))
	doc := Path(vectors[0], "response")
	members, _ := Arr(Path(doc, "members"))
	row := members[3].(*Object)
	id, _ := Str(Path(row, "identityId"))
	for _, v := range []any{Path(row, "delivery"), nil, "late", Obj("state", "late", "reason", "error", "failingSinceMs", nil, "limitMs", Num(1000)), Obj("state", "late", "reason", "other", "failingSinceMs", Num(1), "limitMs", Num(1000))} {
		row.Set("delivery", v)
		supplied := labelsFromDocument("digest", doc, false)
		status, _, ok := supplied.digest()
		if !ok || len(status.members) != len(members) || len(supplied.of(id)) == 0 {
			t.Fatal("lost document")
		}
		d := status.members[id].delivery
		if Path(v, "reason") == "not_idle" {
			if d.state != "late" || d.reason != "not_idle" || d.limit != 300000 || d.since != 1791629399999 {
				t.Fatalf("lost evidence %+v", d)
			}
		} else if d.state != "" {
			t.Fatalf("accepted invalid state %+v", d)
		}
	}
}

func TestActivityPriceCoverage(t *testing.T) {
	status := &digestStatus{members: map[string]digestMember{}}
	add := func(id string, n uint64, c *digestCost) {
		status.members[id] = digestMember{savings: &digestSavings{window: DigestDay, method: "context-input-avoided-v1", tokens: &n, cost: c}}
	}
	add("a", 0, &digestCost{})
	add("b", 91816386, nil)
	read := func(ids ...string) (string, string) {
		s := summarizeSavings(status, false, true, ids, DigestDay)
		money, note, _ := activityPrice(s)
		return money, note
	}
	if money, note := read("a", "b", "b"); money != "Unavailable" || note != "91.8M tokens unpriced" {
		t.Fatal(money, note)
	}
	if money, _ := read("a"); money != "$0" {
		t.Fatal(money)
	}
	add("a", 10, &digestCost{usdMicros: 1200000})
	if money, _ := read("a", "b"); money != "≈$1.20 partial" {
		t.Fatal(money)
	}
}

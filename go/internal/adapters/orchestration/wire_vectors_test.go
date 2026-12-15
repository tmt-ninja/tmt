package orchestration

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestHandwrittenPolicyWireVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Identity struct {
			ID   core.IdentityID `json:"id"`
			Name core.Name       `json:"name"`
		} `json:"identity"`
		AtMs  uint64           `json:"atMs"`
		Plans []jsontext.Value `json:"plans"`
		Cases []struct {
			Name               string         `json:"name"`
			HigherFields       jsontext.Value `json:"higherFields"`
			Expected           jsontext.Value `json:"expected"`
			ReceivingDefaulted *bool          `json:"receivingDefaulted"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Plans) != 2 || len(vectors.Cases) != 5 {
		t.Fatal("unexpected policy vector inventory")
	}
	zone := "UTC"
	calendar, err := LoadCalendar(&zone)
	if err != nil {
		t.Fatal(err)
	}
	lower, err := DecodeCandidate(vectors.Plans[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range vectors.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			var plan map[string]jsontext.Value
			if err := json.Unmarshal(vectors.Plans[1], &plan); err != nil {
				t.Fatal(err)
			}
			plan["fields"] = tc.HigherFields
			raw, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			higher, err := DecodeCandidate(raw)
			if err != nil {
				t.Fatal(err)
			}
			id := vectors.Identity.ID
			snapshot := core.OrchPolicySnapshot{Identities: map[core.IdentityID]core.Name{id: vectors.Identity.Name}, Plans: []core.OrchPlan{lower, higher}}
			p, err := core.ResolveOrchEffective(snapshot, id, vectors.AtMs, calendar)
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(map[string]any{"state": p.State.Value, "receiving": p.Receiving.Value, "sending": p.Sending.Value, "routine": p.Routine.Value, "talkLimit": p.TalkLimit.Value})
			if err != nil {
				t.Fatal(err)
			}
			actual := jsontext.Value(got)
			if err := actual.Canonicalize(); err != nil {
				t.Fatal(err)
			}
			if err := tc.Expected.Canonicalize(); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(tc.Expected, actual) {
				t.Fatalf("policy %s, want %s", got, tc.Expected)
			}
			if tc.ReceivingDefaulted == nil || p.Receiving.Source.Defaulted != *tc.ReceivingDefaulted || p.Sending.Source.PlanID == nil || *p.Sending.Source.PlanID != lower.ID {
				t.Fatalf("receiving source %+v, sending source %+v", p.Receiving.Source, p.Sending.Source)
			}
		})
	}
}

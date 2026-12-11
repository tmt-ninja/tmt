package remoteprotocol

import (
	"errors"
	"slices"
	"testing"
)

func TestRemotePairingPolicyKeepsAuthorityWithTheLocalOwner(t *testing.T) {
	enrollment := Enrollment{
		MachineID: "00000000-0000-4000-8000-000000000002", WindowID: "00000000-0000-4000-8000-000000000003",
		OfferID: "00000000-0000-4000-8000-000000000007", Kind: "browser",
		Origin: "http://127.0.0.1:54321", Name: "Browser",
	}
	const clientID = "00000000-0000-4000-8000-000000000004"
	const agent = "00000000-0000-4000-8000-000000000005"
	grant, err := (OwnerPolicy{}).GrantFor(enrollment, clientID, 100)
	if err != nil || grant.Agents != "all" || grant.Mode != "direct" || grant.Name != "Browser" ||
		grant.ExpiresAtMs != nil || slices.Contains(grant.Scopes, "talk") {
		t.Fatalf("default grant = %+v, %v", grant, err)
	}
	name, expiry := "Owner's device", uint64(101)
	policy := OwnerPolicy{Talk: true, Agents: []string{agent}, Hold: true, Name: &name, ExpiresAtMs: &expiry}
	grant, err = policy.GrantFor(enrollment, clientID, 100)
	if err != nil || grant.Agents != `["`+agent+`"]` || grant.Mode != "hold" || grant.Name != name ||
		grant.ExpiresAtMs == nil || *grant.ExpiresAtMs != expiry || !slices.Contains(grant.Scopes, "talk") {
		t.Fatalf("owner grant = %+v, %v", grant, err)
	}
	if _, err := policy.GrantFor(enrollment, clientID, expiry); !errors.Is(err, ErrExpiredOwnerPolicy) {
		t.Fatalf("expiry at grant time: %v", err)
	}
	for _, invalid := range []OwnerPolicy{{Hold: true}, {Agents: []string{agent}}, {Talk: true, Agents: []string{agent, agent}}} {
		if err := invalid.Validate(); !errors.Is(err, ErrOwnerPolicy) {
			t.Fatalf("accepted invalid owner policy %+v: %v", invalid, err)
		}
	}
}

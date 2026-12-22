package storage

import (
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestDigestRuleTeamSelection(t *testing.T) {
	parallelStorageFixture(t)
	s := bindingFixture(t)
	const plainRoom core.RoomID = "7c1f0c52-6c0f-4c8e-9a51-3f3f4f3f0a11"
	const outsideRoom core.RoomID = "7c1f0c52-6c0f-4c8e-9a51-3f3f4f3f0a12"
	putRoomFixture(t, s, testRoomID, core.RoomWrite{Name: "squad-alpha", MemberIDs: []core.IdentityID{bindingOwnerID}})
	putRoomFixture(t, s, outsideRoom, core.RoomWrite{Name: "squad-beta", MemberIDs: []core.IdentityID{bindingOtherID}})
	bound := publishBindingFixture(t, s, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	key := bound.EndpointKey()
	member := RuleActor{ID: bindingOwnerID, Endpoint: &key}
	// The teamId pin makes any other selected room an error.
	read := func(team string, actor RuleActor) error {
		_, err := s.DigestRulesAs(t.Context(), "counts", core.DigestRuleInput{Team: team, TeamId: string(testRoomID)}, actor, 120000)
		return err
	}
	for _, team := range []string{"alpha", "squad-alpha", string(testRoomID)} {
		if err := read(team, member); err != nil {
			t.Fatalf("team %s: %v", team, err)
		}
	}

	refused := func(team string, actor RuleActor, code, text string) {
		t.Helper()
		err := read(team, actor)
		var failure *core.RequestFailure
		if !errors.As(err, &failure) || failure.Code != code || !strings.Contains(failure.Message, text) {
			t.Fatalf("team %s: want %s %q, got %v", team, code, text, err)
		}
	}
	const unverified = "Use a local personal terminal or a verified team member pane."
	refused("gamma", member, "DIGEST_RULE_TEAM_NOT_FOUND", "'gamma'. Run 'tmt room ls'")
	for _, team := range []string{"beta", "squad-beta", string(outsideRoom)} {
		refused(team, member, "DIGEST_RULE_NOT_MEMBER", "not a member of this team")
	}
	// A caller that is not verified cannot tell these teams apart.
	for _, actor := range []RuleActor{{}, {ID: bindingOtherID, Endpoint: &key}, {ID: bindingOtherID, LocalHuman: true}} {
		for _, team := range []string{"alpha", "beta", "gamma"} {
			refused(team, actor, "DIGEST_RULE_DENIED", unverified)
		}
	}

	// A room whose own name is the short form wins over the squad room.
	putRoomFixture(t, s, plainRoom, core.RoomWrite{Name: "alpha", MemberIDs: []core.IdentityID{bindingOtherID}})
	refused("alpha", member, "DIGEST_RULE_NOT_MEMBER", "not a member of this team")
	if err := read("squad-alpha", member); err != nil {
		t.Fatalf("squad room: %v", err)
	}
}

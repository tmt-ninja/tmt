package ops

import "testing"

func orderOf(pairs ...string) MemberOrder {
	var order MemberOrder
	for i := 0; i < len(pairs); i += 2 {
		entry := placementEntry{member: pairs[i]}
		if pairs[i+1] != "" {
			parent := pairs[i+1]
			entry.parent = &parent
		}
		order = append(order, entry)
	}
	return order
}

func membersOf(order MemberOrder) []string {
	var out []string
	for _, entry := range order {
		parent := ""
		if entry.parent != nil {
			parent = *entry.parent
		}
		out = append(out, entry.member+"<"+parent)
	}
	return out
}

func TestRemovingAParentPromotesItsChildrenInItsPlace(t *testing.T) {
	order := orderOf("a", "", "b", "", "c", "b", "d", "")
	order.remove("b")
	got := membersOf(order)
	want := []string{"a<", "c<", "d<"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
	if !order.sameMembers([]string{"d", "a", "c"}) || order.sameMembers([]string{"a", "c"}) {
		t.Fatal("sameMembers compares the member set")
	}
}

func TestPruningDropsMembersThatLeftAnObservedSquadOnly(t *testing.T) {
	room := sceneRoom
	roster := &OpsRoster{Observation: ObservationComplete, MembershipComplete: true, Members: map[string]*OpsMember{},
		Squads: []OpsSquad{{RoomID: room, Members: []string{"a"}, Observation: ObservationComplete}}}
	placements := Placements{room: orderOf("a", "", "gone", "a")}
	next, ok := placements.pruned(roster)
	if !ok || len(next[room]) != 1 || next[room][0].member != "a" || len(placements[room]) != 2 {
		t.Fatalf("%v %v (held %v)", ok, next, placements)
	}
	if _, ok := next.pruned(roster); ok {
		t.Fatal("nothing left to prune")
	}
	roster.Squads[0].Observation = ObservationPartial
	if _, ok := placements.pruned(roster); ok {
		t.Fatal("a partly observed squad keeps its order")
	}
}

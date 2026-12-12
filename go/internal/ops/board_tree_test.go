package ops

import (
	"reflect"
	"testing"
)

// Ports of board/workspace/tests.rs.

func treeRoster() *OpsRoster {
	member := func(id, name string) *OpsMember { return &OpsMember{ID: id, Name: name} }
	return &OpsRoster{
		Members: map[string]*OpsMember{"lead": member("lead", "Lead"), "one": member("one", "Alice"), "free": member("free", "Free")},
		Squads: []OpsSquad{{RoomID: "room", Name: "product", Members: []string{"lead", "one"}, Lead: ptr("lead"),
			MemberStates: map[string]OpsMembershipState{}, Observation: ObservationComplete}},
		MembershipComplete: true,
		Observation:        ObservationComplete,
	}
}

type targetDepth struct {
	target OpsTarget
	depth  int
}

func targetsOf(rows []OpsTreeRow) []targetDepth {
	var result []targetDepth
	for _, row := range rows {
		result = append(result, targetDepth{row.Target, row.Depth})
	}
	return result
}

func TestHiddenSquadsStayOutOfThePoolAndSearch(t *testing.T) {
	roster := treeRoster()
	roster.Members["one"].Waiting = true
	roster.Members["lead"].State = ptr("blocked")
	counts := roster.counts(nil)
	preferences := defaultPreferences()
	preferences.Hidden = map[string]bool{"room": true, "deleted-room": true}
	workspace := OpsWorkspace{Expanded: map[string]bool{"room": true}, PoolExpanded: true}
	rows := workspace.rows(roster, preferences)
	if len(rows) != 3 || rows[0].Target != poolTarget() || *rows[0].Count != 1 || rows[1].Target != memberTarget(nil, "free") ||
		rows[2].Target.Kind != TargetHidden || *rows[2].Count != 1 {
		t.Fatal(targetsOf(rows))
	}
	workspace.Query = "Alice"
	want := []targetDepth{{OpsTarget{Kind: TargetHidden}, 0}, {squadTarget("room"), 1}, {memberTarget(ptr("room"), "one"), 2}}
	if got := targetsOf(workspace.rows(roster, preferences)); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if counts.Waiting != 1 || counts.Blocked != 1 || !reflect.DeepEqual(roster.counts(nil), counts) {
		t.Fatal(counts)
	}
}

func TestVirtualPoolIsFirstWithOnlyUnassignedIdentities(t *testing.T) {
	workspace := OpsWorkspace{PoolExpanded: true}
	rows := workspace.rows(treeRoster(), defaultPreferences())
	if rows[0].Target != poolTarget() || *rows[0].Count != 1 || rows[1].Target != memberTarget(nil, "free") ||
		rows[2].Target != squadTarget("room") || *rows[2].Count != 2 {
		t.Fatal(targetsOf(rows))
	}
	for _, observation := range []OpsObservation{ObservationPartial, ObservationStale, ObservationUnavailable} {
		roster := treeRoster()
		roster.Observation, roster.MembershipComplete, roster.Squads[0].Observation = observation, false, observation
		rows := workspace.rows(roster, defaultPreferences())
		if rows[0].Count != nil || rows[0].Observation != observation || rows[1].Target != squadTarget("room") || rows[1].Count != nil {
			t.Fatal(observation, targetsOf(rows))
		}
	}
	roster := treeRoster()
	roster.Squads[0].Observation = ObservationUnavailable
	rows = (&OpsWorkspace{}).rows(roster, defaultPreferences())
	if rows[0].Count != nil || rows[0].Observation != ObservationPartial {
		t.Fatal(rows[0])
	}
	if (&OpsWorkspace{}).selectionState(roster, nil) != SelectionNone {
		t.Fatal("selection")
	}
}

func TestDuplicateNamesSortByUUIDAndTheLeadIsFirst(t *testing.T) {
	roster := treeRoster()
	copied := roster.Squads[0]
	copied.RoomID = "aardvark"
	roster.Squads = append(roster.Squads, copied)
	workspace := OpsWorkspace{Expanded: map[string]bool{"room": true}}
	rows := workspace.rows(roster, defaultPreferences())
	if rows[1].Target != squadTarget("aardvark") || rows[3].Target != memberTarget(ptr("room"), "lead") || !rows[3].Lead || rows[4].Lead {
		t.Fatal(targetsOf(rows))
	}
}

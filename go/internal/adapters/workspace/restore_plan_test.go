package workspace

import "testing"

func TestWorkspaceRestorePlanFencesSharedWindowsAndNameCollisions(t *testing.T) {
	snapshot, err := DecodeSnapshot(snapshotFixture(t, "/tmp/private/socket", 7, 1))
	if err != nil {
		t.Fatal(err)
	}
	// Both sessions contain @1. The first is skipped by the snapshot marker
	// even after it moved. Its window therefore cannot be linked by the second.
	plan, err := planRestoreSessions(snapshot, []restoreLiveSession{
		{name: "previously-restored", marker: restoredFrom(snapshot.Server, "$1")},
		{name: "linked"},
		{name: "linked-restored"},
	}, false, false)
	if err != nil || len(plan) != 2 || plan[0].action != "skip_existing" ||
		plan[1].action != "create" || plan[1].name != "linked-restored-2" ||
		plan[1].seedWindow != "@1" || !plan[1].links[0].create {
		t.Fatalf("skipped or occupied session granted reuse: %+v, %v", plan, err)
	}
	index := uint64(3)
	plan, err = planRestoreSessions(snapshot, []restoreLiveSession{{name: "workspace", freshWindow: &index}}, false, false)
	if err != nil || plan[0].action != "merge" || plan[0].links[0].index != 4 ||
		!plan[0].links[0].create || plan[1].links[0].create ||
		plan[1].bootstrap == nil || *plan[1].bootstrap != 1 {
		t.Fatalf("merge changed the original window or failed to link the owned window: %+v, %v", plan, err)
	}
}

// #8732: a second restore opened the whole workspace again, because a session
// was recognised only by the exact snapshot it came from.
func TestWorkspaceRestorePlanRecognisesASessionThatIsAlreadyOpen(t *testing.T) {
	snapshot, err := DecodeSnapshot(snapshotFixture(t, "/tmp/private/socket", 7, 1))
	if err != nil {
		t.Fatal(err)
	}
	saved := snapshot.Sessions[0]
	other := snapshot.Server
	other.ID, other.Process.PID = nil, other.Process.PID+1
	for _, test := range []struct {
		name       string
		live       restoreLiveSession
		sameServer bool
		open       bool
	}{
		{"the saved session itself, renamed since", restoreLiveSession{id: saved.ID, name: "renamed"}, true, true},
		{"the same tmux id on another server", restoreLiveSession{id: saved.ID, name: "unrelated"}, false, false},
		{"restored earlier under another name", restoreLiveSession{id: "$90", name: "x", marker: restoredFrom(snapshot.Server, saved.ID)}, false, true},
		{"restored from another snapshot of the workspace", restoreLiveSession{id: "$90", name: saved.Name, marker: restoredFrom(other, "$44")}, false, true},
		{"a restore that never finished", restoreLiveSession{id: "$90", name: saved.Name, marker: restoreUnfinished}, false, false},
		{"the user's own session of that name", restoreLiveSession{id: "$90", name: saved.Name}, false, false},
	} {
		plan, err := planRestoreSessions(snapshot, []restoreLiveSession{test.live}, test.sameServer, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := plan[0].action == "skip_existing"; got != test.open {
			t.Errorf("%s: plan = %s, want open %t", test.name, plan[0].action, test.open)
		}
	}
	// A later snapshot of the same server names the session the same way.
	later := snapshot
	later.CapturedAtMs++
	if restoredFrom(later.Server, saved.ID) != restoredFrom(snapshot.Server, saved.ID) {
		t.Error("the restore marker changes with the capture time")
	}
}

// #8948: a session that a restore did not finish is completed under the name it
// has, while the same mark from another saved session opens its own.
func TestWorkspaceRestorePlanCompletesTheSessionItDidNotFinish(t *testing.T) {
	snapshot, err := DecodeSnapshot(snapshotFixture(t, "/tmp/private/socket", 7, 1))
	if err != nil {
		t.Fatal(err)
	}
	saved := snapshot.Sessions[0]
	for _, test := range []struct{ name, live, marker, action, planned string }{
		{"under its own name", saved.Name, unfinishedFrom(snapshot.Server, saved.ID), "complete", saved.Name},
		{"renamed since", "mine", unfinishedFrom(snapshot.Server, saved.ID), "complete", "mine"},
		{"of another saved session", saved.Name, unfinishedFrom(snapshot.Server, "$99"), "create", saved.Name + "-restored"},
	} {
		plan, err := planRestoreSessions(snapshot, []restoreLiveSession{{id: "$90", name: test.live, marker: test.marker}}, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if plan[0].action != test.action || plan[0].name != test.planned || (plan[0].session == "$90") != (test.action == "complete") {
			t.Errorf("%s: plan = %+v", test.name, plan[0])
		}
	}
}

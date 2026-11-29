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
		{name: "previously-restored", marker: "7/$1"},
		{name: "linked"},
		{name: "linked-restored"},
	})
	if err != nil || len(plan) != 2 || plan[0].action != "skip_existing" ||
		plan[1].action != "create" || plan[1].name != "linked-restored-2" ||
		plan[1].seedWindow != "@1" || !plan[1].links[0].create {
		t.Fatalf("skipped or occupied session granted reuse: %+v, %v", plan, err)
	}
	index := uint64(3)
	plan, err = planRestoreSessions(snapshot, []restoreLiveSession{{name: "workspace", freshWindow: &index}})
	if err != nil || plan[0].action != "merge" || plan[0].links[0].index != 4 ||
		!plan[0].links[0].create || plan[1].links[0].create ||
		plan[1].bootstrap == nil || *plan[1].bootstrap != 1 {
		t.Fatalf("merge changed the original window or failed to link the owned window: %+v, %v", plan, err)
	}
}

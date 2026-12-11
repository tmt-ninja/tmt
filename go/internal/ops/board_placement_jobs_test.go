package ops

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAPlacementSaveKeepsOtherBoardsGroupsAndRefusesAChangedOne(t *testing.T) {
	const room, other, a, b = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444"
	root := t.TempDir()
	// Another board saved the other squad's order meanwhile.
	theirs := Placements{other: MemberOrder{{member: b}}}
	if err := os.WriteFile(filepath.Join(root, placementFile), encodePlacements(theirs), 0o600); err != nil {
		t.Fatal(err)
	}
	next := Placements{room: MemberOrder{{member: a}, {member: b, parent: ptr(a)}}}
	saved, failure := writePlacements(root, Placements{}, next)
	if failure != "" || len(saved) != 2 || len(saved[other]) != 1 || len(saved[room]) != 2 {
		t.Fatalf("saved %v %q", saved, failure)
	}
	if _, failure := writePlacements(root, Placements{}, Placements{room: MemberOrder{{member: b}}}); failure != "Member placement changed. "+placementRetry {
		t.Fatalf("stale write: %q", failure)
	}
	data, _ := os.ReadFile(filepath.Join(root, placementFile))
	decoded, err := decodePlacements(data)
	if err != nil || len(decoded[room]) != 2 || decoded[room][1].parent == nil || *decoded[room][1].parent != a {
		t.Fatalf("decoded %v %v", decoded, err)
	}
}

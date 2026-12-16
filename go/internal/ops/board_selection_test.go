package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestADoubleClickSelectsAWordAndATripleClickTheLine(t *testing.T) {
	row := "  alpha_beta, gamma"
	if from, to, ok := clickRange(row, 40, 4, 2); !ok || row[from:to] != "alpha_beta" {
		t.Fatalf("word: %d %d %v", from, to, ok)
	}
	if from, to, ok := clickRange(row, 40, 12, 2); !ok || row[from:to] != "," {
		t.Fatalf("punctuation: %d %d %v", from, to, ok)
	}
	if _, _, ok := clickRange(row, 40, 0, 2); ok {
		t.Fatal("a blank cell selects nothing")
	}
	if from, to, ok := clickRange(row, 40, 4, 3); !ok || from != 0 || to != len(row) {
		t.Fatalf("line: %d %d", from, to)
	}
}

func TestTheSelectionMenuStaysInsideThePaneBelowOrAboveTheSelection(t *testing.T) {
	pane, frame := tui.NewRect(0, 0, 80, 20), tui.NewRect(0, 0, 80, 20)
	below := placeSelectionMenu(pane, frame, [2]uint16{10, 5}, 5)
	if below == nil || below.X != 10 || below.Y != 6 {
		t.Fatalf("below: %+v", below)
	}
	flipped := placeSelectionMenu(pane, frame, [2]uint16{78, 5}, 5)
	if flipped == nil || flipped.Right() != 78 {
		t.Fatalf("flipped: %+v", flipped)
	}
	above := placeSelectionMenu(pane, frame, [2]uint16{10, 19}, 18)
	if above == nil || above.Bottom() != 18 {
		t.Fatalf("above: %+v", above)
	}
}

func TestSelectionSnapshotKeepsVisibleClusters(t *testing.T) {
	area := tui.NewRect(3, 4, 14, 3)
	b := tui.EmptyBuffer(area)
	b.SetString(3, 4, "  a界é x", tui.NewStyle())
	b.At(7, 4).Symbol = "hidden"
	b.SetString(3, 6, "👩‍💻 ok", tui.NewStyle())
	s := selectionSnapshot(b, area, OpsTarget{})
	b.SetString(3, 4, "replaced", tui.NewStyle())
	if len(s.rows) != 3 || s.rows[0] != "  a界é x" || s.rows[1] != "" || s.rows[2] != "👩‍💻 ok" {
		t.Fatalf("snapshot rows %q", s.rows)
	}
}

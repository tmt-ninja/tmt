package tui

import (
	"strings"
	"testing"
)

// boardLikeFrame is a 200×60 frame of styled ASCII rows with a few wide
// symbols, like the Ops board.
func boardLikeFrame(seed int) *Buffer {
	b := EmptyBuffer(NewRect(0, 0, 200, 60))
	styles := []Style{NewStyle().WithFg(IndexedColor(7)), NewStyle().WithFg(RGBColor(120, 200, 255)).WithModifier(ModifierBold), NewStyle().WithFg(IndexedColor(244)).WithModifier(ModifierDim)}
	for y := uint16(0); y < 60; y++ {
		line := strings.Repeat("agent row · state working · 12.4k tok ", 6)
		b.SetString(0, y, line[(int(y)+seed)%7:], styles[int(y)%3])
		if y%10 == 0 {
			b.SetString(180, y, "漢字👍", styles[0])
		}
	}
	return b
}

// An unchanged frame costs no allocation to diff: the loop repaints often.
func TestDiffOfAnUnchangedFrameAllocatesNothing(t *testing.T) {
	previous, next := boardLikeFrame(0), boardLikeFrame(0)
	allocs := testing.AllocsPerRun(50, func() {
		if updates := Diff(previous, next); len(updates) != 0 {
			t.Fatalf("%d updates for an unchanged frame", len(updates))
		}
	})
	t.Logf("Diff unchanged 200x60 allocs: %.0f", allocs)
	if allocs != 0 {
		t.Fatalf("Diff of an unchanged frame allocates %.0f times", allocs)
	}
}

// Encoding a full repaint allocates only to grow the output, not per cell.
func TestWritingAFullRepaintAllocatesPerFrameNotPerCell(t *testing.T) {
	previous, next := boardLikeFrame(0), boardLikeFrame(3)
	updates := Diff(previous, next)
	allocs := testing.AllocsPerRun(20, func() {
		var out strings.Builder
		WriteUpdates(&out, updates)
	})
	t.Logf("WriteUpdates %d updates allocs: %.0f", len(updates), allocs)
	if allocs > 40 {
		t.Fatalf("WriteUpdates allocates %.0f times for %d updates", allocs, len(updates))
	}
}

func TestAppendDiffReusesStorageForMovingCells(t *testing.T) {
	previous, next := boardLikeFrame(0), boardLikeFrame(0)
	for y := uint16(0); y < 60; y++ {
		next.SetString(y, y, "⣀⣴⣿─▂", NewStyle())
	}
	prefix := CellUpdate{X: 123, Y: 456}
	updates := AppendDiff([]CellUpdate{prefix}, previous, next)
	if updates[0] != prefix || len(updates) < 301 {
		t.Fatal("missing prefix or chart updates")
	}
	n := len(updates)
	allocs := testing.AllocsPerRun(50, func() {
		updates = AppendDiff(updates[:1], previous, next)
		if len(updates) != n || updates[1].Cell.Symbol != "⣀" || updates[n-1].Cell.Symbol != "▂" {
			t.Fatal("wrong chart diff")
		}
	})
	if allocs != 0 {
		t.Fatalf("warm chart diff allocated %.0f times", allocs)
	}
}

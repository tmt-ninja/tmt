package tui

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

func TestDiffDrawsOnlyChangedCellsAndRedrawsAfterAWideSymbol(t *testing.T) {
	area := NewRect(0, 0, 4, 1)
	before, after := EmptyBuffer(area), EmptyBuffer(area)
	before.Content[0].Symbol, before.Content[1].Symbol = "界", ""
	after.Content[0].Symbol, after.Content[2].Symbol = "a", "b"
	updates := Diff(before, after)
	var at []uint16
	for _, update := range updates {
		at = append(at, update.X)
	}
	// The wide symbol's covered cell is drawn again; the unchanged last one is not.
	if len(at) != 3 || at[0] != 0 || at[1] != 1 || at[2] != 2 {
		t.Fatalf("updates at %v", at)
	}
	if len(Diff(after, after)) != 0 {
		t.Fatal("an unchanged frame draws nothing")
	}
}

func TestWriteUpdatesMovesOnlyAcrossGapsAndChangesOnlyNewAttributes(t *testing.T) {
	bold := BufferCell{Symbol: "x", Fg: RGBColor(1, 2, 3), Bg: ResetColor, Modifier: ModifierBold | ModifierDim}
	plain := BufferCell{Symbol: "y", Fg: RedColor, Bg: IndexedColor(7), Modifier: ModifierDim}
	var out strings.Builder
	WriteUpdates(&out, []CellUpdate{{X: 1, Y: 0, Cell: bold}, {X: 2, Y: 0, Cell: bold}, {X: 0, Y: 2, Cell: plain}})
	want := "\x1b[1;2H\x1b[1;2m\x1b[38;2;1;2;3mxx\x1b[3;1H\x1b[22;2m\x1b[31m\x1b[48;5;7my\x1b[39m\x1b[49m\x1b[0m"
	if out.String() != want {
		t.Fatalf("%q", out.String())
	}
}

func TestChartSymbolWidthsMatchDisplayWidth(t *testing.T) {
	check := func(symbol string) {
		t.Helper()
		if got, want := symbolWidth(symbol), clistyle.DisplayWidth(symbol); got != want {
			t.Fatalf("%q width %d, want %d", symbol, got, want)
		}
	}
	for r := rune(0x24ff); r <= 0x2900; r++ {
		check(string(r))
	}
	for _, symbol := range []string{"", "界", "⣿\u0301", "─界", "👩‍💻", "e\u0301"} {
		check(symbol)
	}
}

// These bytes also run against the pre-reuse Diff writer from a34b8c6d51.
func TestMovingChartDiffBytes(t *testing.T) {
	const reset = "\x1b[39m\x1b[49m\x1b[0m"
	var previous *Buffer
	var updates []CellUpdate
	for i, step := range []struct {
		width uint16
		line  string
		want  string
	}{
		{6, "─⣿界▁─", "\x1b[1;1H\x1b[38;5;7m─⣿界\x1b[1;5H▁─" + reset},
		{6, "──⣿─▁─", "\x1b[1;2H\x1b[38;5;7m─⣿─" + reset},
		{6, "──⣿─▁─", ""},
		{6, "─⣿界▁─", "\x1b[1;2H\x1b[38;5;7m⣿界" + reset},
		{3, "─⣿─", "\x1b[1;1H\x1b[38;5;7m─⣿─" + reset},
	} {
		next := EmptyBuffer(NewRect(0, 0, step.width, 1))
		next.SetString(0, 0, step.line, NewStyle().WithFg(IndexedColor(7)))
		if previous != nil && previous.Area != next.Area {
			previous = nil
		}
		updates = AppendDiff(updates[:0], previous, next)
		var out strings.Builder
		if len(updates) > 0 {
			WriteUpdates(&out, updates)
		}
		if out.String() != step.want {
			t.Fatalf("step %d got %q, want %q", i, out.String(), step.want)
		}
		previous = next
	}
}

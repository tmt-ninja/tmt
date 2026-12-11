package vt100

import (
	"encoding/hex"
	"testing"
)

func TestNativeFormattedScreen(t *testing.T) {
	for _, test := range []struct{ name, input, want string }{
		{"plainVisible", "2 8 61", "1b5b3f3235681b5b6d1b5b481b5b4a611b3e1b5b3f316c1b5b3f323030346c"},
		{"styledWrapped", "3 4 1b5b34346d6162636465661b5b6d", "1b5b3f3235681b5b6d1b5b481b5b4a1b5b34346d6162636465661b5b6d1b3e1b5b3f316c1b5b3f323030346c"},
		{"styledBlanks", "3 8 6162631b5b34346d1b5b32481b5b324b1b5b323b3448", "1b5b3f3235681b5b6d1b5b481b5b4a6162630d0a1b5b34346d1b5b4b1b5b33431b3e1b5b3f316c1b5b3f323030346c"},
		{"erasedPastEdge", "2 4 616263641b5b324b", "1b5b3f3235681b5b6d1b5b481b5b4a1b5b3343201b37081b5b581b381b3e1b5b3f316c1b5b3f323030346c"},
		{"cursorPastEdgeAcrossBlank", "3 4 616263640a", "1b5b3f3235681b5b6d1b5b481b5b4a616263640a1b3e1b5b3f316c1b5b3f323030346c"},
		{"alternateModes", "2 8 1b5b3f31303439681b5b3f31681b3d1b5b3f32303034681b5b3f31303032681b5b3f3130303668", "1b5b3f3235681b5b6d1b5b481b5b4a1b3d1b5b3f31681b5b3f32303034681b5b3f31303032681b5b3f3130303668"},
		{"pendingSGR", "2 8 1b5b313b33316d611b5b323b34356d", "1b5b3f3235681b5b6d1b5b481b5b4a1b5b33313b316d611b5b34353b326d1b3e1b5b3f316c1b5b3f323030346c"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := parseScreen(t, test.input)
			got := hex.EncodeToString(s.StateFormatted())
			if got != test.want {
				t.Fatalf("formatted state:\n got %s\nwant %s", got, test.want)
			}
		})
	}
}

// The native oracle panics in Screen::text when a width shrink leaves half a
// wide cell at the last column and another character overwrites that column.
func TestExpectedDivergenceOverwritingClippedWideCell(t *testing.T) {
	// NOT PORTED (#6938) GO2-19: Keep the Go terminal live on the native panic.
	screen := parseScreen(t, "2 8 1b5b313b3748e7958c 2,7 1b5b313b374878")
	cell, _ := screen.Cell(0, 6)
	row, col := screen.Cursor()
	if cell != (Cell{Text: "x"}) || screen.Contents() != "      x" || row != 0 || col != 7 {
		t.Fatalf("clipped wide cell replacement: %s", describeScreen(screen))
	}
}

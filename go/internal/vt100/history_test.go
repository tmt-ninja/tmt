package vt100

import (
	"fmt"
	"strings"
	"testing"
)

func numbered(first, last int) []byte {
	var out strings.Builder
	for line := first; line <= last; line++ {
		fmt.Fprintf(&out, "line %d\r\n", line)
	}
	return []byte(out.String())
}

func lineText(t *testing.T, screen *Screen, number int) string {
	t.Helper()
	cells, ok := screen.Line(number)
	if !ok {
		t.Fatalf("line %d is not kept", number)
	}
	var out strings.Builder
	for _, cell := range cells {
		out.WriteString(cell.Text)
	}
	return out.String()
}

func TestLinesThatScrollOffAreKeptUpToTheLimitUnderOneNumber(t *testing.T) {
	parser := New(3, 10)
	screen := parser.Screen()
	screen.KeepHistory(4)
	parser.Feed(numbered(1, 5))
	if kept, top := screen.History(); kept != 3 || top != 3 {
		t.Fatalf("kept %d, top %d", kept, top)
	}
	if got := lineText(t, screen, 1); got != "line 2" {
		t.Fatalf("line 1 = %q", got)
	}
	parser.Feed(numbered(6, 9))
	if kept, top := screen.History(); kept != 4 || top != 7 {
		t.Fatalf("kept %d, top %d", kept, top)
	}
	live, _ := screen.Line(8)
	before := live[0]
	parser.Feed([]byte("\x1b[2;1Hother\x1b[3;1H"))
	if live[0] != before {
		t.Fatal("output changed a line already read")
	}
	if _, ok := screen.Line(1); ok {
		t.Fatal("a line past the limit is still kept")
	}
	if got := lineText(t, screen, 3) + "," + lineText(t, screen, 7); got != "line 4,line 8" {
		t.Fatalf("lines = %q", got)
	}
}

// A smaller window keeps the lines at the cursor, which a program that does
// not draw again never writes twice; the oldest lines move into the history.
func TestASmallerScreenKeepsTheNewestLines(t *testing.T) {
	parser := New(6, 10)
	screen := parser.Screen()
	screen.KeepHistory(10)
	parser.Feed(numbered(1, 8))
	parser.Feed([]byte("prompt"))
	check := func(contents string, wantTop, wantRow int) {
		t.Helper()
		_, top := screen.History()
		if row, col := screen.Cursor(); screen.Contents() != contents || top != wantTop || int(row) != wantRow || col != 6 {
			t.Fatalf("contents %q, top %d, cursor %d,%d", screen.Contents(), top, row, col)
		}
	}
	check("line 4\nline 5\nline 6\nline 7\nline 8\nprompt", 3, 5)
	screen.Resize(3, 10)
	check("line 7\nline 8\nprompt", 6, 2)
	if got := lineText(t, screen, 3) + "," + lineText(t, screen, 5); got != "line 4,line 6" {
		t.Fatalf("lines = %q", got)
	}
	screen.Resize(6, 10)
	check("line 7\nline 8\nprompt", 6, 2)
	// Empty rows below the cursor go first.
	screen.Resize(4, 10)
	check("line 7\nline 8\nprompt", 6, 2)

	// The alternate screen keeps its cursor line too, and leaves no history.
	parser.Feed([]byte("\x1b[?1049h\x1b[2J\x1b[1;1Htop\x1b[4;1Hstatus"))
	screen.Resize(2, 10)
	if got := screen.Contents(); got != "\nstatus" {
		t.Fatalf("alternate screen %q", got)
	}
	parser.Feed([]byte("\x1b[?1049l"))
	check("line 8\nprompt", 7, 1)
}

func TestOnlyTheNormalScreensTopFeedsHistory(t *testing.T) {
	parser := New(3, 10)
	screen := parser.Screen()
	screen.KeepHistory(10)
	parser.Feed([]byte("\x1b[?1049h"))
	parser.Feed(numbered(1, 9))
	if kept, _ := screen.History(); kept != 0 {
		t.Fatalf("the alternate screen kept %d", kept)
	}
	parser.Feed([]byte("\x1b[?1049l\x1b[2;3r\x1b[3;1H\n\n\n"))
	if kept, top := screen.History(); kept != 0 || top != 0 {
		t.Fatalf("a region below the top kept %d, top %d", kept, top)
	}
	parser.Feed([]byte("\x1b[r\x1b[3;1H"))
	parser.Feed(numbered(1, 2))
	if kept, _ := screen.History(); kept != 2 {
		t.Fatalf("kept %d", kept)
	}
	parser.Feed([]byte("\x1b[3J"))
	if kept, top := screen.History(); kept != 0 || top != 2 {
		t.Fatalf("erase saved lines left %d, top %d", kept, top)
	}
	quiet := New(2, 10)
	quiet.Feed(numbered(1, 9))
	if kept, _ := quiet.Screen().History(); kept != 0 {
		t.Fatal("history is kept without being asked for")
	}
}

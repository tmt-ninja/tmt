package vt100

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// The golden state lines are from a private probe linked to the workspace's
// pinned vt100 0.16.2. They record dimensions, cursor, modes, plain contents
// and every nonempty, styled or wide cell.
func TestNativeScreenState(t *testing.T) {
	for _, test := range nativeCases {
		t.Run(test.name, func(t *testing.T) {
			got := screenState(t, test.input)
			if got != test.want {
				t.Fatalf("screen state:\n got %s\nwant %s", got, test.want)
			}
		})
	}
}

func screenState(t *testing.T, input string) string {
	t.Helper()
	return describeScreen(parseScreen(t, input))
}

func parseScreen(t *testing.T, input string) *Screen {
	t.Helper()
	fields := strings.Fields(input)
	dimension := func(raw string) uint16 {
		t.Helper()
		value, err := strconv.ParseUint(raw, 10, 16)
		if err != nil {
			t.Fatal(err)
		}
		return uint16(value)
	}
	parser := New(dimension(fields[0]), dimension(fields[1]))
	for _, op := range fields[2:] {
		if rows, cols, resize := strings.Cut(op, ","); resize {
			parser.Screen().Resize(dimension(rows), dimension(cols))
			continue
		}
		data, err := hex.DecodeString(op)
		if err != nil {
			t.Fatal(err)
		}
		parser.Feed(data)
	}
	return parser.Screen()
}

func describeScreen(s *Screen) string {
	var out strings.Builder
	rows, cols := s.Size()
	r, c := s.Cursor()
	m := s.Modes()
	flag := func(on bool) int {
		if on {
			return 1
		}
		return 0
	}
	fmt.Fprintf(&out, "%d,%d %d,%d %d %d %d %d %d %d,%d %x", rows, cols, r, c,
		flag(m.ApplicationCursor), flag(m.ApplicationKeypad), flag(m.BracketedPaste),
		flag(m.AlternateScreen), flag(m.HideCursor), m.Mouse, m.MouseEncoding, s.Contents())
	paint := func(color Color) string {
		switch color.Kind {
		case ColorIndexed:
			return fmt.Sprintf("i%d", color.Index)
		case ColorRGB:
			return fmt.Sprintf("r%d,%d,%d", color.Red, color.Green, color.Blue)
		default:
			return "-"
		}
	}
	for row := range rows {
		for col := range cols {
			cell, _ := s.Cell(row, col)
			if cell == (Cell{}) {
				continue
			}
			a := cell.Attributes
			flags := flag(a.Bold) | flag(a.Dim)<<1 | flag(a.Italic)<<2 | flag(a.Underline)<<3 |
				flag(a.Inverse)<<4 | flag(cell.Wide)<<5 | flag(cell.Continuation)<<6
			fmt.Fprintf(&out, "|%d,%d:%s:%s:%d:%x", row, col, paint(a.Foreground), paint(a.Background), flags, cell.Text)
		}
	}
	return out.String()
}

var nativeCases = []struct{ name, input, want string }{
	{"snapshotThenOutput", "4 20 1b5b313b33316d7265641b5b306d20706c61696e0d0a7365636f6e64 1b5b333b31487468697264", "4,20 2,5 0 0 0 0 0 0,0 72656420706c61696e0a7365636f6e640a7468697264|0,0:i1:-:1:72|0,1:i1:-:1:65|0,2:i1:-:1:64|0,3:-:-:0:20|0,4:-:-:0:70|0,5:-:-:0:6c|0,6:-:-:0:61|0,7:-:-:0:69|0,8:-:-:0:6e|1,0:-:-:0:73|1,1:-:-:0:65|1,2:-:-:0:63|1,3:-:-:0:6f|1,4:-:-:0:6e|1,5:-:-:0:64|2,0:-:-:0:74|2,1:-:-:0:68|2,2:-:-:0:69|2,3:-:-:0:72|2,4:-:-:0:64"},
	{"indexedAndRGB", "1 8 1b5b33383b353b3230306d611b5b34383b323b313b323b336d62", "1,8 0,2 0 0 0 0 0 0,0 6162|0,0:i200:-:0:61|0,1:i200:r1,2,3:0:62"},
	{"cursorVisibility", "2 8 781b5b3f32356c", "2,8 0,1 0 0 0 0 1 0,0 78|0,0:-:-:0:78"},
	{"hiddenCaret", "2 8 781b5b3f32356c1b5b323b3448", "2,8 1,3 0 0 0 0 1 0,0 78|0,0:-:-:0:78"},
	{"shownCaret", "2 8 781b5b3f32356c1b5b323b34481b5b3f323568", "2,8 1,3 0 0 0 0 0 0,0 78|0,0:-:-:0:78"},
	{"wideOccupancy", "1 8 e7958c61", "1,8 0,3 0 0 0 0 0 0,0 e7958c61|0,0:-:-:32:e7958c|0,1:-:-:64:|0,2:-:-:0:61"},
	{"resizedWrap", "2 10 616263 3,4 0d0a6c6f6e67657374", "3,4 2,3 0 0 0 0 0 0,0 6162630a6c6f6e67657374|0,0:-:-:0:61|0,1:-:-:0:62|0,2:-:-:0:63|1,0:-:-:0:6c|1,1:-:-:0:6f|1,2:-:-:0:6e|1,3:-:-:0:67|2,0:-:-:0:65|2,1:-:-:0:73|2,2:-:-:0:74"},
	{"nonzeroGrid", "0 0", "1,1 0,0 0 0 0 0 0 0,0 "},
	{"inputModes", "2 8 1b5b3f31303439681b5b3f31681b3d1b5b3f32303034681b5b3f31303032681b5b3f3130303668", "2,8 0,0 1 1 1 1 0 3,2 "},
	{"alternateScreen", "2 10 6e6f726d616c1b5b3f31303439681b5b48616c74", "2,10 0,3 0 0 0 1 0 0,0 616c74|0,0:-:-:0:61|0,1:-:-:0:6c|0,2:-:-:0:74"},
	{"restoredNormal", "2 10 6e6f726d616c1b5b3f31303439681b5b48616c741b5b3f313034396c", "2,10 0,6 0 0 0 0 0 0,0 6e6f726d616c|0,0:-:-:0:6e|0,1:-:-:0:6f|0,2:-:-:0:72|0,3:-:-:0:6d|0,4:-:-:0:61|0,5:-:-:0:6c"},
	{"unicode16AndCombining", "2 12 f09faba92041cc81e7958ccc88", "2,12 0,6 0 0 0 0 0 0,0 f09faba92041cc81e7958ccc88|0,0:-:-:32:f09faba9|0,1:-:-:64:|0,2:-:-:0:20|0,3:-:-:0:41cc81|0,4:-:-:32:e7958ccc88|0,5:-:-:64:"},
	{"discardedTerminalStrings", "2 8 611b5d35323b633b69676e6f726564071b502b716e6f1b5c6263", "2,8 0,3 0 0 0 0 0 0,0 616263|0,0:-:-:0:61|0,1:-:-:0:62|0,2:-:-:0:63"},
	{"malformedSequences", "2 8 1b5b323f32356c1b5b363a383b3448411b5b33383b353b3939396d42", "2,8 1,5 0 0 0 0 0 0,0 0a2020204142|1,3:-:-:0:41|1,4:-:-:0:42"},
	{"splitUTF8KeepsNativeConsumption", "2 8 65cc 8165cc81", "2,8 0,1 0 0 0 0 0 0,0 65cc81cc81|0,0:-:-:0:65cc81cc81"},
	{"resizeUnwraps", "2 4 6162636465 2,4", "2,4 1,1 0 0 0 0 0 0,0 616263640a65|0,0:-:-:0:61|0,1:-:-:0:62|0,2:-:-:0:63|0,3:-:-:0:64|1,0:-:-:0:65"},
	{"reverseIndex", "4 8 66697273740d0a7365636f6e640d0a74686972640d0a666f757274681b5b323b33721b4d", "4,8 1,0 0 0 0 0 0 0,0 66697273740a0a7365636f6e640a666f75727468|0,0:-:-:0:66|0,1:-:-:0:69|0,2:-:-:0:72|0,3:-:-:0:73|0,4:-:-:0:74|2,0:-:-:0:73|2,1:-:-:0:65|2,2:-:-:0:63|2,3:-:-:0:6f|2,4:-:-:0:6e|2,5:-:-:0:64|3,0:-:-:0:66|3,1:-:-:0:6f|3,2:-:-:0:75|3,3:-:-:0:72|3,4:-:-:0:74|3,5:-:-:0:68"},
	{"scrollRegionAndOrigin", "5 8 66697273740d0a7365636f6e640d0a74686972640d0a666f757274680d0a66696674681b5b323b34721b5b3f36681b5b333b3248580a59", "5,8 3,3 0 0 0 0 0 0,0 66697273740a74686972640a6658757274680a2020590a6669667468|0,0:-:-:0:66|0,1:-:-:0:69|0,2:-:-:0:72|0,3:-:-:0:73|0,4:-:-:0:74|1,0:-:-:0:74|1,1:-:-:0:68|1,2:-:-:0:69|1,3:-:-:0:72|1,4:-:-:0:64|2,0:-:-:0:66|2,1:-:-:0:58|2,2:-:-:0:75|2,3:-:-:0:72|2,4:-:-:0:74|2,5:-:-:0:68|3,2:-:-:0:59|4,0:-:-:0:66|4,1:-:-:0:69|4,2:-:-:0:66|4,3:-:-:0:74|4,4:-:-:0:68"},
	{"lineInsertAndDelete", "4 7 6f6e650d0a74776f0d0a74687265650d0a666f75721b5b323b31481b5b4c1b5b333b31481b5b4d", "4,7 2,0 0 0 0 0 0 0,0 6f6e650a0a7468726565|0,0:-:-:0:6f|0,1:-:-:0:6e|0,2:-:-:0:65|2,0:-:-:0:74|2,1:-:-:0:68|2,2:-:-:0:72|2,3:-:-:0:65|2,4:-:-:0:65"},
	{"insertThenDelete", "3 8 41e7958c4243 1b5b313b33481b5b32401b5b313b34481b5b3250", "3,8 0,3 0 0 0 0 0 0,0 41e7958c4243|0,0:-:-:0:41|0,1:-:-:32:e7958c|0,2:-:-:64:|0,3:-:-:0:42|0,4:-:-:0:43"},
	{"screenEraseBackward", "4 8 66697273740d0a7365636f6e640d0a74686972641b5b323b33481b5b34346d1b5b3f314a", "4,8 1,2 0 0 0 0 0 0,0 0a2020206f6e640a7468697264|0,0:-:i4:0:|0,1:-:i4:0:|0,2:-:i4:0:|0,3:-:i4:0:|0,4:-:i4:0:|0,5:-:i4:0:|0,6:-:i4:0:|0,7:-:i4:0:|1,0:-:i4:0:|1,1:-:i4:0:|1,2:-:i4:0:|1,3:-:-:0:6f|1,4:-:-:0:6e|1,5:-:-:0:64|2,0:-:-:0:74|2,1:-:-:0:68|2,2:-:-:0:69|2,3:-:-:0:72|2,4:-:-:0:64"},
	{"screenEraseForward", "4 8 66697273740d0a7365636f6e640d0a74686972641b5b323b33481b5b34346d1b5b4a", "4,8 1,2 0 0 0 0 0 0,0 66697273740a7365|0,0:-:-:0:66|0,1:-:-:0:69|0,2:-:-:0:72|0,3:-:-:0:73|0,4:-:-:0:74|1,0:-:-:0:73|1,1:-:-:0:65|1,2:-:i4:0:|1,3:-:i4:0:|1,4:-:i4:0:|1,5:-:i4:0:|1,6:-:i4:0:|1,7:-:i4:0:|2,0:-:i4:0:|2,1:-:i4:0:|2,2:-:i4:0:|2,3:-:i4:0:|2,4:-:i4:0:|2,5:-:i4:0:|2,6:-:i4:0:|2,7:-:i4:0:|3,0:-:i4:0:|3,1:-:i4:0:|3,2:-:i4:0:|3,3:-:i4:0:|3,4:-:i4:0:|3,5:-:i4:0:|3,6:-:i4:0:|3,7:-:i4:0:"},
	{"eraseWideAndStyledBlanks", "4 8 41e7958c42 1b5b313b33481b5b34346d1b5b58", "4,8 0,2 0 0 0 0 0 0,0 41202042|0,0:-:-:0:41|0,2:-:i4:0:|0,3:-:-:0:42"},
}

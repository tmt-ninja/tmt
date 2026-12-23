//go:build darwin || linux

package pty

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// outerTerminal is the user's terminal: a screen with history, on which an
// attach paints. Erasing the whole screen moves it into history first, as
// tmux and other terminals do.
type outerTerminal struct{ *vt100.Parser }

func newOuterTerminal(rows, cols uint16) outerTerminal {
	parser := vt100.New(rows, cols)
	parser.Screen().KeepHistory(1000)
	return outerTerminal{parser}
}

func (o outerTerminal) Write(data []byte) (int, error) {
	if !o.Screen().Modes().AlternateScreen && !bytes.Contains(data, []byte("\x1b[?1049h")) && (bytes.Contains(data, []byte("\x1b[2J")) || bytes.Contains(data, []byte("\x1b[3J"))) {
		return 0, fmt.Errorf("the attach erased a whole screen: %q", data)
	}
	o.Feed(data)
	return len(data), nil
}

// lines is the history and then the screen, blank lines left out.
func (o outerTerminal) lines() []string {
	kept, top := o.Screen().History()
	var lines []string
	for number := top - kept; ; number++ {
		cells, ok := o.Screen().Line(number)
		if !ok {
			return lines
		}
		var text strings.Builder
		for _, cell := range cells {
			text.WriteString(cell.Text)
		}
		if line := strings.TrimSpace(text.String()); line != "" {
			lines = append(lines, line)
		}
	}
}

func TestAttachKeepsTheShellAndTheMembersLinesInTheOuterHistory(t *testing.T) {
	outer := newOuterTerminal(4, 20)
	outer.Feed([]byte("shell 1\r\nshell 2\r\nshell 3"))
	size := ptyprotocol.Size{Cols: 20, Rows: 4}
	screen := attachScreen{local: size, outstanding: true}
	requests := 0
	frame := func(message ptyprotocol.ServerMessage) {
		t.Helper()
		if err := screen.frame(message, outer, func(ptyprotocol.ClientMessage) error { requests++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	output := func(text string) {
		t.Helper()
		frame(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerOutput, Data: []byte(text)})
	}
	snapshot := func(text string) {
		t.Helper()
		frame(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotStart})
		frame(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotData, Data: []byte(text)})
		frame(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotEnd, Size: size})
	}
	expect := func(when string, want ...string) {
		t.Helper()
		if got := outer.lines(); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%s: %q, want %q", when, got, want)
		}
	}
	_, err := withAttachScreen(outer, 4, func() (AttachEnd, error) {
		expect("before the first paint", "shell 1", "shell 2", "shell 3")
		snapshot("m1\r\nm2\r\nm3")
		expect("after the snapshot", "shell 1", "shell 2", "shell 3", "m1", "m2", "m3")
		output("\r\nm4\r\nm5")
		expect("output scrolls into history", "shell 1", "shell 2", "shell 3", "m1", "m2", "m3", "m4", "m5")
		// Another client's size, then this one's again: repaints, no copies.
		for range 3 {
			frame(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerResized, Size: ptyprotocol.Size{Cols: 9, Rows: 3}})
			frame(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerResized, Size: size})
			snapshot("m2\r\nm3\r\nm4\r\nm5")
		}
		if requests != 3 {
			t.Fatalf("%d snapshots requested, want 3", requests)
		}
		expect("repaints leave no copies", "shell 1", "shell 2", "shell 3", "m1", "m2", "m3", "m4", "m5")
		// A full-screen program switches there and back without a repaint.
		output("\x1b[?1049h\x1b[Hfull screen\x1b[2J")
		if !outer.Screen().Modes().AlternateScreen {
			t.Fatal("the alternate screen did not reach the outer terminal")
		}
		output("\x1b[?1049l")
		if requests != 3 {
			t.Fatal("a followed switch asked for a repaint")
		}
		expect("the normal screen is back", "shell 1", "shell 2", "shell 3", "m1", "m2", "m3", "m4", "m5")
		// One that was already there when the attach painted leaves a screen
		// the outer terminal never saw.
		snapshot("\x1b[?1049hfull screen")
		output("\x1b[?1049l")
		if requests != 4 {
			t.Fatal("leaving an unseen normal screen asked for no repaint")
		}
		snapshot("m2\r\nm3\r\nm4\r\nm5")
		output("\x1b[3J\x1b[?2004h\x1b[?1002h\x1b[?25l\x1b[2;3r")
		return AttachEnd{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	expect("after the detach", "shell 1", "shell 2", "shell 3", "m1", "m2", "m3", "m4", "m5")
	if modes := outer.Screen().Modes(); modes != (vt100.Modes{}) {
		t.Fatalf("modes left behind: %+v", modes)
	}
	if row, col := outer.Screen().Cursor(); row != 3 || col != 0 {
		t.Fatalf("cursor at %d,%d, want a fresh last line", row, col)
	}
	if cell, _ := outer.Screen().Cell(3, 0); cell.Text != "" {
		t.Fatalf("the shell's line is not empty: %q", cell.Text)
	}
}

func TestDetachKeyIsFoundInEveryKeyboardMode(t *testing.T) {
	for input, want := range map[string]int{
		"ab\x1cc": 2, "ab": -1,
		"a\x1b[92;5u": 1, "\x1b[92;5:1u": 0, "\x1b[92:124;5u": 0, "\x1b[92;69u": 0, "\x1b[92;133u": 0,
		"\x1b[27;5;92~": 0, "\x1b[92;5u\x1c": 0, "\x1c\x1b[92;5u": 0,
		"\x1b[92;5:3u": -1, "\x1b[92;6u": -1, "\x1b[92;9u": -1, "\x1b[99;5u": -1, "\x1b[27;2;13~": -1,
	} {
		if got := detachKey([]byte(input)); got != want {
			t.Errorf("%q: %d, want %d", input, got, want)
		}
	}
}

func TestDetachKeyIsFoundWhenItArrivesInTwoReads(t *testing.T) {
	read := func(parts ...string) (string, bool) {
		t.Helper()
		next := func(into []byte) (int, bool, error) {
			n := copy(into, parts[0])
			parts = parts[1:]
			return n, false, nil
		}
		data, detach, err := readAttachInput(make([]byte, 64), next, func() (bool, error) { return len(parts) > 0, nil })
		if err != nil || len(parts) != 0 {
			t.Fatalf("%q left unread, %v", parts, err)
		}
		return string(data), detach
	}
	for _, key := range []string{"\x1b[92;5u", "\x1b[27;5;92~", "\x1b[92:124;5:1u"} {
		for cut := 1; cut < len(key); cut++ {
			if got, detach := read("ab"+key[:cut], key[cut:]+"c"); got != "ab" || !detach {
				t.Errorf("%q cut at %d: sent %q, detach %v", key, cut, got, detach)
			}
		}
	}
	for _, typed := range [][]string{{"\x1b"}, {"a\x1b["}, {"\x1b[92;", "6u"}, {"\x1b", "[A"}, {"\x1b[9", "2;5", ":3u"}} {
		if got, detach := read(typed...); got != strings.Join(typed, "") || detach {
			t.Errorf("%q: sent %q, detach %v", typed, got, detach)
		}
	}
}

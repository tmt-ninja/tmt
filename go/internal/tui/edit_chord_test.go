package tui

import "testing"

func decoded(t *testing.T, bytes string) KeyEvent {
	t.Helper()
	event, used, ok := DecodeInputEvent([]byte(bytes))
	if !ok || used != len(bytes) || event.Kind != EventKey {
		t.Fatalf("%q decoded to %+v, %d, %v", bytes, event, used, ok)
	}
	return event.Key
}

func press(t *testing.T, editor *Editor, bytes string) EditResult {
	t.Helper()
	key := decoded(t, bytes)
	if chord, ok := EditChord(key); ok {
		editor.Key(chord, 40, 100)
		return *chord.Edit
	}
	editor.Key(key, 40, 100)
	return EditResult{}
}

func TestCursorKeysKeepCmdAndTheEventType(t *testing.T) {
	for bytes, want := range map[string]KeyEvent{
		"\x1b[1;10D":   {Code: KeyCode{Kind: KeyLeft}, Modifiers: KeyModShift | KeyModSuper},
		"\x1b[1;9C":    {Code: KeyCode{Kind: KeyRight}, Modifiers: KeyModSuper},
		"\x1b[1;2:1D":  {Code: KeyCode{Kind: KeyLeft}, Modifiers: KeyModShift},
		"\x1b[5;2:2~":  {Code: KeyCode{Kind: KeyPageUp}, Modifiers: KeyModShift, Kind: KeyRepeat},
		"\x1b[1;1:3A":  {Code: KeyCode{Kind: KeyUp}, Kind: KeyRelease},
		"\x1b[1;130H":  {Code: KeyCode{Kind: KeyHome}, Modifiers: KeyModShift},
		"\x1b[3;5;97~": {Code: KeyCode{Kind: KeyDelete}, Modifiers: KeyModControl},
	} {
		if got := decoded(t, bytes); got != want {
			t.Errorf("%q = %+v, want %+v", bytes, got, want)
		}
	}
}

func TestEditorAnswersTheClipboardChords(t *testing.T) {
	editor := NewEditor("alpha beta")
	if got := press(t, &editor, "\x03"); got.Taken {
		t.Fatalf("copy without a selection was taken: %+v", got)
	}
	// Cmd+Shift+Left reaches the line start.
	press(t, &editor, "\x1b[1;10D")
	if got := press(t, &editor, "\x03"); !got.Taken || got.Copied != "alpha beta" || editor.String() != "alpha beta" {
		t.Fatalf("copy = %+v, %q", got, editor.String())
	}
	if got := press(t, &editor, "\x18"); !got.Taken || got.Copied != "alpha beta" || !editor.IsEmpty() {
		t.Fatalf("cut = %+v, %q", got, editor.String())
	}
	if got := press(t, &editor, "\x16"); !got.Taken || !got.Paste {
		t.Fatalf("paste = %+v", got)
	}
	// Ctrl-A stays the line start: typing after it replaces nothing.
	editor = NewEditor("one")
	press(t, &editor, "\x01")
	press(t, &editor, "x")
	if editor.String() != "xone" {
		t.Fatalf("Ctrl-A then x = %q", editor.String())
	}
	// tmux hands Cmd+A on as Alt+A.
	if got := press(t, &editor, "\x1ba"); !got.Taken || editor.Selection() != (ByteRange{0, 4}) {
		t.Fatalf("select all = %+v, %+v", got, editor.Selection())
	}
}

func TestSelectAtTakesTheWordTheLineAndAWholeFold(t *testing.T) {
	editor := NewEditor("say 你好, big_word\nnext")
	picked := func(row, column, count int) string {
		editor.SelectAt(40, row, column, count)
		r := editor.Selection()
		return editor.String()[r.Start:r.End]
	}
	for _, each := range []struct {
		row, column, count int
		want               string
	}{{0, 5, 1, ""}, {0, 5, 2, "你好"}, {0, 12, 2, "big_word"}, {0, 8, 2, ","}, {0, 3, 2, ""}, {0, 12, 3, "say 你好, big_word"}, {1, 1, 3, "next"}} {
		if got := picked(each.row, each.column, each.count); got != each.want {
			t.Errorf("%+v picked %q", each, got)
		}
	}
	editor = NewEditor("a ")
	editor.InsertFolded("pasted text", "[Pasted 1 line]", 100)
	if got := picked(0, 6, 2); got != "pasted text" {
		t.Errorf("fold picked %q", got)
	}
}

func TestTerminalKeyBytesNeverTypeACmdLetter(t *testing.T) {
	screen := NewTerminalScreen(4, 2)
	for _, letter := range "cvxa" {
		if got := TerminalKeyBytes(NewKeyEvent(CharKey(letter), KeyModSuper), screen.Modes()); got != nil {
			t.Errorf("Cmd+%c typed %q", letter, got)
		}
	}
	if got := string(TerminalKeyBytes(decoded(t, "\x1b[1;10D"), screen.Modes())); got != "\x1b[1;10D" {
		t.Errorf("Cmd+Shift+Left = %q", got)
	}
}

func TestTerminalMouseBytesFollowTheProgramsMode(t *testing.T) {
	mode := func(setup string) *TerminalScreen {
		return TerminalScreenFromSnapshot(20, 5, []byte(setup))
	}
	down, up := MouseEvent{Kind: MouseDown}, MouseEvent{Kind: MouseUp}
	for _, each := range []struct {
		setup string
		event MouseEvent
		want  string
	}{
		{"\x1b[?1002h\x1b[?1006h", down, "\x1b[<0;3;2M"},
		{"\x1b[?1002h\x1b[?1006h", up, "\x1b[<0;3;2m"},
		{"\x1b[?1002h\x1b[?1006h", MouseEvent{Kind: MouseDrag}, "\x1b[<32;3;2M"},
		{"\x1b[?1002h\x1b[?1006h", MouseEvent{Kind: MouseDown, Button: MouseRight, Modifiers: KeyModControl}, "\x1b[<18;3;2M"},
		{"\x1b[?1002h\x1b[?1006h", MouseEvent{Kind: MouseMoved}, ""},
		{"\x1b[?1003h\x1b[?1006h", MouseEvent{Kind: MouseMoved}, "\x1b[<35;3;2M"},
		{"\x1b[?1000h", MouseEvent{Kind: MouseDrag}, ""},
		{"\x1b[?1000h", up, "\x1b[M##\""},
		{"\x1b[?9h", down, "\x1b[M #\""},
		{"\x1b[?9h", up, ""},
		{"", down, ""},
	} {
		if got := string(TerminalMouseBytes(each.event, 2, 1, mode(each.setup).Modes())); got != each.want {
			t.Errorf("%q %+v = %q, want %q", each.setup, each.event, got, each.want)
		}
	}
}

func TestAScrolledViewKeepsItsLinesWhileOutputArrives(t *testing.T) {
	screen := NewTerminalScreen(10, 2)
	screen.KeepHistory(50)
	screen.Feed([]byte("1\r\n2\r\n3\r\n4\r\n5"))
	screen.Scroll(2)
	frame := screen.Frame()
	if frame.Scrolled != 2 || frame.RowText(0) != "2" || frame.Cursor != nil || frame.Caret != nil {
		t.Fatalf("scrolled frame = %d %q %v", frame.Scrolled, frame.RowText(0), frame.Cursor)
	}
	screen.Feed([]byte("\r\n6"))
	if kept := screen.Frame(); kept.RowText(0) != "2" || kept.Scrolled != 3 || kept.Top != frame.Top {
		t.Fatalf("output moved the view: %q, %d", kept.RowText(0), kept.Scrolled)
	}
	screen.Scroll(1 << 30)
	if top := screen.Frame(); top.RowText(0) != "1" || top.Scrolled != 4 {
		t.Fatalf("oldest = %q, %d", top.RowText(0), top.Scrolled)
	}
	screen.Scroll(-1 << 30)
	if live := screen.Frame(); live.Scrolled != 0 || live.RowText(1) != "6" || live.Cursor == nil {
		t.Fatalf("live = %q, %d", live.RowText(1), live.Scrolled)
	}
}

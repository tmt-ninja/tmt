package tui

import (
	"bytes"
	"testing"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// The subtest names are the matching cases in native terminal/tests.rs.
func TestTerminalFrameNativeCases(t *testing.T) {
	t.Run("a_snapshot_then_output_reads_as_the_screen_with_its_attributes", func(t *testing.T) {
		screen := TerminalScreenFromSnapshot(20, 4, []byte("\x1b[1;31mred\x1b[0m plain\r\nsecond"))
		screen.Feed([]byte("\x1b[3;1Hthird"))
		frame := screen.Frame()
		if frame.Cols != 20 || frame.Rows != 4 || frame.RowText(0) != "red plain" ||
			frame.RowText(1) != "second" || frame.RowText(2) != "third" {
			t.Fatalf("screen text: %q / %q / %q", frame.RowText(0), frame.RowText(1), frame.RowText(2))
		}
		red, _ := frame.Cell(0, 0)
		plain, _ := frame.Cell(4, 0)
		if !red.Attributes.Bold || red.Attributes.Foreground != (vt100.Color{Kind: vt100.ColorIndexed, Index: 1}) ||
			plain.Attributes != (vt100.Attributes{}) || !terminalPointEqual(frame.Cursor, 5, 2) {
			t.Fatalf("red %+v, plain %+v, cursor %+v", red, plain, frame.Cursor)
		}
	})
	t.Run("colours_come_through_as_palette_and_true_colour", func(t *testing.T) {
		frame := TerminalScreenFromSnapshot(8, 1, []byte("\x1b[38;5;200ma\x1b[48;2;1;2;3mb")).Frame()
		a, _ := frame.Cell(0, 0)
		b, _ := frame.Cell(1, 0)
		if a.Attributes.Foreground != (vt100.Color{Kind: vt100.ColorIndexed, Index: 200}) ||
			b.Attributes.Background != (vt100.Color{Kind: vt100.ColorRGB, Red: 1, Green: 2, Blue: 3}) {
			t.Fatalf("terminal colors: %+v / %+v", a, b)
		}
	})
	t.Run("the_cursor_is_hidden_when_the_program_hides_it", func(t *testing.T) {
		screen := TerminalScreenFromSnapshot(8, 2, []byte("x"))
		if screen.Frame().Cursor == nil {
			t.Fatal("initial cursor missing")
		}
		screen.Feed([]byte("\x1b[?25l"))
		if screen.Frame().Cursor != nil {
			t.Fatal("hidden cursor remains visible")
		}
	})
	t.Run("the_caret_stays_where_a_hidden_cursor_is_parked", func(t *testing.T) {
		screen := TerminalScreenFromSnapshot(8, 2, []byte("x"))
		if !terminalPointEqual(screen.Frame().Caret, 1, 0) {
			t.Fatal("initial caret not after x")
		}
		screen.Feed([]byte("\x1b[?25l\x1b[2;4H"))
		frame := screen.Frame()
		if frame.Cursor != nil || !terminalPointEqual(frame.Caret, 3, 1) {
			t.Fatalf("hidden cursor %+v with caret %+v", frame.Cursor, frame.Caret)
		}
		screen.Feed([]byte("\x1b[?25h"))
		if !terminalPointEqual(screen.Frame().Cursor, 3, 1) {
			t.Fatal("cursor did not reappear at the caret")
		}
	})
	t.Run("a_wide_character_takes_two_columns", func(t *testing.T) {
		frame := TerminalScreenFromSnapshot(8, 1, []byte("界a")).Frame()
		wide, _ := frame.Cell(0, 0)
		continuation, _ := frame.Cell(1, 0)
		next, _ := frame.Cell(2, 0)
		if !wide.Wide || !continuation.Continuation || next.Text != "a" || frame.RowText(0) != "界a" {
			t.Fatalf("wide terminal cells: %+v / %+v / %+v", wide, continuation, next)
		}
	})
	t.Run("a_resize_lays_later_output_out_at_the_new_size", func(t *testing.T) {
		screen := TerminalScreenFromSnapshot(10, 2, []byte("abc"))
		screen.Resize(4, 3)
		if cols, rows := screen.Size(); cols != 4 || rows != 3 {
			t.Fatalf("resized to %d by %d", cols, rows)
		}
		screen.Feed([]byte("\r\nlongest"))
		frame := screen.Frame()
		if frame.Cols != 4 || frame.Rows != 3 || len(frame.Cells) != 12 ||
			frame.RowText(0) != "abc" || frame.RowText(1) != "long" || frame.RowText(2) != "est" {
			t.Fatalf("resized frame: %+v", frame)
		}
	})
	t.Run("a_screen_never_has_a_zero_dimension", func(t *testing.T) {
		screen := NewTerminalScreen(0, 0)
		if cols, rows := screen.Size(); cols != 1 || rows != 1 || len(screen.Frame().Cells) != 1 {
			t.Fatalf("initial grid: %d by %d", cols, rows)
		}
	})
	t.Run("the_input_modes_the_program_set_are_published", func(t *testing.T) {
		screen := TerminalScreenFromSnapshot(8, 2, []byte("\x1b[?1049h\x1b[?1h\x1b=\x1b[?2004h\x1b[?1002h\x1b[?1006h"))
		want := vt100.Modes{ApplicationCursor: true, ApplicationKeypad: true, BracketedPaste: true,
			AlternateScreen: true, Mouse: vt100.MouseButtonMotion, MouseEncoding: vt100.MouseSGR}
		if screen.Modes() != want || NewTerminalScreen(8, 2).Modes() != (vt100.Modes{}) {
			t.Fatalf("terminal modes: %+v", screen.Modes())
		}
	})
	t.Run("a_program_on_the_alternate_screen_shows_only_that_screen", func(t *testing.T) {
		screen := TerminalScreenFromSnapshot(10, 2, []byte("normal"))
		screen.Feed([]byte("\x1b[?1049h\x1b[Halt"))
		if got := screen.Frame().RowText(0); got != "alt" {
			t.Fatalf("alternate row = %q", got)
		}
		screen.Feed([]byte("\x1b[?1049l"))
		if got := screen.Frame().RowText(0); got != "normal" {
			t.Fatalf("primary row = %q", got)
		}
	})
}

func terminalPointEqual(point *TerminalPoint, col, row uint16) bool {
	return point != nil && *point == (TerminalPoint{Column: col, Row: row})
}

type terminalKeyCase struct {
	code KeyCode
	mods KeyModifiers
	want string
}

func checkTerminalKeys(t *testing.T, modes vt100.Modes, cases []terminalKeyCase) {
	t.Helper()
	for _, test := range cases {
		got := TerminalKeyBytes(NewKeyEvent(test.code, test.mods), modes)
		if string(got) != test.want || test.want == "" && got != nil {
			t.Errorf("key %+v modifiers %d: got %q, want %q", test.code, test.mods, got, test.want)
		}
	}
}

func TestTerminalInputNativeCases(t *testing.T) {
	none := vt100.Modes{}
	ctrl, alt, shift := KeyModControl, KeyModAlt, KeyModShift
	t.Run("plain_keys_are_their_utf8_and_alt_prefixes_escape", func(t *testing.T) {
		checkTerminalKeys(t, none, []terminalKeyCase{
			{CharKey('a'), 0, "a"}, {CharKey('A'), shift, "A"}, {CharKey('é'), 0, "é"},
			{CharKey('x'), alt, "\x1bx"}, {KeyCode{Kind: KeyEnter}, 0, "\r"}, {KeyCode{Kind: KeyTab}, 0, "\t"},
			{KeyCode{Kind: KeyBackTab}, shift, "\x1b[Z"}, {KeyCode{Kind: KeyBackspace}, 0, "\x7f"},
			{KeyCode{Kind: KeyEsc}, 0, "\x1b"}, {KeyCode{Kind: KeyEsc}, alt, "\x1b\x1b"},
		})
	})
	t.Run("control_keys_are_the_c0_bytes", func(t *testing.T) {
		checkTerminalKeys(t, none, []terminalKeyCase{
			{CharKey('c'), ctrl, "\x03"}, {CharKey('C'), ctrl, "\x03"}, {CharKey('z'), ctrl, "\x1a"},
			{CharKey(' '), ctrl, "\x00"}, {CharKey('['), ctrl, "\x1b"}, {CharKey('\\'), ctrl, "\x1c"},
			{CharKey('4'), ctrl, "\x1c"}, {CharKey('?'), ctrl, "\x7f"}, {CharKey('1'), ctrl, ""},
			{CharKey('c'), ctrl | alt, "\x1b\x03"},
		})
	})
	t.Run("cursor_keys_follow_the_application_cursor_mode_and_carry_modifiers", func(t *testing.T) {
		checkTerminalKeys(t, none, []terminalKeyCase{
			{KeyCode{Kind: KeyUp}, 0, "\x1b[A"}, {KeyCode{Kind: KeyEnd}, 0, "\x1b[F"},
			{KeyCode{Kind: KeyLeft}, shift | alt, "\x1b[1;4D"},
		})
		checkTerminalKeys(t, vt100.Modes{ApplicationCursor: true}, []terminalKeyCase{
			{KeyCode{Kind: KeyUp}, 0, "\x1bOA"}, {KeyCode{Kind: KeyHome}, 0, "\x1bOH"},
			{KeyCode{Kind: KeyRight}, ctrl, "\x1b[1;5C"},
		})
	})
	t.Run("editing_and_function_keys_use_the_xterm_sequences", func(t *testing.T) {
		checkTerminalKeys(t, none, []terminalKeyCase{
			{KeyCode{Kind: KeyInsert}, 0, "\x1b[2~"}, {KeyCode{Kind: KeyDelete}, 0, "\x1b[3~"},
			{KeyCode{Kind: KeyPageUp}, 0, "\x1b[5~"}, {KeyCode{Kind: KeyPageDown}, ctrl, "\x1b[6;5~"},
			{FKey(1), 0, "\x1bOP"}, {FKey(4), 0, "\x1bOS"}, {FKey(2), shift, "\x1b[1;2Q"},
			{FKey(5), 0, "\x1b[15~"}, {FKey(10), 0, "\x1b[21~"}, {FKey(12), alt, "\x1b[24;3~"},
			// The Go event model has no CapsLock discriminant. Verify its
			// equivalent unsupported logical key along with F13.
			{FKey(13), 0, ""}, {KeyCode{Kind: 255}, 0, ""},
		})
	})
	t.Run("a_key_release_sends_nothing_and_a_repeat_sends_again", func(t *testing.T) {
		key := NewKeyEvent(CharKey('a'), 0)
		key.Kind = KeyRelease
		if TerminalKeyBytes(key, none) != nil {
			t.Fatal("release produced bytes")
		}
		key.Kind = KeyRepeat
		if got := string(TerminalKeyBytes(key, none)); got != "a" {
			t.Fatalf("repeat = %q", got)
		}
	})
	t.Run("ctrl_backslash_leaves_in_either_spelling_and_nothing_else_does", func(t *testing.T) {
		for _, ch := range []rune{'\\', '4'} {
			if !IsTerminalLeave(NewKeyEvent(CharKey(ch), ctrl)) || IsTerminalLeave(NewKeyEvent(CharKey(ch), 0)) {
				t.Errorf("incorrect leave recognition for %q", ch)
			}
		}
		if IsTerminalLeave(NewKeyEvent(CharKey('\\'), ctrl|alt)) || IsTerminalLeave(NewKeyEvent(KeyCode{Kind: KeyEsc}, 0)) {
			t.Fatal("Alt Ctrl-backslash or Esc left the terminal")
		}
		key := NewKeyEvent(CharKey('\\'), ctrl)
		key.Kind = KeyRelease
		if IsTerminalLeave(key) {
			t.Fatal("key release left the terminal")
		}
	})
	t.Run("a_paste_is_bracketed_when_the_program_asked_and_cannot_close_itself_early", func(t *testing.T) {
		bracketed := vt100.Modes{BracketedPaste: true}
		for _, test := range []struct {
			text, want string
			modes      vt100.Modes
		}{
			{"a\nb", "\x1b[200~a\nb\x1b[201~", bracketed},
			{"x\x1b[201~y", "\x1b[200~xy\x1b[201~", bracketed},
			{"a\r\nb\nc", "a\rb\rc", none},
		} {
			if got := string(TerminalPasteBytes(test.text, test.modes)); got != test.want {
				t.Errorf("paste = %q, want %q", got, test.want)
			}
		}
	})
	t.Run("the_wheel_reports_to_a_program_with_a_mouse_mode_in_its_own_encoding", func(t *testing.T) {
		sgr := vt100.Modes{Mouse: vt100.MouseAnyMotion, MouseEncoding: vt100.MouseSGR}
		normal := vt100.Modes{Mouse: vt100.MousePressRelease}
		if string(TerminalMouseBytes(MouseEvent{Kind: MouseScrollUp}, 4, 9, sgr)) != "\x1b[<64;5;10M" ||
			string(TerminalMouseBytes(MouseEvent{Kind: MouseScrollDown}, 0, 0, sgr)) != "\x1b[<65;1;1M" ||
			!bytes.Equal(TerminalMouseBytes(MouseEvent{Kind: MouseScrollUp}, 4, 9, normal), []byte{27, '[', 'M', 96, 37, 42}) ||
			TerminalMouseBytes(MouseEvent{Kind: MouseScrollUp}, 300, 0, normal) != nil {
			t.Fatal("wrong SGR or default mouse report")
		}
		wide := vt100.Modes{Mouse: vt100.MouseButtonMotion, MouseEncoding: vt100.MouseUTF8}
		report := TerminalMouseBytes(MouseEvent{Kind: MouseScrollDown}, 300, 0, wide)
		if !bytes.HasPrefix(report, []byte("\x1b[M")) || !utf8.Valid(report[3:]) {
			t.Fatalf("UTF-8 mouse report = %q", report)
		}
	})
	t.Run("without_a_mouse_mode_the_wheel_is_arrows_on_the_alternate_screen_and_nothing_elsewhere", func(t *testing.T) {
		altScreen := vt100.Modes{AlternateScreen: true}
		app := vt100.Modes{AlternateScreen: true, ApplicationCursor: true}
		press := vt100.Modes{AlternateScreen: true, Mouse: vt100.MousePress}
		if string(TerminalMouseBytes(MouseEvent{Kind: MouseScrollUp}, 0, 0, altScreen)) != "\x1b[A\x1b[A\x1b[A" ||
			string(TerminalMouseBytes(MouseEvent{Kind: MouseScrollDown}, 0, 0, app)) != "\x1bOB\x1bOB\x1bOB" ||
			TerminalMouseBytes(MouseEvent{Kind: MouseScrollUp}, 0, 0, none) != nil || TerminalMouseBytes(MouseEvent{Kind: MouseScrollUp}, 0, 0, press) != nil {
			t.Fatal("incorrect alternate-screen wheel fallback")
		}
	})
}

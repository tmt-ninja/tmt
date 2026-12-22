package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// hostedTerminal is a member's terminal framed on the board, at the stream's
// end where a program would be.
type hostedTerminal struct {
	t      *testing.T
	b      *BoardSession
	link   *TerminalLink
	copied string
}

func newHostedTerminal(t *testing.T, snapshot string) *hostedTerminal {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	builtIn(a)
	h := &hostedTerminal{t: t, b: &BoardSession{app: a}, copied: filepath.Join(t.TempDir(), "copied")}
	a.clipboard = []string{"/bin/sh", "-c", "cat > '" + h.copied + "'"}
	a.focus = 0
	a.openMemberFrame(sceneMember)
	a.applyTerminalLocated(sceneMember, located{kind: locatedStream, address: streamAddress{socket: "/private/test.sock", pane: "pty_test"}})
	h.draw()
	h.link = h.b.SyncTerminal()
	h.link.Snapshot(ptyprotocol.Size{Cols: 40, Rows: 10}, []byte(snapshot))
	h.show()
	h.sent()
	return h
}

func (h *hostedTerminal) draw() *tui.Buffer { return h.b.Draw(80, 24) }
func (h *hostedTerminal) show()             { h.b.Apply(h.link.Show()); h.draw() }
func (h *hostedTerminal) output(text string) {
	h.link.Output([]byte(text))
	h.show()
}

// input sends what a terminal sends.
func (h *hostedTerminal) input(bytes string) {
	h.t.Helper()
	event, used, ok := tui.DecodeInputEvent([]byte(bytes))
	if !ok || used != len(bytes) {
		h.t.Fatalf("%q is not one event", bytes)
	}
	h.b.Input(event)
	h.draw()
}

func (h *hostedTerminal) command(letter rune) {
	h.b.Input(tui.KeyInputEvent(tui.CharKey(letter), tui.KeyModSuper))
	h.draw()
}

// mouse is an SGR report at a cell of the program's screen, which starts on
// the frame's second row.
func (h *hostedTerminal) mouse(button, column, row int, final string) {
	h.input(fmt.Sprintf("\x1b[<%d;%d;%d%s", button, column+1, row+2, final))
}

func (h *hostedTerminal) sent() string {
	var out strings.Builder
	for {
		select {
		case message := <-h.link.Writes():
			if message.Tag == ptyprotocol.ClientInput {
				out.Write(message.Data)
			}
		default:
			return out.String()
		}
	}
}

// clipboard runs the queued copy, and is what it wrote.
func (h *hostedTerminal) clipboard() string {
	h.t.Helper()
	_ = os.Remove(h.copied)
	runJobs(h.t, h.b.app, nil)
	raw, _ := os.ReadFile(h.copied)
	return string(raw)
}

func (h *hostedTerminal) screen() *programScreen { return h.b.app.terminal.open.view.screen }

func (h *hostedTerminal) expectView(when string, scrolled int, first string) {
	h.t.Helper()
	if got := h.screen(); got.Scrolled != scrolled || got.RowText(0) != first {
		h.t.Fatalf("%s: %d lines back at %q, want %d at %q", when, got.Scrolled, got.RowText(0), scrolled, first)
	}
}

func outputLines(first, last int) string {
	var out strings.Builder
	for line := first; line <= last; line++ {
		fmt.Fprintf(&out, "line %d\r\n", line)
	}
	return out.String()
}

func TestTheWheelAndShiftKeysScrollAHostedTerminal(t *testing.T) {
	h := newHostedTerminal(t, "")
	h.output(outputLines(1, 60))
	h.expectView("live", 0, "line 52")
	h.mouse(64, 5, 3, "M")
	h.expectView("wheel up", 3, "line 49")
	if !bufferContains(h.draw(), "↑ scrolled back 3 lines Shift+End") {
		t.Fatal("no scrolled mark")
	}
	h.output(outputLines(61, 62))
	h.expectView("output keeps the place", 5, "line 49")
	h.mouse(65, 5, 3, "M")
	h.expectView("wheel down", 2, "line 52")
	h.input("\x1b[5;2~")
	h.expectView("Shift+PgUp", 11, "line 43")
	h.input("\x1b[6;2~")
	h.expectView("Shift+PgDn", 2, "line 52")
	h.input("\x1b[1;2H")
	h.expectView("Shift+Home", 53, "line 1")
	h.input("\x1b[1;2F")
	h.expectView("Shift+End", 0, "line 54")
	if got := h.sent(); got != "" {
		t.Fatalf("the program got %q", got)
	}
	h.mouse(64, 5, 3, "M")
	h.input("a")
	h.expectView("typing", 0, "line 54")
	if got := h.sent(); got != "a" {
		t.Fatalf("typed %q", got)
	}
}

func TestAScreenReadBeforeAScrollDoesNotUndoIt(t *testing.T) {
	h := newHostedTerminal(t, "")
	h.output(outputLines(1, 30))
	late := h.link.Show()
	h.mouse(64, 5, 3, "M")
	h.b.Apply(late)
	h.expectView("a late screen", 3, "line 19")
}

func TestAFullScreenProgramKeepsTheWheelAndShiftKeys(t *testing.T) {
	h := newHostedTerminal(t, "\x1b[?1049h")
	h.mouse(64, 5, 3, "M")
	h.input("\x1b[5;2~")
	if got := h.sent(); got != "\x1b[A\x1b[A\x1b[A\x1b[5;2~" {
		t.Fatalf("the program got %q", got)
	}
}

func TestAProgramThatTakesTheMouseGetsIt(t *testing.T) {
	h := newHostedTerminal(t, "hello world\x1b[?1002h\x1b[?1006h")
	h.mouse(64, 5, 3, "M")
	h.mouse(0, 2, 0, "M")
	h.mouse(32, 4, 0, "M")
	// Outside the screen the press still ends for the program.
	h.input("\x1b[<0;5;1m")
	if got := h.sent(); got != "\x1b[<64;6;4M\x1b[<0;3;1M\x1b[<32;5;1M\x1b[<0;5;1m" {
		t.Fatalf("the program got %q", got)
	}
	// Alt selects on the board instead.
	h.mouse(8, 0, 0, "M")
	h.mouse(40, 4, 0, "M")
	h.mouse(8, 4, 0, "m")
	if got := h.clipboard(); got != "hello" || h.sent() != "" {
		t.Fatalf("Alt+drag copied %q", got)
	}
}

func TestSelectingInAHostedTerminal(t *testing.T) {
	h := newHostedTerminal(t, "say hello-你好 now\r\nsecond row")
	h.mouse(0, 4, 0, "M")
	h.mouse(32, 5, 1, "M")
	h.mouse(0, 5, 1, "m")
	if got := h.clipboard(); got != "hello-你好 now\nsecond" {
		t.Fatalf("drag copied %q", got)
	}
	for _, each := range []struct {
		column, count int
		want          string
	}{{5, 2, "hello"}, {11, 2, "你好"}, {5, 3, "say hello-你好 now"}} {
		h.b.app.terminal.clicks = clickCounter{}
		for range each.count {
			h.mouse(0, each.column, 0, "M")
			h.mouse(0, each.column, 0, "m")
		}
		if got := h.clipboard(); got != each.want {
			t.Fatalf("%d clicks at %d copied %q, want %q", each.count, each.column, got, each.want)
		}
	}
	// Output elsewhere keeps the selection; a change under it drops it.
	h.output("\x1b[5;1Helsewhere")
	if h.b.app.terminal.selection == nil {
		t.Fatal("output elsewhere dropped the selection")
	}
	h.output("\x1b[1;1Hnew text")
	if h.b.app.terminal.selection != nil {
		t.Fatal("the highlight marks other text")
	}
}

func TestAPlainClickSelectsAndCopiesNothing(t *testing.T) {
	h := newHostedTerminal(t, "hello world")
	h.mouse(0, 2, 0, "M")
	h.mouse(0, 2, 0, "m")
	if h.b.app.terminal.selection != nil || h.clipboard() != "" || h.sent() != "" {
		t.Fatalf("a click selected %v", h.b.app.terminal.selection)
	}
}

func TestASelectionFollowsItsLinesIntoHistory(t *testing.T) {
	h := newHostedTerminal(t, "")
	h.output(outputLines(1, 9))
	h.mouse(0, 0, 0, "M")
	h.mouse(32, 5, 1, "M")
	h.mouse(0, 5, 1, "m")
	h.clipboard()
	h.output(outputLines(10, 40))
	h.command('c')
	if got := h.clipboard(); got != "line 1\nline 2" {
		t.Fatalf("copied %q", got)
	}
}

func TestCopyKeysInAHostedTerminal(t *testing.T) {
	h := newHostedTerminal(t, "hello world")
	pick := func() {
		h.mouse(0, 0, 0, "M")
		h.mouse(32, 4, 0, "M")
		h.mouse(0, 4, 0, "m")
		h.clipboard()
	}
	h.input("\x03")
	if got := h.sent(); got != "\x03" {
		t.Fatalf("Ctrl-C without a selection sent %q", got)
	}
	pick()
	h.input("\x03")
	if got, copied := h.sent(), h.clipboard(); got != "" || copied != "hello" {
		t.Fatalf("Ctrl-C with a selection sent %q and copied %q", got, copied)
	}
	h.input("\x03")
	if got := h.sent(); got != "\x03" || h.b.Quit() {
		t.Fatalf("the next Ctrl-C sent %q", got)
	}
	pick()
	h.input("\x1b")
	if got := h.sent(); got != "\x1b" || h.b.app.terminal.selection != nil {
		t.Fatalf("Esc sent %q, selection %v", got, h.b.app.terminal.selection)
	}
	for _, letter := range "cxva" {
		h.command(letter)
	}
	if got := h.sent(); got != "" {
		t.Fatalf("Cmd chords typed %q", got)
	}
	h.b.app.jobs = nil
	h.command('c')
	if got := h.clipboard(); got != "hello world" {
		t.Fatalf("Cmd+A then Cmd+C copied %q", got)
	}
	h.input("\x01\x16\x18"[:1])
	h.input("\x16")
	h.input("\x18")
	if got := h.sent(); got != "\x01\x16\x18" {
		t.Fatalf("Ctrl-A, V and X sent %q", got)
	}
}

func TestPasteKeysReadTheClipboard(t *testing.T) {
	core := fakeTMT(t, "exit 9")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "pbpaste"), []byte("#!/bin/sh\nprintf 'two\\nlines 你好 🎉'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("TMUX", "")
	h := newHostedTerminal(t, "\x1b[?2004h")
	h.command('v')
	runJobs(t, h.b.app, nil)
	if got := h.sent(); got != "\x1b[200~two\nlines 你好 🎉\x1b[201~" {
		t.Fatalf("Cmd+V pasted %q", got)
	}
	a := composerBoard(t)
	a.key(tui.NewKeyEvent(tui.CharKey('v'), tui.KeyModControl))
	runJobs(t, a, core)
	if got := a.input.text.String(); got != "two\nlines 你好 🎉" {
		t.Fatalf("Ctrl-V in the composer gave %q", got)
	}
	// The keys went elsewhere while the clipboard was read.
	a.key(tui.NewKeyEvent(tui.CharKey('v'), tui.KeyModControl))
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	runJobs(t, a, core)
	if a.input != nil {
		t.Fatal("a late paste reopened the composer")
	}
}

func composerBoard(t *testing.T) *boardApp {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 40)))
	a.composeMessage()
	if a.input == nil || a.input.compose != composeTalk {
		t.Fatalf("no composer: %+v", a.notice)
	}
	return a
}

func TestSelectingAndCopyingInTheComposer(t *testing.T) {
	a := composerBoard(t)
	core := fakeTMT(t, "exit 9")
	copied := filepath.Join(t.TempDir(), "copied")
	a.clipboard = []string{"/bin/sh", "-c", "cat > '" + copied + "'"}
	clipboard := func() string {
		t.Helper()
		_ = os.Remove(copied)
		runJobs(t, a, core)
		raw, _ := os.ReadFile(copied)
		return string(raw)
	}
	draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 40))) }
	a.paste("alpha beta\n你好 two")
	draw()
	area := *a.inputViewport
	mouse := func(kind tui.MouseEventKind, column, row int) {
		a.mouse(tui.MouseEvent{Kind: kind, Button: tui.MouseLeft, Column: area.X + uint16(column), Row: area.Y + uint16(row)})
		draw()
	}
	mouse(tui.MouseDown, 0, 0)
	mouse(tui.MouseDrag, 5, 0)
	mouse(tui.MouseUp, 5, 0)
	if got := clipboard(); got != "alpha" {
		t.Fatalf("drag copied %q", got)
	}
	for _, each := range []struct {
		column, row, count int
		want               string
	}{{7, 0, 2, "beta"}, {1, 1, 2, "你好"}, {7, 0, 3, "alpha beta"}} {
		a.input.clicks = clickCounter{}
		for range each.count {
			mouse(tui.MouseDown, each.column, each.row)
			mouse(tui.MouseUp, each.column, each.row)
		}
		if got := clipboard(); got != each.want {
			t.Fatalf("%d clicks copied %q, want %q", each.count, got, each.want)
		}
	}
	key := func(char rune, mods tui.KeyModifiers) { a.key(tui.NewKeyEvent(tui.CharKey(char), mods)) }
	for _, mods := range []tui.KeyModifiers{tui.KeyModControl, tui.KeyModSuper, tui.KeyModAlt} {
		key('c', mods)
		if got := clipboard(); got != "alpha beta" || a.quit {
			t.Fatalf("copy with %v gave %q, quit %v", mods, got, a.quit)
		}
	}
	key('a', tui.KeyModSuper)
	key('x', tui.KeyModSuper)
	if got := clipboard(); got != "alpha beta\n你好 two" || !a.input.text.IsEmpty() {
		t.Fatalf("Cmd+A, Cmd+X cut %q, left %q", got, a.input.text.String())
	}
	key('c', tui.KeyModSuper)
	if a.quit || !a.input.text.IsEmpty() {
		t.Fatal("Cmd+C without a selection did something")
	}
	key('c', tui.KeyModControl)
	if !a.quit {
		t.Fatal("Ctrl-C without a selection no longer quits")
	}
}

func TestSearchAndSettingsFieldsTakeTheSameChords(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	copied := filepath.Join(t.TempDir(), "copied")
	a.clipboard = []string{"/bin/sh", "-c", "cat > '" + copied + "'"}
	a.searching = true
	a.searchPaste("needle")
	a.key(tui.NewKeyEvent(tui.CharKey('a'), tui.KeyModSuper))
	a.key(tui.NewKeyEvent(tui.CharKey('x'), tui.KeyModControl))
	runJobs(t, a, nil)
	if raw, _ := os.ReadFile(copied); string(raw) != "needle" || a.workspace.Query != "" {
		t.Fatalf("search cut %q, query %q", raw, a.workspace.Query)
	}
	edit := &settingsOverlay{editing: &settingsEdit{name: "x", input: tui.NewEditor("value")}}
	for _, char := range "ax" {
		chord, _ := tui.EditChord(tui.NewKeyEvent(tui.CharKey(char), tui.KeyModSuper))
		if !edit.editKey(chord) || !chord.Edit.Taken {
			t.Fatalf("the settings field did not take Cmd+%c", char)
		}
	}
	if !edit.editing.input.IsEmpty() {
		t.Fatalf("left %q", edit.editing.input.String())
	}
}

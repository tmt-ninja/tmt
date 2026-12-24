package run

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/term"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestBoardRowDiffMatchesFullFrame(t *testing.T) {
	before := tui.EmptyBuffer(tui.NewRect(3, 4, 18, 6))
	after := tui.EmptyBuffer(before.Area)
	for _, b := range []*tui.Buffer{before, after} {
		b.SetString(3, 4, "unchanged", tui.NewStyle())
		b.SetString(4, 6, "⠋ working", tui.NewStyle())
		b.SetString(3, 7, "界", tui.NewStyle())
		b.SetString(3, 9, "link", tui.NewStyle())
	}
	after.At(4, 6).Symbol = "⠙"
	after.SetString(3, 7, "xy", tui.NewStyle())
	after.At(5, 7).Modifier = tui.ModifierBold
	before.At(3, 9).Symbol = "" // A link target changed under the same label.
	for _, prior := range []*tui.Buffer{nil, before, after} {
		got := appendBoardDiff(nil, prior, after)
		if want := tui.Diff(prior, after); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestBoardSpinnerOutputKeepsCaretAndDiffBase(t *testing.T) {
	o := boardOutput{previous: tui.EmptyBuffer(tui.NewRect(0, 0, 30, 10)), caret: &ops.Caret{Position: tui.Position{X: 7, Y: 4}, Shown: true}}
	u := tui.CellUpdate{X: 2, Y: 3, Cell: *o.previous.At(2, 3)}
	u.Cell.Symbol = "⠹"
	text := o.spinner(u)
	if !strings.Contains(text, "⠹") || !strings.HasSuffix(text, "\x1b[5;8H\x1b[?25h") || o.spinner(u) != "" {
		t.Fatalf("spinner cursor or duplicate output: %q", text)
	}
	if diff := tui.Diff(o.previous, tui.EmptyBuffer(o.previous.Area)); len(diff) != 1 || diff[0].Cell.Symbol != " " {
		t.Fatal("next ordinary repaint would leave old spinner ink")
	}
}

// A program that hides its cursor still has the real one at its cell, after an
// ordinary paint and after a spinner's: input methods draw there (#5590).
func TestBoardOutputMovesAHiddenCursor(t *testing.T) {
	o := boardOutput{previous: tui.EmptyBuffer(tui.NewRect(0, 0, 30, 10))}
	finish := func(at *ops.Caret) string { var text strings.Builder; return o.finish(&text, at) }
	at := &ops.Caret{Position: tui.Position{X: 7, Y: 4}}
	if text := finish(at); text != "\x1b[5;8H\x1b[?25l" {
		t.Fatalf("hidden: %q", text)
	}
	if text := finish(&ops.Caret{Position: tui.Position{X: 7, Y: 4}}); text != "" {
		t.Fatalf("nothing changed: %q", text)
	}
	u := tui.CellUpdate{X: 2, Y: 3, Cell: *o.previous.At(2, 3)}
	u.Cell.Symbol = "⠹"
	if text := o.spinner(u); !strings.HasSuffix(text, "\x1b[5;8H\x1b[?25l") {
		t.Fatalf("spinner: %q", text)
	}
	if text := finish(&ops.Caret{Position: at.Position, Shown: true}); text != "\x1b[5;8H\x1b[?25h" {
		t.Fatalf("shown: %q", text)
	}
	if text := finish(nil); text != "\x1b[?25l" {
		t.Fatalf("gone: %q", text)
	}
}

func TestBoardRawConsecutiveEscapes(t *testing.T) {
	esc := tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, tui.KeyModNone)
	up := tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyUp}, tui.KeyModNone)
	for raw, want := range map[string][]tui.Event{
		"\x1b\x1bq":               {esc, esc, tui.KeyInputEvent(tui.CharKey('q'), tui.KeyModNone)},
		"\x1b\x1b[A":              {esc, up},
		"\x1b\x1bOA":              {esc, up},
		"\x1b\x1b[200~x\x1b[201~": {esc, tui.PasteInputEvent("x")},
		"\x1b\x1b":                {esc, esc},
	} {
		if got := rawBoardEvents(t, raw); !reflect.DeepEqual(got, want) {
			t.Errorf("input %q decoded as %+v, want %+v", raw, got, want)
		}
	}
}

func rawBoardEvents(t *testing.T, raw string) []tui.Event {
	t.Helper()
	var got []tui.Event
	for _, batch := range rawBoardReads(t, raw) {
		got = append(got, batch...)
	}
	return got
}

// rawBoardReads is what readInput sends for raw written before it reads.
func rawBoardReads(t *testing.T, raw string) [][]tui.Event {
	t.Helper()
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := out.WriteString(raw); err != nil {
		t.Fatal(err)
	}
	out.Close()
	reads := make(chan []tui.Event, 8)
	go func() {
		defer close(reads)
		readInput(in, nil, reads, nil, func() bool { return true })
	}()
	var got [][]tui.Event
	for batch := range reads {
		got = append(got, batch)
	}
	return got
}

// A committed IME string is one read: it reaches the loop as one batch of
// its characters, in order, so the loop can paint it as one frame.
func TestOneReadOfCJKTextIsOneBatch(t *testing.T) {
	const text = "中文輸入法一次送出字"
	reads := rawBoardReads(t, text)
	if len(reads) != 1 {
		t.Fatalf("one read arrived as %d batches", len(reads))
	}
	var typed []rune
	for _, event := range reads[0] {
		if event.Kind != tui.EventKey || event.Key.Code.Kind != tui.KeyChar || event.Key.Modifiers != tui.KeyModNone {
			t.Fatalf("decoded %+v, want plain characters", event)
		}
		typed = append(typed, event.Key.Code.Char)
	}
	if string(typed) != text {
		t.Fatalf("batch typed %q, want %q", string(typed), text)
	}
}

func TestBoardRawNewlineKeysStayDistinctFromSubmitAndPaste(t *testing.T) {
	got := rawBoardEvents(t, "\x1b\r\n\r\x1b[200~a\rb\nc\x1b[201~")
	want := []tui.Event{
		tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEnter}, tui.KeyModAlt),
		tui.KeyInputEvent(tui.CharKey('j'), tui.KeyModControl),
		tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEnter}, tui.KeyModNone),
		tui.PasteInputEvent("a\rb\nc"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded board events: %+v", got)
	}
}

func TestBoardRawKeyboardReportsAreNotDraftText(t *testing.T) {
	got := rawBoardEvents(t, "\x1b[?0u\x1b[?1;2c\x1b[13;2u\x1b[27u\x1b[99;5u")
	want := []tui.Event{
		tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEnter}, tui.KeyModShift),
		tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, 0),
		tui.KeyInputEvent(tui.CharKey('c'), tui.KeyModControl),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("keyboard input %+v", got)
	}
}

func TestBoardOutputLimitsHyperlinksToLabelCells(t *testing.T) {
	buf := tui.EmptyBuffer(tui.NewRect(0, 0, 13, 1))
	buf.SetString(0, 0, "Read docs now", tui.Style{})
	const open = "\x1b]8;id=0;https://example.com\x1b\\"
	links := map[tui.Position]string{}
	for x := uint16(5); x < 9; x++ {
		links[tui.Position{X: x}] = open
	}
	var out strings.Builder
	writeLinkedUpdates(&out, tui.Diff(nil, buf), links)
	prefix, rest, ok := strings.Cut(out.String(), open)
	label, suffix, closed := strings.Cut(rest, "\x1b]8;;\x1b\\")
	if !ok || !closed || !strings.Contains(prefix, "Read") || !strings.Contains(label, "docs") || !strings.Contains(suffix, "now") {
		t.Fatalf("hyperlink bounds %q", out.String())
	}
}

func TestUIDrawsTheBoardOnItsTerminalAndQuitsOnQ(t *testing.T) {
	// The PTY needs a full-screen terminal even when the test runner inherited TERM=dumb.
	t.Setenv("TERM", "xterm-256color")
	root := t.TempDir()
	timing, keys := filepath.Join(root, "timing"), filepath.Join(root, "keys")
	t.Setenv("TMT_OPS_TIMING_TRACE", timing)
	t.Setenv("TMT_OPS_TEST_KEY_TRACE", keys)
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"config) grep -q startup.placeholder \"" + timing + "\" || exit 9; printf '%s\\n' '{\"paths\":{\"global\":\"" + filepath.Join(root, "config.toml") + "\"}}' ;;\n" +
		"room) printf '%s\\n' '{\"rooms\":[]}' ;;\n" +
		// The board's clock: a continuous tick that runs until stdin ends.
		"tick) cat >/dev/null ;;\n" +
		"api) while read -r request || [ -n \"$request\" ]; do case \"$request\" in\n" +
		"  *capabilities*) printf '%s\\n' '{\"operations\":[\"board.config\",\"board.rooms\",\"board.inbox\",\"board.members\"]}' ;;\n" +
		"  *board.members*) printf '%s\\n' '{\"identities\":[]}' ;;\n" +
		"  *board.config*) grep -q startup.placeholder \"" + timing + "\" || exit 9; printf '%s\\n' '{\"paths\":{\"global\":\"" + filepath.Join(root, "config.toml") + "\"}}' ;;\n" +
		"  *) printf '%s\\n' '{\"identityId\":\"33333333-3333-4333-8333-333333333333\",\"name\":\"Owner\"}' ;;\n" +
		"  esac; done ;;\n" +
		"*) exit 9 ;;\nesac\n"
	// Hosted keys already configured: no first-run guide over the board.
	if err := os.WriteFile(filepath.Join(root, "ops.toml"), []byte("[hosted]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "tmt")
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_EXECUTABLE", executable)
	// The view hint goes to a private cache, never the person's.
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	const cols, rows = 100, 24
	master, slave, err := sys.OpenPTY(cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	status := make(chan int, 1)
	go func() {
		status <- Main([]string{"tmt-ops", "ui"}, ops.Streams{Stdin: slave, Stdout: slave, Stderr: slave})
	}()
	output := make(chan []byte, 64)
	go func() {
		buffer := make([]byte, 8192)
		for {
			n, err := master.Read(buffer)
			if n > 0 {
				output <- append([]byte(nil), buffer[:n]...)
			}
			if err != nil {
				close(output)
				return
			}
		}
	}()
	var seen []byte
	screen := tui.NewTerminalScreen(cols, rows)
	until := func(want string, ready func() bool) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !ready() {
			select {
			case chunk, ok := <-output:
				if !ok {
					t.Fatalf("terminal closed before %q: %q", want, seen)
				}
				seen = append(seen, chunk...)
				screen.Feed(chunk)
			case <-deadline:
				t.Fatalf("no %q within 10s: %q", want, seen)
			}
		}
	}
	sequence := func(code string) {
		t.Helper()
		until(code, func() bool { return bytes.Contains(seen, []byte(code)) })
	}
	sequence("\x1b[?1049h")
	sequence("\x1b[?1003h") // button-free motion for Talk hover
	// A cursor move can leave the space between the words untouched.
	// Require both words together on one rendered row.
	until("Common pool", func() bool {
		frame := screen.Frame()
		for row := range frame.Rows {
			if strings.Contains(frame.RowText(row), "Common pool") {
				return true
			}
		}
		return false
	})
	sequence("\x1b[?1004h")
	requests := bytes.Count(seen, []byte(mouseReports))
	if _, err := master.Write([]byte("??")); err != nil {
		t.Fatal(err)
	}
	until("mouse reports after closing Help", func() bool { return bytes.Count(seen, []byte(mouseReports)) > requests })
	if _, err := master.Write([]byte("MM\x12q")); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-status:
		if code != 0 {
			t.Fatalf("status %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("q did not leave the board within 10s")
	}
	sequence("\x1b[?1003l") // restore mouse tracking before leaving the screen
	sequence("\x1b[?1049l") // the terminal was given back
	sequence("\x1b[?1004l")
	if n := bytes.Count(seen, []byte(beginFrame)); n < 2 || n != bytes.Count(seen, []byte(endFrame)) {
		t.Fatal("expected complete synchronized opening and board updates")
	}
	if _, err := os.Stat(filepath.Join(cache, "tmt-ops", "board", "view.json")); err != nil {
		t.Fatalf("the last view was written on exit: %v", err)
	}

	var milestones []string
	loops := 0
	for _, row := range traceRecords(t, timing) {
		if row.Event == "loop" {
			// The session's frame count: the opening board, Help open and
			// closed, and the Ctrl-R refresh each paint at least once.
			if loops++; row.Draws < 3 {
				t.Fatalf("the loop record counts %d frames", row.Draws)
			}
			continue
		}
		if row.Event == "stage" {
			if strings.HasPrefix(row.Stage, "startup.") {
				milestones = append(milestones, row.Stage)
			}
		} else {
			milestones = append(milestones, row.Event)
		}
	}
	if loops != 1 {
		t.Fatalf("%d loop records", loops)
	}
	if got := strings.Join(milestones, ","); got != "startup.launch_scope,startup.placeholder,startup.board_api,startup.Config::load,first_frame,fresh_board" {
		t.Fatalf("startup order %s", got)
	}
	var effects []string
	for _, row := range traceRecords(t, keys) {
		if row.Event == "key_after" {
			if row.Key == "Char('r')" && !strings.Contains(row.Modifiers, "CONTROL") {
				t.Fatalf("lost Ctrl-R: %+v", row)
			}
			effects = append(effects, row.Key+" "+row.Effect)
		}
	}
	if got := strings.Join(effects, ","); got != "Char('?') none,<text> none,Char('M') none,Char('M') none,Char('r') refresh,Char('q') other" {
		t.Fatalf("key handling %s", got)
	}
}

func TestUIRestoresTerminalBeforeReportingConfigurationFailure(t *testing.T) {
	root := t.TempDir()
	core := filepath.Join(root, "tmt")
	// A Core with the board API whose configuration read fails.
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"api) printf '%s\\n' '{\"operations\":[\"board.config\",\"board.rooms\",\"board.inbox\",\"board.members\"]}' ;;\n" +
		"*) exit 9 ;;\nesac\n"
	if err := os.WriteFile(core, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TMT_EXECUTABLE", core)
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("TMT_OPS_TEST_KEY_TRACE", "0")
	trace := filepath.Join(root, "timing")
	t.Setenv("TMT_OPS_TIMING_TRACE", trace)
	master, slave, err := sys.OpenPTY(40, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	fd := int(slave.Fd())
	// Darwin sets PENDIN on returning to canonical mode. Compare with
	// a known cooked terminal after the same kernel transition.
	cooked, err := term.MakeRaw(fd)
	if err != nil {
		t.Fatal(err)
	}
	if err := term.Restore(fd, cooked); err != nil {
		t.Fatal(err)
	}
	before, err := term.GetState(fd)
	if err != nil {
		t.Fatal(err)
	}
	if status := Main([]string{"tmt-ops", "ui"}, ops.Streams{Stdin: slave, Stdout: slave, Stderr: slave}); status != 1 {
		t.Fatalf("status %d", status)
	}
	after, err := term.GetState(fd)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("terminal state after config error: %v %#v %#v", err, before, after)
	}
	rows := traceRecords(t, trace)
	if len(rows) != 4 || rows[1].Stage != "startup.placeholder" || rows[1].Status != "ok" || rows[2].Stage != "startup.board_api" || rows[2].Status != "ok" ||
		rows[3].Stage != "startup.Config::load" || rows[3].Status != "error" {
		t.Fatalf("unexpected milestones %+v", rows)
	}
}

type traceRow struct {
	Event, Stage, Key, Modifiers, Effect, Status string
	Draws                                        int
}

func traceRecords(t *testing.T, path string) []traceRow {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rows []traceRow
	decoder := json.NewDecoder(bytes.NewReader(data))
	for decoder.More() {
		var row traceRow
		if err := decoder.Decode(&row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	return rows
}

// A board on a Core without the board API stops before configuration with
// Core's version and the upgrade, its terminal restored, instead of opening
// on reads that all fail.
func TestUIOnACoreWithoutTheBoardAPIStopsWithTheUpgrade(t *testing.T) {
	root := t.TempDir()
	core := filepath.Join(root, "tmt")
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"--version) echo 5.0.0-alpha.821 ;;\n" +
		"api) printf '%s\\n' '{\"operations\":[\"requests.list\"]}' ;;\n" +
		"*) exit 9 ;;\nesac\n"
	if err := os.WriteFile(core, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TMT_EXECUTABLE", core)
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("TMT_OPS_TEST_KEY_TRACE", "0")
	trace := filepath.Join(root, "timing")
	t.Setenv("TMT_OPS_TIMING_TRACE", trace)
	master, slave, err := sys.OpenPTY(80, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	// Read the board's placeholder so its writes never block.
	go func() { _, _ = io.Copy(io.Discard, master) }()
	fd := int(slave.Fd())
	cooked, err := term.MakeRaw(fd)
	if err != nil {
		t.Fatal(err)
	}
	if err := term.Restore(fd, cooked); err != nil {
		t.Fatal(err)
	}
	before, err := term.GetState(fd)
	if err != nil {
		t.Fatal(err)
	}
	stderr := filepath.Join(root, "stderr")
	errFile, err := os.Create(stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()
	if status := Main([]string{"tmt-ops", "ui"}, ops.Streams{Stdin: slave, Stdout: slave, Stderr: errFile}); status != 1 {
		t.Fatalf("status %d", status)
	}
	after, err := term.GetState(fd)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("terminal state after a too-old Core: %v %#v %#v", err, before, after)
	}
	reported, _ := os.ReadFile(stderr)
	if !strings.Contains(string(reported), "tmt 5.0.0-alpha.821 is too old for Ops") || !strings.Contains(string(reported), "tmt upgrade --channel alpha") {
		t.Fatalf("stderr %q", reported)
	}
	rows := traceRecords(t, trace)
	if last := rows[len(rows)-1]; last.Stage != "startup.board_api" || last.Status != "error" {
		t.Fatalf("milestones %+v", rows)
	}
}

func TestLinkedChartDiffBytes(t *testing.T) {
	const open = "\x1b]8;id=0;https://example.com\x1b\\"
	const reset = "\x1b[39m\x1b[49m\x1b[0m"
	links := map[tui.Position]string{{X: 1}: open}
	area := tui.NewRect(0, 0, 3, 1)
	before, after := tui.EmptyBuffer(area), tui.EmptyBuffer(area)
	before.SetString(0, 0, "⣿──", tui.Style{})
	after.SetString(0, 0, "─⣿─", tui.Style{})
	scratch := tui.Diff(nil, before)
	updates := tui.AppendDiff(scratch[:0], before, after)
	var out strings.Builder
	writeLinkedUpdates(&out, updates, links)
	want := "\x1b[1;1H─" + reset + open + "\x1b[1;2H⣿" + reset + "\x1b]8;;\x1b\\"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

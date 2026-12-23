package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// runJobs runs every due job as the lane would and applies its event.
func runJobs(t *testing.T, app *boardApp, core *Core) []string {
	t.Helper()
	var progress []string
	for _, job := range app.TakeJobs() {
		progress = append(progress, job.Progress())
		app.Apply(job.Run(core))
	}
	return progress
}

// recordingTMT answers `tmt api` with answer and keeps each request it read.
func recordingTMT(t *testing.T, answer string) (*Core, string) {
	t.Helper()
	requests := filepath.Join(t.TempDir(), "requests")
	return fakeTMT(t, "cat >> '"+requests+"'; echo >> '"+requests+"'; printf '%s\\n' '"+answer+"'"), requests
}

func TestMemberFrameRoutesInputResizeAndBack(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	builtIn(a)
	id := a.workspace.Selected.Identity
	b := &BoardSession{app: a}
	core := fakeTMT(t, `case "$(cat)" in
*capabilities*) echo '{"operations":["terminal.stream"]}' ;;
*terminal.stream*) echo '{"identityId":"`+id+`","host":"pty","pane":"pty_test","socket":"/private/test.sock","paused":false}' ;;
*) exit 9 ;;
esac`)
	b.Input(tui.KeyInputEvent(tui.CharKey('z'), tui.KeyModNone))
	b.Draw(160, 40)
	for _, job := range b.ReadJobs() {
		b.Apply(job.Run(core))
	}
	b.Draw(160, 40)
	link := b.SyncTerminal()
	if link == nil || link.Socket != "/private/test.sock" {
		t.Fatal("no member stream")
	}
	next := func() ptyprotocol.ClientMessage {
		t.Helper()
		select {
		case m := <-link.Writes():
			return m
		default:
			t.Fatal("missing terminal write")
			return ptyprotocol.ClientMessage{}
		}
	}
	checkSize := func(cols, rows uint16) {
		t.Helper()
		if m := next(); m.Tag != ptyprotocol.ClientResize || m.Size.Cols != cols || m.Size.Rows != rows {
			t.Fatalf("resize = %+v", m)
		}
	}
	checkSize(160, 39)
	b.Input(tui.KeyInputEvent(tui.CharKey('x'), tui.KeyModNone))
	link.Snapshot(ptyprotocol.Size{Cols: 160, Rows: 39}, []byte("pty-ready"))
	event := link.Show()
	b.Apply(event)
	if !bufferContains(b.Draw(160, 40), "pty-ready") {
		t.Fatal("snapshot not painted")
	}
	for _, code := range []tui.KeyCode{tui.CharKey('h'), tui.CharKey('i'), {Kind: tui.KeyEnter}} {
		b.Input(tui.KeyInputEvent(code, tui.KeyModNone))
	}
	// x was typed before the first screen: it comes first, once.
	for _, ch := range []byte("xhi\r") {
		if m := next(); m.Tag != ptyprotocol.ClientInput || string(m.Data) != string(ch) {
			t.Fatalf("unexpected input %+v", m)
		}
	}
	b.Draw(100, 30)
	if b.SyncTerminal() != link {
		t.Fatal("resize replaced stream")
	}
	checkSize(100, 29)
	b.Input(tui.KeyInputEvent(tui.CharKey('g'), tui.KeyModControl))
	board := b.Draw(100, 30)
	if bufferContains(board, "pty-ready") || !bufferContains(board, "OPS / UI") {
		t.Fatal("Ctrl+G did not repaint the board")
	}
	if b.SyncTerminal() != nil || a.isFramed() {
		t.Fatal("Ctrl+G did not detach")
	}
	b.Apply(event)
	if a.terminal.open != nil || len(link.Writes()) != 0 {
		t.Fatal("late frame reopened terminal or back key leaked")
	}
}

func TestTOpensATerminalThroughTheLaneAndSelectsIt(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	builtIn(app)
	member := *app.workspace.Selected
	opened := `{"terminalId":"term_` + strings.Repeat("03", 16) + `","socket":"/tmp/t3.sock","busy":false,"createdMs":3,"shell":"zsh"}`
	core, requests := recordingTMT(t, opened)
	app.key(plainKey(tui.CharKey('t')))
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Opening a terminal; it takes your typing…" {
		t.Fatalf("jobs = %q", progress)
	}
	raw, _ := os.ReadFile(requests)
	if !strings.Contains(string(raw), `"operation":"terminal.open"`) || !strings.Contains(string(raw), `"identityId":"`+member.Identity+`"`) {
		t.Fatalf("request = %s", raw)
	}
	if _, row := app.selectedTerminal(); row == nil || row.id != "term_"+strings.Repeat("03", 16) || row.title() != "Terminal 1" {
		t.Fatalf("selected = %+v", app.workspace.Selected)
	}
	if len(app.TakeJobs()) != 0 {
		t.Fatal("fixtures list nothing on their own")
	}
}

func TestClosingABusyTerminalAsksThenForcesTheClose(t *testing.T) {
	app := sceneCase(t, "terminals-close-confirm", boardLooks()[0].look)
	core, requests := recordingTMT(t, `{"terminalId":"x"}`)
	if app.confirm == nil {
		t.Fatal("a busy terminal asks first")
	}
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36)))
	app.key(plainKey(tui.CharKey('y')))
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Closing the terminal…" {
		t.Fatalf("jobs = %q", progress)
	}
	raw, _ := os.ReadFile(requests)
	if !strings.Contains(string(raw), `"operation":"terminal.close"`) || !strings.Contains(string(raw), `"force":true`) {
		t.Fatalf("request = %s", raw)
	}
	if rows := app.terminals.rows(sceneMember); len(rows) != 1 || rows[0].busy {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestATerminalLimitIsSaidPlainly(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	builtIn(app)
	core := fakeTMT(t, `cat >/dev/null; printf '%s\n' '{"error":{"code":"TERMINAL_LIMIT","message":"limit"}}'; exit 1`)
	app.key(plainKey(tui.CharKey('t')))
	runJobs(t, app, core)
	if app.notice == nil || app.notice.text != "No terminal opened: This member already has 8 terminals. Esc goes back to the list." {
		t.Fatalf("notice = %+v", app.notice)
	}
}

func TestDraggingOverAPanelTerminalCopiesWhatItShows(t *testing.T) {
	size := [2]uint16{160, 36}
	app := terminalsCase(t, "terminals-panel", boardLooks()[0].look, size)
	// The private clipboard program is set before the drag: the copy job
	// holds the program it was queued with.
	copied := filepath.Join(t.TempDir(), "copied")
	app.clipboard = []string{"/bin/sh", "-c", "cat > '" + copied + "'"}
	dragOverBranch(t, app, size)
	if progress := runJobs(t, app, nil); len(progress) != 1 || progress[0] != "Copying…" {
		t.Fatalf("jobs = %q", progress)
	}
	if raw, _ := os.ReadFile(copied); string(raw) != "On branch" {
		t.Fatalf("copied %q", raw)
	}
	if app.notice == nil || app.notice.text != "⧉ Copied 9 characters" {
		t.Fatalf("notice = %+v", app.notice)
	}
}

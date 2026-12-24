package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// answered is Core's answer about the framed member.
func (h *hostedTerminal) answered(answer located) {
	if answer.kind == locatedStream && answer.address.socket == "" {
		answer.address = streamAddress{socket: "/private/test.sock", pane: "pty_test"}
	}
	h.b.app.applyTerminalLocated(sceneMember, answer)
	h.b.SyncTerminal()
	h.draw()
}

func (h *hostedTerminal) shows(lines ...string) {
	h.t.Helper()
	text := strings.Join(frameText(h.draw()), "\n")
	for _, line := range lines {
		if !strings.Contains(text, line) {
			h.t.Fatalf("no %q in\n%s", line, text)
		}
	}
}

// rested: no key came for a while after the end was drawn.
func (h *hostedTerminal) rested() {
	h.draw()
	h.b.app.terminal.typedAt = time.Now().Add(-typingGap)
}

// coreCalls answers terminal.stream with row and restart with status, and
// keeps every call.
func coreCalls(t *testing.T, row, restart string) (*Core, func() string) {
	calls := filepath.Join(t.TempDir(), "calls")
	core := fakeTMT(t, `printf '%s\n' "$*" >> '`+calls+`'
case "$1" in
restart) `+restart+` ;;
ls) printf '%s\n' '{"identities":[]}' ;;
*) request=$(cat); printf '%s\n' "$request" >> '`+calls+`'
case "$request" in
*capabilities*) printf '%s\n' '{"operations":["terminal.stream"]}' ;;
*'"check":true'*) printf '%s\n' '{"reset":false,"silent":false,"shell":true,"running":["sleep"],"seen":["7 a"]}' ;;
*) printf '%s\n' '{"identityId":"`+sceneMember+`","host":"pty","socket":"/private/test.sock","pane":"pty_test","paused":false`+row+`}' ;;
esac ;;
esac`)
	return core, func() string { raw, _ := os.ReadFile(calls); return string(raw) }
}

const restartAccepted = `printf '%s\n' '{"identity":{"id":"` + sceneMember + `","name":"worker"},"operation":{"id":"op-1","kind":"restart","state":"queued"}}'`

func TestTypingAtTheEndOfAProgramStartsNothing(t *testing.T) {
	h := newHostedTerminal(t, "\r\n\r\nready")
	h.input("a")
	h.end(0)
	h.shows("○ worker has ended (exit 0).", "⏎ Resume   n New conversation   s Shell   Esc Board", "ready")
	h.sent()
	for _, key := range []string{"n", "s", "\r", "\x1b", "q", "\x1b[200~more\x1b[201~", "\x03"} {
		h.input(key)
		h.shows("◆ Not sent: worker has ended (exit 0). Choose a key below.")
	}
	if len(h.b.app.jobs) != 0 || h.sent() != "" || !h.b.app.isFramed() {
		t.Fatalf("typing went on: %d jobs, frame %v", len(h.b.app.jobs), h.b.app.isFramed())
	}
	h.rested()
	core, calls := coreCalls(t, `,"ended":{"code":0}`, restartAccepted)
	h.input("n")
	h.shows("◌ Starting worker…", "◌ starting…")
	runJobs(t, h.b.app, core)
	if got := calls(); !strings.Contains(got, "restart --new --json -- "+sceneMember) {
		t.Fatalf("calls %s", got)
	}
	h.input("x")
	h.shows("Not sent: worker is still starting.")
	// The same connection carries the next program.
	h.answered(located{kind: locatedStream})
	h.input("b")
	if got := h.sent(); got != "b" {
		t.Fatalf("the new program got %q", got)
	}
	if text := strings.Join(frameText(h.draw()), "\n"); strings.Contains(text, "ot sent") || !strings.Contains(text, "● connected") {
		t.Fatalf("after the restart:\n%s", text)
	}
}

func TestAMemberThatEndedBeforeItsTerminalOpenedTakesNoTyping(t *testing.T) {
	h := newHostedTerminal(t, "old")
	h.answered(located{kind: locatedStream, term: memberTerm{ended: ptr("signal 9")}})
	h.input("x")
	h.shows("◆ Not sent: worker has ended (signal 9).")
	if got := h.sent(); got != "" {
		t.Fatalf("the ended program got %q", got)
	}
}

func TestARefusedRestartSaysWhyAndCanBeRepeated(t *testing.T) {
	h := newHostedTerminal(t, "old")
	h.end(1)
	core, _ := coreCalls(t, `,"ended":{"code":1}`, `printf '%s\n' '{"error":{"code":"RESUME_UNAVAILABLE","message":"No folder is recorded."}}'; exit 1`)
	h.rested()
	h.input("\r")
	runJobs(t, h.b.app, core)
	h.shows("✕ Not started: No folder is recorded.", "⏎ Resume", "n New conversation")
	h.rested()
	h.input("\r")
	h.shows("◌ Starting worker…")
}

func TestARestartNeverReplacesAnAgentAnotherViewerStarted(t *testing.T) {
	h := newHostedTerminal(t, "old")
	h.end(0)
	core, calls := coreCalls(t, "", restartAccepted)
	h.rested()
	h.input("\r")
	runJobs(t, h.b.app, core)
	if got := calls(); !strings.Contains(got, "terminal.stream") || strings.Contains(got, "restart") {
		t.Fatalf("calls %s", got)
	}
}

// An answer that did not come is no proof that nothing runs there.
func TestARestartIsRefusedWhenCoreDoesNotAnswer(t *testing.T) {
	refuses := `printf '%s\n' '{"error":{"code":"STORE_BUSY","message":"The store is busy."}}'; exit 1`
	for name, answers := range map[string]string{
		"terminal": refuses,
		"list":     `printf '%s\n' '{"error":{"code":"TERMINAL_STREAM_UNAVAILABLE","message":"none"}}'; exit 1`,
	} {
		h := newHostedTerminal(t, "old")
		h.end(0)
		calls := filepath.Join(t.TempDir(), "calls")
		core := fakeTMT(t, `printf '%s\n' "$*" >> '`+calls+`'
case "$1" in
restart) `+restartAccepted+` ;;
ls) `+refuses+` ;;
*) case "$(cat)" in
*capabilities*) printf '%s\n' '{"operations":["terminal.stream"]}' ;;
*) `+answers+` ;;
esac ;;
esac`)
		h.rested()
		h.input("\r")
		runJobs(t, h.b.app, core)
		if raw, err := os.ReadFile(calls); err != nil || strings.Contains(string(raw), "restart") {
			t.Fatalf("%s: %v, calls %s", name, err, raw)
		}
		h.shows("✕ Not started: TMT could not check whether an agent runs there: The store is", "busy.", "⏎ Resume")
	}
}

// An older supervisor ends with its program: the last screen and the way
// back stay, and the restarted member's new terminal replaces them.
func TestAMemberWhoseTerminalClosedCanStillBeStarted(t *testing.T) {
	h := newHostedTerminal(t, "\r\n\r\nlast words")
	h.end(0)
	h.b.Apply(h.link.Ended(ptyprotocol.ServerMessage{}))
	h.answered(located{kind: locatedNoStream})
	h.shows("○ worker has ended (exit 0).", "⏎ Resume   n New conversation   Esc Board", "last words")
	h.answered(located{kind: locatedStream, address: streamAddress{socket: "/private/next.sock", pane: "pty_next"}})
	if link := h.b.SyncTerminal(); link == h.link || link == nil || link.Socket != "/private/next.sock" {
		t.Fatalf("the new terminal is not open: %+v", link)
	}
	// Between the two agents of a restart the member is in no terminal.
	Path(h.b.app.identityRow(sceneMember), "pane", "location").(*Object).Set("host", "tmux")
	h.b.app.terminal.restart = &frameRestart{identity: sceneMember, sentMS: h.b.app.nowMS}
	h.answered(located{kind: locatedNoStream})
	h.shows("◌ Starting worker…")
	h.b.app.terminal.restart = nil
	h.answered(located{kind: locatedNoStream, unknown: true})
	if h.b.app.isFramed() {
		t.Fatal("a removed member keeps its frame")
	}
}

func TestAKeyBringsThePausedDialogBack(t *testing.T) {
	h := newHostedTerminal(t, "old")
	h.answered(located{kind: locatedStream, term: memberTerm{paused: true}})
	h.shows("Member paused")
	h.rested()
	h.input("\x1b")
	h.b.Input(tui.KeyInputEvent(tui.CharKey('x'), 0))
	h.shows("Member paused", "◆ Not sent: worker is paused.")
	core, calls := coreCalls(t, "", "")
	h.rested()
	h.input("\r")
	runJobs(t, h.b.app, core)
	if got := calls(); !strings.Contains(got, `"operation":"terminal.resume"`) || h.sent() != "" {
		t.Fatalf("calls %s", got)
	}
}

// The person types on while the program ends: nothing of that text chooses
// what happens next, and none of it reaches the board (#8832).
func TestTextTypedAcrossTheEndActsOnNothing(t *testing.T) {
	h := newHostedTerminal(t, "old")
	a := h.b.app
	text := []string{"s", "e", "n", "d", "\r", "\x1b", "n", "q", "\r"}
	for at := range len(text) {
		h := newHostedTerminal(t, "old")
		a := h.b.app
		for _, key := range text[:at] {
			h.input(key)
		}
		h.end(0)
		for _, key := range text[at:] {
			// The next key is not a pause later.
			a.terminal.typedAt = time.Now().Add(-typingGap / 2)
			h.input(key)
		}
		if !a.isFramed() || len(a.jobs) != 0 || a.quit || a.framedState().kind != framedEnded {
			t.Fatalf("end before key %d: frame %v, %d jobs, quit %v", at, a.isFramed(), len(a.jobs), a.quit)
		}
	}
	h.end(0)
	// The end was drawn just now: a first key is not an answer to it.
	h.input("n")
	if len(a.jobs) != 0 {
		t.Fatal("a key at the end starts a conversation")
	}
	h.rested()
	h.input("n")
	if len(a.jobs) != 1 {
		t.Fatal("a key after a pause does nothing")
	}
}

// Nothing on the screen moves after Ctrl-Z, and Core still is asked.
func TestAStillScreenLearnsThatItsProgramPaused(t *testing.T) {
	h := newHostedTerminal(t, "still")
	h.answered(located{kind: locatedStream})
	if h.b.Tick(time.Now()) {
		t.Fatal("a fresh answer asks for a frame")
	}
	seen := h.b.app.terminal.seen[sceneMember]
	if !h.b.Tick(time.UnixMilli(int64(seen.atMS + framedForMS))) {
		t.Fatal("no frame, so Core is not asked, when its answer is a second old")
	}
}

// The same for Ctrl-Z: a line typed into the dialog is not lost without a
// word, and its Enter does not continue the program.
func TestTextTypedIntoThePausedDialogIsAnswered(t *testing.T) {
	h := newHostedTerminal(t, "old")
	a := h.b.app
	h.answered(located{kind: locatedStream, term: memberTerm{paused: true}})
	for _, key := range []string{"o", "n", "\r", "\x1b", "\x1b[200~more\x1b[201~"} {
		a.terminal.typedAt = time.Now().Add(-typingGap / 2)
		a.terminal.setNotice(sceneMember, nil)
		h.input(key)
		h.shows("Member paused", "◆ Not sent: worker is paused. Resume lets it run again.", "› Resume")
	}
	if len(a.jobs) != 0 || h.sent() != "" {
		t.Fatalf("%d jobs", len(a.jobs))
	}
	h.rested()
	h.input("\r")
	if len(a.jobs) != 1 {
		t.Fatal("Enter after a pause does not resume")
	}
	h.answered(located{kind: locatedStream})
	if text := strings.Join(frameText(h.draw()), "\n"); strings.Contains(text, "ot sent") || strings.Contains(text, "Member paused") {
		t.Fatalf("the answer stays:\n%s", text)
	}
}

func TestEveryRowOfAnEndedScreenCanBeRead(t *testing.T) {
	var rows []string
	for row := range 10 {
		rows = append(rows, fmt.Sprintf("row %d", row))
	}
	h := newHostedTerminal(t, strings.Join(rows, "\r\n"))
	h.end(0)
	h.shows("⏎ Resume", "row 2", "row 9")
	h.mouse(64, 5, 5, "M")
	h.shows("⏎ Resume", "row 0", "row 1", "row 9")
	h.mouse(65, 5, 5, "M")
	h.shows("⏎ Resume", "row 2", "row 9")
}

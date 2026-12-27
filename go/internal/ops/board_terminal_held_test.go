package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func (h *hostedTerminal) end(code int32) {
	h.b.Apply(h.link.Ended(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerExited, Exit: ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: code}}))
	h.draw()
}

func (h *hostedTerminal) text() string { return strings.Join(frameText(h.draw()), "\n") }

// answeringCore is a Core that gives the member's terminal, with more in its
// answer, and keeps every request.
func answeringCore(t *testing.T, more string) (*Core, func() string) {
	requests := filepath.Join(t.TempDir(), "requests")
	core := fakeTMT(t, `request=$(cat); printf '%s\n' "$request" >> '`+requests+`'
case "$request" in
*capabilities*) printf '%s\n' '{"operations":["terminal.stream"]}' ;;
*) printf '%s\n' '{"identityId":"`+sceneMember+`","host":"pty","socket":"/private/test.sock","pane":"pty_test","paused":false`+more+`}' ;;
esac`)
	return core, func() string { raw, _ := os.ReadFile(requests); return string(raw) }
}

// locate runs the board's own question about the framed member.
func (h *hostedTerminal) locate(core *Core, memo *ReadMemo) (frame bool) {
	h.t.Helper()
	h.b.app.terminal.recheck(sceneMember)
	job, ok := h.b.app.memberStreamJob()
	if !ok {
		h.t.Fatal("Core is not asked")
	}
	return h.b.Apply(job.RunRemembered(core, memo, func(BoardEvent) {}))
}

// Every kind of choice has an action: one that is drawn and does nothing
// left an ended member without a way on (#8832).
func TestEveryChoiceOfTheMemberFrameActs(t *testing.T) {
	for kind := frameHitKind(0); kind < hitKinds; kind++ {
		if h := newHostedTerminal(t, "old"); !h.b.app.frameAct(frameHit{kind: kind}) {
			t.Errorf("kind %d has no action", kind)
		}
	}
	if newHostedTerminal(t, "old").b.app.frameAct(frameHit{kind: hitKinds}) {
		t.Error("an unknown kind passes for an action")
	}
}

func TestAChoiceOnARunningMemberShowsItsResultUntilTheNextKey(t *testing.T) {
	h := newHostedTerminal(t, "old")
	h.b.app.frameAct(frameHit{kind: hitPages})
	runJobs(t, h.b.app, fakeTMT(t, `[ "$*" = "page open --json" ] || exit 8
printf '%s\n' '{"error":{"code":"COLAB_DOWN","message":"Pages is not running."}}'; exit 1`))
	if text := h.text(); !strings.Contains(text, "Pages is not running.") {
		t.Fatalf("no reason in\n%s", text)
	}
	h.input("x")
	if text := h.text(); strings.Contains(text, "Pages is not running.") || h.sent() != "x" {
		t.Fatalf("the next key:\n%s", text)
	}
}

func TestAProgramThatRunsAgainTakesTheOpenView(t *testing.T) {
	for _, closed := range []bool{false, true} {
		h := newHostedTerminal(t, "old")
		core, _ := answeringCore(t, "")
		memo := NewReadMemo()
		h.locate(core, memo)
		h.end(0)
		if closed {
			h.b.Apply(h.link.Ended(ptyprotocol.ServerMessage{}))
		}
		if !h.locate(core, memo) {
			t.Fatal("the same answer as before the end paints no frame")
		}
		h.draw()
		link := h.b.SyncTerminal()
		if (link == h.link) == closed {
			t.Fatalf("closed %v: the stream was replaced: %v", closed, link != h.link)
		}
		if closed {
			h.link = link
			h.link.Snapshot(ptyprotocol.Size{Cols: 40, Rows: 10}, []byte("new"))
			h.show()
		}
		h.sent()
		h.input("b")
		if got := h.sent(); got != "b" {
			t.Fatalf("closed %v: the new program got %q", closed, got)
		}
	}
}

func TestAnAnswerFromBeforeTheEndIsNotBelieved(t *testing.T) {
	h := newHostedTerminal(t, "old")
	a := h.b.app
	a.terminal.recheck(sceneMember)
	job, _ := a.memberStreamJob()
	h.end(0)
	core, _ := answeringCore(t, "")
	a.Apply(job.Run(core))
	if a.terminalView().condition.kind != conditionExited {
		t.Fatal("the ended program passes for a running one")
	}
	if _, ok := a.memberStreamJob(); !ok {
		t.Fatal("Core is not asked again")
	}
}

// reopen leaves the frame and opens it again, before Core has answered.
func (h *hostedTerminal) reopen() {
	h.b.app.closeMemberFrame()
	h.b.SyncTerminal()
	h.b.app.openMemberFrame(sceneMember)
	h.draw()
	h.b.SyncTerminal()
}

func TestTypingWhileTheViewConnectsIsKeptAndSentOnce(t *testing.T) {
	h := newHostedTerminal(t, "old")
	core, _ := answeringCore(t, "")
	memo := NewReadMemo()
	h.locate(core, memo)
	h.reopen()
	h.input("h")
	h.input("\x1b[200~i\nj\x1b[201~")
	if text := h.text(); !strings.Contains(text, "Your typing is kept") {
		t.Fatalf("no word about it in\n%s", text)
	}
	if !h.locate(core, memo) {
		t.Fatal("the same answer as last time opens no stream")
	}
	h.draw()
	h.link = h.b.SyncTerminal()
	h.input("k")
	// The program asked for bracketed pastes: the kept one is sent as such.
	h.link.Snapshot(ptyprotocol.Size{Cols: 40, Rows: 10}, []byte("\x1b[?2004hready"))
	h.show()
	h.input("l")
	if got := h.sent(); got != "h\x1b[200~i\nj\x1b[201~kl" && got != "h\x1b[200~i\rj\x1b[201~kl" {
		t.Fatalf("sent %q", got)
	}
	if text := h.text(); strings.Contains(text, "Your typing is kept") {
		t.Fatalf("still waiting in\n%s", text)
	}
}

func TestKeptTypingHasALimitAndIsNeverDroppedInSilence(t *testing.T) {
	h := newHostedTerminal(t, "old")
	h.reopen()
	h.input("a")
	h.b.Input(tui.Event{Kind: tui.EventPaste, Paste: strings.Repeat("x", heldInputLimit)})
	h.input("b")
	if text := h.text(); !strings.Contains(text, "the last part was not sent") {
		t.Fatalf("no limit in\n%s", text)
	}
	core, _ := answeringCore(t, "")
	h.locate(core, nil)
	h.draw()
	h.link = h.b.SyncTerminal()
	h.link.Snapshot(ptyprotocol.Size{Cols: 40, Rows: 10}, []byte("ready"))
	h.show()
	if got := h.sent(); got != "a" {
		t.Fatalf("sent %d bytes", len(got))
	}

	h.reopen()
	h.input("c")
	h.input("\x07")
	if a := h.b.app; a.isFramed() || a.notice == nil || !strings.HasPrefix(a.notice.text, "Not sent to ") {
		t.Fatalf("left without a word: %+v", a.notice)
	}

	h.b.app.openMemberFrame(sceneMember)
	h.input("d")
	ended, _ := answeringCore(t, `,"ended":{"code":0}`)
	h.locate(ended, nil)
	if text := h.text(); !strings.Contains(text, "Not sent: ") || h.b.app.terminal.held != nil {
		t.Fatalf("an ended program swallowed the typing:\n%s", text)
	}

	h = newHostedTerminal(t, "old")
	h.reopen()
	h.input("e")
	h.answered(located{kind: locatedNoStream, unknown: true})
	if a := h.b.app; a.isFramed() || a.notice == nil || !strings.HasPrefix(a.notice.text, "Your typing was not sent. ") {
		t.Fatalf("a terminal that is gone swallowed the typing: %+v", a.notice)
	}
}

// Core's reason for a refusal ends with what the program said (#8832).
func TestTheWholeReasonOfARefusalShows(t *testing.T) {
	h := newHostedTerminal(t, "old")
	ended, _ := answeringCore(t, `,"ended":{"code":1}`)
	h.locate(ended, nil)
	h.b.app.frameAct(frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchResume})
	runJobs(t, h.b.app, fakeTMT(t, `printf '%s\n' '{"error":{"code":"TERMINAL_RELAUNCH_FAILED","message":"The relaunched command ended before it started (exit status 1); the terminal is kept.\n\u001b[31merror:\u001b[0m worker has no remembered session to resume. Start fresh with: tmt run worker"}}'; exit 1`))
	text := strings.Join(strings.Fields(strings.NewReplacer("│", " ").Replace(h.text())), " ")
	if !strings.Contains(text, "the terminal is kept. error: worker has no remembered session to resume. Start fresh with: tmt run worker") {
		t.Fatalf("the reason is cut:\n%s", h.text())
	}
}

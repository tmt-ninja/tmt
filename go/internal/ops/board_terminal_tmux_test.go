package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestARefusedTmuxViewKeepsTheCommandReadable(t *testing.T) {
	tab := terminalTab{}
	tab.openFrame("member")
	tab.open = &openStream{identity: "member", epoch: 3, view: terminalView{condition: condition{kind: conditionConnecting}}}
	why := "worker is not the active pane. Go to it in a terminal with: tmt focus -- worker"
	if !tab.apply(3, streamEvent{kind: "denied", lost: why}) {
		t.Fatal("the refusal was dropped")
	}
	view := tab.open.view
	if !view.condition.ended() || streamOver(view.condition) != why {
		t.Fatalf("the frame says %q", streamOver(view.condition))
	}
	if word, ok := (memberTerm{tmux: true, suspended: true}).tmuxState(); !ok || !strings.HasSuffix(word, "type fg") {
		t.Fatalf("a member paused in tmux says %q", word)
	}
	if word, ok := (memberTerm{tmux: true, suspended: true, held: true}).tmuxState(); !ok || strings.Contains(word, "fg") || !strings.Contains(word, "restart") {
		t.Fatalf("a member that a signal paused in tmux says %q", word)
	}
	row := Obj("session", Obj("activity", Obj("state", "paused", "holdsTerminal", true)))
	if got := ObservedActivityOf(row); got.Phase != PhasePaused || !got.HoldsTerminal {
		t.Fatalf("the activity of a member that a signal paused: %+v", got)
	}
	if _, ok := (memberTerm{tmux: true}).tmuxState(); ok {
		t.Fatal("a running tmux member is not paused")
	}
}

// A restart from another terminal shows in the open frame soon, not at the next
// ordinary read.
func TestAFrameThatNamesTheRestartLooksForItOften(t *testing.T) {
	every := 5 * time.Second
	b := &BoardSession{app: &boardApp{view: &boardView{}}, refresh: &every}
	b.app.terminal.openFrame("member")
	for _, test := range []struct {
		term memberTerm
		want time.Duration
	}{
		{memberTerm{tmux: true}, every},
		{memberTerm{tmux: true, suspended: true}, every},
		{memberTerm{tmux: true, suspended: true, held: true}, heldRefresh},
	} {
		b.app.terminal.located("member", located{kind: locatedStream, term: test.term}, 0)
		if got := b.Refresh(); got == nil || *got != test.want {
			t.Errorf("%+v: read again every %v, want %v", test.term, got, test.want)
		}
	}
	if b.refresh = nil; b.Refresh() != nil {
		t.Error("a board that never refreshes does")
	}
}

// Keys from before the question, and from just after it, were meant for the
// member. They never make its pane the active one for everybody.
func TestOnlyAKeyForTheQuestionAnswersIt(t *testing.T) {
	h := newHostedTerminal(t, "old")
	core, _ := answeringCore(t, "")
	h.reopen()
	for _, key := range []string{"y", "\r"} {
		h.input(key)
	}
	h.locate(core, nil)
	h.draw()
	h.link = h.b.SyncTerminal()
	h.link.Snapshot(ptyprotocol.Size{Cols: 40, Rows: 10}, nil)
	h.b.Apply(h.link.Asks())
	if text := h.text(); !strings.Contains(text, "Show it") {
		t.Fatalf("no question in\n%s", text)
	}
	for _, key := range []string{"y", "\r", "\x1b[200~y\n\x1b[201~"} {
		h.input(key)
	}
	if got := h.sent(); got != "" || h.b.app.terminalView().condition.kind != conditionAsks {
		t.Fatalf("typing sent %q and the question is %v", got, h.b.app.terminalView().condition.kind)
	}
	h.b.app.terminal.typedAt = time.Now().Add(-typingGap)
	h.input("\r")
	if got := h.sent(); got != ptyprotocol.ActivateYes {
		t.Fatalf("Enter at the question sends %q", got)
	}
}

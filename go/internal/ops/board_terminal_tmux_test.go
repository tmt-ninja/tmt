package ops

import (
	"strings"
	"testing"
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
	if _, ok := (memberTerm{tmux: true}).tmuxState(); ok {
		t.Fatal("a running tmux member is not paused")
	}
}

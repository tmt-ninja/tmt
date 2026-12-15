package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// With agent A's chat focused, clicking agent B's row selects B and gives
// the keys to the list, as the Rust board did; A's open message keeps its
// draft and no input box keeps the keys (#7776).
func TestClickingAnotherAgentLeavesTheChat(t *testing.T) {
	for _, composing := range []bool{false, true} {
		a := sceneCase(t, "agents-multi-squad", boardLooks()[0].look)
		draw := func() {
			b := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 40))
			a.renderFrame(b)
		}
		draw()
		first := *a.workspace.Selected
		a.focus = 1
		if composing {
			a.composeTalk(first, "worker", "product")
			a.input.text.Insert("kept for A", 1<<20)
		}
		draw()
		var other *boardHit
		for i, h := range a.hits {
			if h.kind == hitRow && h.target.Kind == TargetMember && h.target != first {
				other = &a.hits[i]
				break
			}
		}
		if other == nil {
			t.Fatal("no second agent row")
		}
		clickAt(a, tui.NewRect(other.area.X+2, other.area.Y, 1, 1))
		draw()
		if a.workspace.Selected == nil || *a.workspace.Selected != other.target {
			t.Fatalf("composing=%v: the click did not select B: %+v", composing, a.workspace.Selected)
		}
		if a.focus != 0 || a.input != nil || a.composerFocused() {
			t.Fatalf("composing=%v: focus=%d input=%v composerFocused=%v", composing, a.focus, a.input != nil, a.composerFocused())
		}
		if composing {
			key := a.composer.drafts
			kept := false
			for k, draft := range key {
				kept = kept || draft.text.String() == "kept for A" && k.recipient != ""
			}
			if !kept {
				t.Fatal("A's draft was not kept")
			}
		}
		// The list takes the next key: Up leaves B.
		a.key(plainKey(tui.KeyCode{Kind: tui.KeyUp}))
		if *a.workspace.Selected == other.target {
			t.Fatalf("composing=%v: Up did not move the list", composing)
		}
	}
}

// A press on the Chat input focuses it with the list or the transcript
// focused, opening the kept draft with the caret under the pointer; a later
// press inside the open composer moves the caret and keeps it open (#7786).
func TestClickingTheChatInputFocusesIt(t *testing.T) {
	for _, focus := range []int{0, 1} {
		a := sceneCase(t, "agents-multi-squad", boardLooks()[0].look)
		draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 40))) }
		draw()
		pressKey(a, tui.KeyEnter, 0)
		if a.input == nil || a.input.draftKey == nil {
			t.Fatal("Enter did not open the selected member's composer")
		}
		a.paste("hello kept draft")
		pressKey(a, tui.KeyEsc, 0)
		a.focus = focus
		draw()
		if a.input != nil || a.composerFocused() {
			t.Fatal("the composer is still open")
		}
		if a.inputBand == nil || a.inputViewport == nil {
			t.Fatal("no painted composer")
		}
		area := *a.inputViewport
		clickAt(a, tui.NewRect(area.X+3, area.Y, 1, 1))
		if a.input == nil || !a.composerFocused() {
			t.Fatalf("focus %d: the press did not focus the composer", focus)
		}
		if text := a.input.text.String(); text != "hello kept draft" {
			t.Fatalf("focus %d: composer holds %q", focus, text)
		}
		if caret := a.input.text.Cursor(); caret != 3 {
			t.Fatalf("focus %d: caret at %d, want 3 under the pointer", focus, caret)
		}
		draw()
		area = *a.inputViewport
		clickAt(a, tui.NewRect(area.X+8, area.Y, 1, 1))
		if a.input == nil || !a.composerFocused() || a.input.text.Cursor() != 8 {
			t.Fatalf("focus %d: a press inside the open composer closed it or left the caret (input %v)", focus, a.input != nil)
		}
		// Typing goes to the composer, not the list.
		a.key(plainKey(tui.KeyCode{Kind: tui.KeyChar, Char: 'X'}))
		if text := a.input.text.String(); text != "hello keXpt draft" {
			t.Fatalf("focus %d: typing gave %q", focus, text)
		}
	}
}

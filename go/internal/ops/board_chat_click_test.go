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

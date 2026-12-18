package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"strings"
	"testing"
)

func TestAgentAttentionReview(t *testing.T) {
	for _, w := range []uint16{60, 80, 100, 160} {
		a := populatedBoard(t, boardLooks()[0].look, 2, 8)
		s := a.snapshot()
		one, two := &s.Roster.Squads[0], &s.Roster.Squads[1]
		id := one.Members[0]
		second := two.Members[0]
		two.Members = append(two.Members, id)
		two.MemberStates[id] = OpsMembershipState{Waiting: true}
		first := memberTarget(&one.RoomID, id)
		alt := memberTarget(&two.RoomID, id)
		other := memberTarget(&two.RoomID, second)
		s.Rows[alt] = s.Rows[first]
		s.Rows[other].Set("waitingOnYou", []any{Obj("requestId", "pending", "preview", "Check the totals")})
		a.workspace.Selected = &alt
		draw := func() string { return screenOf(a, w, 24) }
		open := func() {
			a.key(plainKey(tui.CharKey('N')))
			if a.menu == nil || a.menu.attention == nil {
				t.Fatal("no focus menu")
			}
		}
		draw()
		open()
		if len(a.menu.entries) != 2 || a.menu.attention.items[id].target != first {
			t.Fatalf("wrong link or duplicate: %v", a.menu.entries)
		}
		if screen := draw(); !strings.Contains(screen, "Needs attention") {
			t.Fatal(screen)
		}
		a.paste("totals")
		if len(a.menu.entries) != 1 || a.menu.entries[0].id != second || *a.workspace.Selected != alt {
			t.Fatal("preview changed selection or missed question")
		}
		draw()
		pressKey(a, tui.KeyEsc, 0)
		if a.menu != nil || *a.workspace.Selected != alt {
			t.Fatal("cancel should preserve link")
		}
		open()
		draw()
		pressKey(a, tui.KeyEnter, 0)
		if *a.workspace.Selected != first || a.input != nil {
			t.Fatal("jump missed the blocked link")
		}
		open()
		pressKey(a, tui.KeyDown, 0)
		draw()
		if !a.menu.attention.buttons[1].IsEmpty() {
			clickAt(a, a.menu.attention.buttons[1])
		} else {
			a.key(tui.NewKeyEvent(tui.CharKey('t'), tui.KeyModControl))
		}
		if a.input == nil || *a.workspace.Selected != other || len(a.jobs) > 0 {
			t.Fatal("chat did not open in place")
		}
		a.input = nil
		open()
		draw()
		delete(s.Rows, first)
		pressKey(a, tui.KeyEnter, 0)
		if *a.workspace.Selected != other || a.menu != nil || a.input != nil {
			t.Fatal("stale item moved to another link")
		}
	}
}

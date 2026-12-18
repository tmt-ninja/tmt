package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"strings"
	"testing"
)

func TestAgentsGoToPagesAndPeople(t *testing.T) {
	for _, width := range []uint16{60, 80, 100, 160, 188} {
		a := dispatchScene(t, boardLooks()[0].look)
		draw := func() string { return screenOf(a, width, 32) }
		goTo := func() { a.key(tui.NewKeyEvent(tui.CharKey('p'), tui.KeyModControl)) }
		find := func(query string) {
			t.Helper()
			for _, r := range query {
				a.key(plainKey(tui.CharKey(r)))
			}
			if a.menu == nil || len(a.menu.entries) != 1 || a.menu.entries[0].kind != choiceAction {
				t.Fatalf("failed to find %q: %s", query, draw())
			}
			draw()
			pressKey(a, tui.KeyEnter, 0)
		}
		draw()
		if a.goToHit.IsEmpty() {
			t.Fatal("no button")
		}
		clickAt(a, a.goToHit)
		if a.menu == nil || !strings.Contains(draw(), "Go to") {
			t.Fatal("no menu")
		}
		find("hot pairs")
		if !a.orch.matrix.heat {
			t.Fatal("no heat")
		}
		draw()
		goTo()
		find("savings")
		if !a.showImpact() {
			t.Fatal("no report")
		}
		draw()
		goTo()
		find("@night-1")
		if a.tab != TabAgents || a.workspace.Selected.Identity != orchRosterID(6) || a.input == nil || a.input.compose != composeTalk || len(a.jobs) > 0 {
			t.Fatalf("no Talk or unsafe send: %s", draw())
		}
		goTo()
		if a.menu != nil {
			t.Fatal("stole composer input")
		}
	}
}

func TestAgentsGoToFlowAndStaleTargets(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	draw := func() string { return screenOf(a, 160, 36) }
	draw()
	a.openGoTo()
	a.paste("globe")
	if a.menu == nil || len(a.menu.entries) != 1 {
		t.Fatal(draw())
	}
	pressKey(a, tui.KeyEnter, 0)
	if !a.flow.open || a.flow.view != flowGlobe {
		t.Fatal("no globe")
	}
	a = dispatchScene(t, boardLooks()[0].look)
	draw()
	a.openGoTo()
	a.paste("@night-1")
	draw()
	a.snapshot().Roster.Members[orchRosterID(6)].Name = "new name"
	pressKey(a, tui.KeyEnter, 0)
	if a.input != nil || a.tab != TabActivity || len(a.jobs) != 0 || a.notice == nil {
		t.Fatal("followed a stale row")
	}
}

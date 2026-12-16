package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"strconv"
	"strings"
	"testing"
)

func TestBoardRowActionsWalk(t *testing.T) {
	for _, width := range []uint16{160, 100, 80, 60} {
		t.Run(strconv.Itoa(int(width)), func(t *testing.T) {
			t.Parallel()
			a := sceneBoard(t, boardLooks()[0].look)
			a.workspace.Selected = ptr(squadTarget(sceneRoom))
			draw := func() string {
				b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				a.renderFrame(b)
				lines, _ := encodeFrame(b)
				return strings.Join(lines, "\n")
			}
			draw()
			for _, h := range a.hits {
				if h.kind == hitRow && h.target.Kind == TargetMember {
					a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseRight, Column: h.area.X + 1, Row: h.area.Y})
					break
				}
			}
			if a.menu == nil || a.workspace.Selected.Identity != sceneMember {
				t.Fatal("right click did not select the agent and open Actions")
			}
			last := len(a.menu.entries) - 1
			if last < 5 || a.menu.entries[last].label != "Checklist" {
				t.Fatalf("missing actions or Checklist (%d)", last)
			}
			check := func(i int) {
				t.Helper()
				screen := draw()
				if a.menu == nil || a.menu.selected != i {
					t.Fatalf("expected selection %d", i)
				}
				if label := a.menu.entries[i].label; !strings.Contains(screen, "›"+label) {
					t.Fatalf("invisible selection %d %q\n%s", i, label, screen)
				}
			}
			down := plainKey(tui.KeyCode{Kind: tui.KeyDown})
			up := plainKey(tui.KeyCode{Kind: tui.KeyUp})
			check(0)
			a.key(up)
			check(0)
			for i := 1; i <= last; i++ {
				a.key(down)
				check(i)
			}
			a.key(down)
			check(last)
			a.key(plainKey(tui.KeyCode{Kind: tui.KeyTab}))
			check(last)
			for i := last - 1; i >= 0; i-- {
				a.key(up)
				check(i)
			}
			for range last {
				a.key(down)
			}
			check(last)
			a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
			if a.menu != nil || a.roomChecklist == nil || !a.roomChecklist.active || a.roomChecklist.room != nil {
				t.Fatal("expected Checklist room picker")
			}
		})
	}
}

func TestBoardRowActionsSettingsAndClick(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.workspace.Selected = ptr(squadTarget(sceneRoom))
	settings := &BoardSettings{}
	o := newSettingsOverlay(settings)
	o.picks = configPicks(settings)
	o.ui = newPickerState(settingsListRows(settings, o.picks, nil))
	a.settings = o
	draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36))) }
	draw()
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if a.menu == nil || a.settings != nil {
		t.Fatal("Settings did not open Actions")
	}
	a.menu.step(len(a.menu.entries))
	draw()
	for _, row := range a.menu.surface.state.frame.List.Geometry {
		if row.ID == "entry-"+strconv.Itoa(a.menu.selected) {
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: row.Visible.X, Row: row.Visible.Y})
			break
		}
	}
	if c := a.roomChecklist; c == nil || !c.active || c.room == nil || string(*c.room) != sceneRoom {
		t.Fatal("expected selected squad Checklist")
	}
}

func TestBoardRowActionsBindingRefresh(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	keys := Bindings{"M": mustParseAction("menu"), "R": mustParseAction("refresh")}
	a.snapshot().Sections = map[OpsTarget]map[OpsKeyScope]WorkspaceKeys{*a.workspace.Selected: {ScopeMember: {Bindings: keys}}}
	draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36))) }
	press := func(r rune) { a.key(plainKey(tui.CharKey(r))) }
	draw()
	press('M')
	if a.menu == nil {
		t.Fatal("configured menu key did not open Actions")
	}
	draw()
	keys["R"] = mustParseAction("help")
	press('R')
	if a.menu != nil || a.refreshWanted || a.help != nil || a.notice == nil {
		t.Fatal("ran a stale or substituted binding")
	}
	draw()
	press('M')
	draw()
	press('R')
	if a.menu != nil || a.help == nil {
		t.Fatal("fresh menu did not run the new binding")
	}
}

func TestBoardRowActionsStaleTarget(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36)))
	a.perform(mustParseAction("menu"))
	if a.menu == nil {
		t.Fatal("menu binding did not open Actions")
	}
	a.menu.step(len(a.menu.entries))
	a.workspace.Selected = ptr(poolTarget())
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if a.menu != nil || a.roomChecklist != nil || a.notice == nil {
		t.Fatal("stale choice reached another row")
	}
}

func TestBindingProjectionSettings(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	keys := WorkspaceKeys{Bindings: Bindings{"R": mustParseAction("refresh")}, Sources: map[string]string{}}
	a.snapshot().Sections = map[OpsTarget]map[OpsKeyScope]WorkspaceKeys{*a.workspace.Selected: {ScopeMember: keys}}
	var p bindingProjection
	resolve := func() Bindings {
		return p.resolve(keys, a.tab, ScopeMember, true)
	}
	if got := resolve(); got["R"] != keys.Bindings["R"] || got["b"] == nil {
		t.Fatal("expected section override and factory range key")
	}
	if n := testing.AllocsPerRun(50, func() { resolve() }); n != 0 {
		t.Fatalf("unchanged binding table allocated %.0f times", n)
	}
	keys.Bindings["R"] = mustParseAction("help")
	keys.Sources["b"] = "section"
	if got := resolve(); got["R"] != keys.Bindings["R"] || got["b"] != nil {
		t.Fatal("in-place binding and source edits must invalidate the table")
	}
}

func TestPaintBindingsExpireBeforeInput(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	keys := WorkspaceKeys{Bindings: Bindings{"R": mustParseAction("help")}, Sources: map[string]string{}}
	a.snapshot().Sections = map[OpsTarget]map[OpsKeyScope]WorkspaceKeys{*a.workspace.Selected: {a.scope(): keys}}
	a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 40)))
	keys.Bindings["R"] = mustParseAction("refresh")
	a.key(plainKey(tui.CharKey('R')))
	if !a.refreshWanted {
		t.Fatal("input used stale help binding after the paint")
	}
}

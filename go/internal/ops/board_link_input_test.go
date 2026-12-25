package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestShortReaderCentersActionsAndKeepsTarget(t *testing.T) {
	for _, title := range []string{"Link", "File", "Command", "worker"} {
		t.Run(title, func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			a.opener = []string{"oracle-open", "{url}"}
			a.references.agents = map[string]inventoryAgent{sceneMember: {name: "worker", canonical: "worker"}}
			drawSized(a, 80, 9)
			anchor := tui.NewRect(2, 4, 5, 1)
			switch title {
			case "Link":
				a.linkPopover("https://example.com/docs", anchor)
			case "File":
				a.filePopover("/tmp/notes.txt", anchor)
			case "Command":
				a.commandPopover(shownCommand{shown: "pwd", text: "pwd"}, anchor)
			case "worker":
				a.openMemberMenu(sceneMember, anchor)
			}
			check := func() {
				t.Helper()
				screen := screenOf(a, 80, 9)
				if a.menu == nil || a.menu.title != title || a.menu.anchor == nil || *a.menu.anchor != anchor || !strings.Contains(screen, title) {
					t.Fatal(screen)
				}
				frame := a.menu.surface.state.frame
				if frame == nil || frame.List == nil || len(frame.List.Geometry) == 0 || frame.Areas.Outer.X != 16 ||
					frame.Areas.Outer.Y != (9-frame.Areas.Outer.Height)/2 {
					t.Fatalf("missing centered choices\n%s", screen)
				}
			}
			check()
			if title != "worker" {
				rows := a.menu.surface.state.frame.List.Geometry
				last := len(a.menu.entries) - 1
				if rows[len(rows)-1].ID != menuRowID(last) || a.menu.entries[last].label != "Show full" {
					t.Fatal("Show full is not visible")
				}
				clickAt(a, rows[len(rows)-1].Visible)
				screen := screenOf(a, 80, 9)
				if _, at, ok := a.destinationFullMenu(); !ok || at != anchor || !strings.Contains(screen, "Full ") {
					t.Fatal(screen)
				}
				pressKey(a, tui.KeyEsc, 0)
				check()
			}
			drawSized(a, 80, 36)
			if a.menu.surface.state.frame.Areas.Outer.Y != anchor.Bottom() {
				t.Fatal("menu did not return to its anchor")
			}
			pressKey(a, tui.KeyEsc, 0)
			if a.menu != nil || len(a.jobs) != 0 {
				t.Fatal("viewing actions ran a command or left the menu open")
			}
		})
	}
}

func TestReaderResizeCannotLeaveInvisibleActions(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	drawSized(a, 80, 24)
	a.filePopover("/tmp/example", tui.NewRect(10, 10, 2, 1))
	drawSized(a, 80, 24)
	if a.menu == nil {
		t.Fatal("file actions did not open")
	}
	drawSized(a, 80, 5)
	if a.menu != nil || a.notice == nil || !strings.Contains(a.notice.text, "Enlarge") || len(a.jobs) != 0 {
		t.Fatal("invisible actions after resize")
	}
}

func TestBoardOutputRestrictsTerminalLinksToWebAddresses(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "links", "response", "Read [docs](https://example.com/x?a=1) or [mail](mailto:a@example.com) or [bad](javascript:alert(1)) now")}
	b := &BoardSession{app: a}
	frame := b.Draw(160, 36)
	links := b.TerminalLinks()
	if len(links) != 4 {
		t.Fatalf("linked cells = %v", links)
	}
	for pos, open := range links {
		if !strings.Contains("docs", frame.At(pos.X, pos.Y).Symbol) || !strings.HasSuffix(open, ";https://example.com/x?a=1\x1b\\") {
			t.Fatalf("invalid link %q at %v", open, pos)
		}
	}
}

// In the reader, → focuses the first link and Enter opens its popover; a
// press on a mention opens the member's menu, whose Show in Agents selects
// the member.
func TestReaderLinksOpenTheirPopoverAndMenus(t *testing.T) {
	url := "https://docs.example.com/guide"
	app := sceneBoard(t, boardLooks()[0].look)
	app.opener = []string{"oracle-open", "{url}"}
	app.references.agents = map[string]inventoryAgent{sceneMember: {name: "worker", canonical: "worker"}}
	app.view.replies = []*Object{Obj("recipientId", sceneMember, "requestId", "links", "response", "Read [the guide]("+url+") and ask #tmt:worker.")}
	app.focus = 1
	drawSized(app, 120, 36)
	pressKey(app, tui.KeyRight, 0)
	if app.links.focused == nil || app.links.focused.target.kind != linkURL {
		t.Fatalf("→ focuses the link: %+v", app.links.focused)
	}
	pressKey(app, tui.KeyEnter, 0)
	if app.menu == nil || app.menu.title != "Link" || app.menu.entries[1].label != "Open" {
		t.Fatalf("Enter opens the link popover: %+v", app.menu)
	}
	pressKey(app, tui.KeyEsc, 0)
	if app.menu != nil {
		t.Fatal("Esc closes the popover")
	}
	drawSized(app, 120, 36)
	var mention *linkHit
	for index := range app.links.hits {
		if app.links.hits[index].target.kind == linkMember {
			mention = &app.links.hits[index]
		}
	}
	if mention == nil {
		t.Fatal("the mention is painted")
	}
	// In the transcript a press may start a selection; its release on the link opens it.
	app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: mention.area.X, Row: mention.area.Y})
	app.mouse(tui.MouseEvent{Kind: tui.MouseUp, Button: tui.MouseLeft, Column: mention.area.X, Row: mention.area.Y})
	if app.menu == nil || app.menu.title != "worker" || app.menu.entries[len(app.menu.entries)-1].label != "Show in Agents" {
		t.Fatalf("a click opens the member's menu: %+v", app.menu)
	}
	app.menu.selected = len(app.menu.entries) - 1
	pressKey(app, tui.KeyEnter, 0)
	if app.menu != nil || app.focus != 0 || app.workspace.Selected == nil || app.workspace.Selected.Identity != sceneMember {
		t.Fatalf("Show in Agents selects the member: %+v", app.workspace.Selected)
	}
}

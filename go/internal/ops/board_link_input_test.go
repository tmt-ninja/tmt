package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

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

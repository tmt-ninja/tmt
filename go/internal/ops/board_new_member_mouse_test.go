package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func clickAt(app *boardApp, area tui.Rect) {
	app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: area.X, Row: area.Y})
	app.mouse(tui.MouseEvent{Kind: tui.MouseUp, Button: tui.MouseLeft, Column: area.X, Row: area.Y})
}

func TestClicksOpenAFieldsListChooseARowAndPickKeep(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.workspaceAction("NewMember")
	app.finishedNewMemberLoad(newMemberLoaded(t), nil)
	app.modal = true
	c := app.newMember
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 48))) }
	find := func(kind string, slot memberSlot, saved bool) tui.Rect {
		t.Helper()
		for _, hit := range c.hits.fields {
			if hit.kind == kind && (kind != "slot" || hit.slot == slot) && (kind != "keep" || hit.saved == saved) {
				return hit.area
			}
		}
		t.Fatalf("no painted %s %v", kind, slot)
		return tui.Rect{}
	}
	paint()
	clickAt(app, find("slot", slotTool, false))
	if c.list == nil || c.list.slot != slotTool || c.at != focusSlot(slotTool) {
		t.Fatalf("list = %+v at %+v", c.list, c.at)
	}
	paint()
	choice := c.rows()[0]
	clickAt(app, find("choice", 0, false))
	if c.list != nil || choice.value == nil || c.draft.text(slotTool) != *choice.value {
		t.Fatalf("chose %q, list %+v", c.draft.text(slotTool), c.list)
	}
	paint()
	clickAt(app, find("more", 0, false))
	if !c.more {
		t.Fatal("More expands")
	}
	paint()
	clickAt(app, find("keep", 0, !c.draft.saved))
	want := c.draft.saved
	paint()
	clickAt(app, find("keep", 0, !want))
	if c.draft.saved == want {
		t.Fatal("a Keep choice sets the lifetime")
	}
	paint()
	if c.hits.first == nil {
		t.Fatal("Cancel is painted")
	}
	clickAt(app, *c.hits.first)
	if app.newMember != nil && app.newMember.shown {
		t.Fatal("Cancel closes the form")
	}
}

func TestClickingEditsCancelClosesIt(t *testing.T) {
	app := editCase(t, "edit-member-rename", boardLooks()[0].look)
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 48)))
	e := app.newMember.edit
	last := e.hits.Buttons[len(e.hits.Buttons)-1]
	if last == nil {
		t.Fatal("Cancel is painted")
	}
	clickAt(app, *last)
	if app.newMember != nil && app.newMember.shown {
		t.Fatal("Cancel closes Edit")
	}
}

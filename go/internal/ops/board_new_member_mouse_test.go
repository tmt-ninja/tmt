package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func clickAt(app *boardApp, area tui.Rect) {
	app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: area.X, Row: area.Y})
	app.mouse(tui.MouseEvent{Kind: tui.MouseUp, Button: tui.MouseLeft, Column: area.X, Row: area.Y})
}

func TestPaintedModalMouse(t *testing.T) {
	for _, scene := range []string{"switch-tool-form", "new-member-form", "edit-member-form", "crud-rename-fields", "review", "result", "close-member-confirm"} {
		t.Run(scene, func(t *testing.T) {
			a := sceneCase(t, scene, boardLooks()[0].look)
			screenOf(a, 160, 48)
			if a.inputBand == nil || a.inputBand.Contains(tui.Position{}) {
				t.Fatal("missing centered modal")
			}
			selected := *a.workspace.Selected
			a.jobs = nil
			clickAt(a, tui.NewRect(0, 0, 1, 1))
			if *a.workspace.Selected != selected || len(a.jobs) != 0 || a.switchTool != nil && a.switchTool.shown || a.newMember != nil && a.newMember.shown || a.form != nil && a.form.shown {
				t.Fatal("outside click must only close the modal")
			}
		})
	}
}

func TestPaintedWorkspaceEditor(t *testing.T) {
	a := sceneCase(t, "crud-rename-fields", boardLooks()[0].look)
	a.input.text = tui.NewEditor("alpha")
	screenOf(a, 160, 48)
	r := a.form.editorArea
	if r.Width < 5 || r.Height == 0 {
		t.Fatal("missing rename field")
	}
	r.X += 2
	clickAt(a, r)
	if a.input.text.Cursor() != 2 {
		t.Fatal("rename click should place the caret relative to the editor")
	}
}

func TestPaintedSwitchAndReviewControls(t *testing.T) {
	a := sceneCase(t, "switch-tool-form", boardLooks()[0].look)
	screenOf(a, 160, 48)
	c := a.switchTool
	if c.fieldHits[1] == nil || len(c.choices) == 0 {
		t.Fatal("no switch fields or choices")
	}
	clickAt(a, *c.fieldHits[1])
	if c.focus != 1 {
		t.Fatal("model field did not take focus")
	}
	choice := c.choices[0]
	clickAt(a, choice.area)
	if c.focus != choice.field || c.fields[choice.field].String() != choice.value {
		t.Fatal("choice did not populate the painted field")
	}
	screenOf(a, 160, 48)
	clickAt(a, *c.controls[controlFirst])
	if c.shown {
		t.Fatal("cancel did not hide the switch form")
	}
	a = sceneCase(t, "review", boardLooks()[0].look)
	screenOf(a, 160, 48)
	apply := a.form.controls[buttonApply]
	if apply == nil {
		t.Fatal("missing apply button")
	}
	a.jobs = nil
	clickAt(a, *apply)
	clickAt(a, *apply)
	if len(a.jobs) != 1 || a.form.stage != stagePending {
		t.Fatal("apply must submit exactly once")
	}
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

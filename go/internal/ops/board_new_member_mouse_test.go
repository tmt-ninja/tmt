package ops

import (
	"strings"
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

func TestSettingsLaunchTemplatesKeepCommandsReadableAndTargetTheFocusedField(t *testing.T) {
	a := sceneCase(t, "new-member-settings", boardLooks()[0].look)
	c := a.newMember
	c.loaded.config.document = mustParseTOML(t, `[launch.herdr]
argv = ["app", "x && y > /dev/null", "{session}", "{command}"]`)
	screen := screenOf(a, 80, 37)
	if !strings.Contains(screen, "Herdr · Ops override") || !strings.Contains(screen, "tmux · Core default") || strings.Contains(screen, "copy only") {
		t.Fatalf("missing effective launch sources:\n%s", screen)
	}
	if !strings.Contains(screenOf(a, 60, 37), "↑↓ host · Enter edit") {
		t.Fatal("host shortcuts disappeared at 60 columns")
	}
	if len(c.hits.fields) != 3 {
		t.Fatalf("host hits: %v", c.hits.fields)
	}
	clickAt(a, c.hits.fields[0].area)
	if c.draft.text(slotHost) != "herdr" || c.stage != memberStageHosts {
		t.Fatal("select the host without saving")
	}
	pressKey(a, tui.KeyEnter, 0)
	screen = screenOf(a, 80, 37)
	const argv = `["app","x && y > /dev/null","{session}","{command}"]`
	if c.template.String() != argv || !strings.Contains(screen, "x && y > /dev/null") || !strings.Contains(screen, "Ops override") {
		t.Fatal(screen)
	}
	if !strings.Contains(screenOf(a, 60, 37), "Tab · ^R reset · Esc") {
		t.Fatal("editor shortcuts disappeared at 60 columns")
	}
	pressKey(a, tui.KeyTab, 0)
	if c.focus == 0 || c.templateControls()[c.focus-1] != controlApply {
		t.Fatal("Tab should focus Save template")
	}
	a.paste("wrong field")
	if c.template.String() != argv {
		t.Fatal("paste changed a draft with a button focused")
	}
	pressKey(a, tui.KeyBackTab, 0)
	if c.focus != 0 {
		t.Fatal("Shift Tab should return to the editor")
	}
	screenOf(a, 80, 37)
	field := c.hits.fields[0].area
	field.X += 3
	clickAt(a, field)
	if c.template.Cursor() != 3 {
		t.Fatal("click should place the caret in the draft")
	}
	pressKey(a, tui.KeyEnter, 0)
	if c.focus == 0 || c.templateControls()[c.focus-1] != controlFirst {
		t.Fatal("Enter from text should keep Back as the safe first choice")
	}
	pressKey(a, tui.KeyEnter, 0)
	if c.stage != memberStageHosts {
		t.Fatal("Back should return to hosts")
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

func TestAgentsQuickControls(t *testing.T) {
	for _, look := range boardLooks() {
		for _, size := range [][2]uint16{{188, 53}, {160, 36}, {100, 32}, {80, 24}, {60, 24}} {
			a := sceneCaseAt(t, "usage-auto", look.look, size)
			draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))) }
			draw()
			if size[0] >= 160 {
				jump := a.agentPulse[2]
				if jump.area.IsEmpty() || jump.area.Bottom() > a.columns.area.Y {
					t.Fatalf("%v: missing working rail or hit overlap", size)
				}
				before := *a.workspace.Selected
				clickAt(a, jump.area)
				if *a.workspace.Selected != jump.target || before == *a.workspace.Selected {
					t.Fatalf("%v: jump %v -> %v want %v", size, before, a.workspace.Selected, jump.target)
				}
				draw()
				var label tui.Rect
				for _, c := range a.agentDock {
					if c.action == "MemberLabel" {
						label = c.area
					}
				}
				if label.IsEmpty() {
					t.Fatal("missing label button")
				}
				a.workspace.Selected = &before
				clickAt(a, label)
				if a.menu != nil {
					t.Fatal("stale action changed the new selection")
				}
				draw()
				clickAt(a, label)
				if a.menu == nil || a.menu.entries[0].label != "In progress" {
					t.Fatalf("status menu: %+v", a.menu)
				}
			}
			for _, scene := range []string{"new-member-form", "edit-member-form", "close-member-confirm", "crud-rename-fields", "tmux-setup-return"} {
				a = sceneCaseAt(t, scene, look.look, size)
				draw()
				pressKey(a, tui.KeyTab, 0)
				draw()
				pressKey(a, tui.KeyBackTab, 0)
				draw()
				if a.pointerCue != (tui.Rect{}) {
					t.Fatal("keyboard left a pointer cue")
				}
			}
		}
	}
}

func TestAgentsDriverPopover(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.driverKeys = &KeyObservation{Driver: KeyTmux}
	drawScene(a)
	a.key(plainKey(tui.CharKey('i')))
	drawScene(a)
	f := a.terminalKeys
	if f == nil || a.driverChipArea == nil || f.hits.Outer.Y != a.driverChipArea.Bottom() || f.hits.Outer.Right() != a.driverChipArea.Right() {
		t.Fatal("setup must open under the driver chip")
	}
	clickAt(a, f.hits.Fields[2])
	drawScene(a)
	pressKey(a, tui.KeyTab, 0)
	drawScene(a)
	if a.inputCaret == nil || !f.hits.Fields[4].Contains(*a.inputCaret) {
		t.Fatal("missing custom key caret")
	}
	row := f.hits.Fields[6]
	clickAt(a, tui.NewRect(row.X+36, row.Y, 1, 1))
	if f.action != 1 {
		t.Fatal("right-side click must advance one action")
	}
	clickAt(a, f.hits.Fields[1])
	drawScene(a)
	pressKey(a, tui.KeyTab, 0)
	if f.returnChoice != 1 || f.state.Focus != (tui.Focus{Kind: tui.FocusButtons}) {
		t.Fatal("Tab changed the chosen return key")
	}
	pressKey(a, tui.KeyEnter, 0)
	drawScene(a)
	if f.page != keysJump {
		t.Fatal("expected jump preview")
	}
	pressKey(a, tui.KeyEsc, 0)
	drawScene(a)
	if f.page != keysReturn || f.returnChoice != 1 {
		t.Fatal("Esc lost key")
	}
	clickAt(a, *f.hits.Buttons[2])
	if a.terminalKeys != nil || a.menu == nil || a.menu.title != "Terminal keys" {
		t.Fatal("advanced keys inaccessible")
	}
}

func TestAgentsDialogHoverIsNotApproval(t *testing.T) {
	a := sceneCase(t, "close-member-confirm", boardLooks()[0].look)
	drawScene(a)
	d := a.form
	h := d.close.hits
	r := *h.Buttons[0]
	before := d.review.Focus
	a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: r.X, Row: r.Y})
	drawScene(a)
	if a.pointerCue != r || before != d.review.Focus || d.close.painted[before.Index] != actCancel {
		t.Fatalf("hovered delete stole focus: %v %v %v", a.pointerCue, before, d.review.Focus)
	}
	pressKey(a, tui.KeyTab, 0)
	if d.close.painted[d.review.Focus.Index] != actDelete {
		t.Fatal("Tab did not reach delete")
	}
	pressKey(a, tui.KeyTab, tui.KeyModShift)
	pressKey(a, tui.KeyEnter, 0)
	if len(a.TakeJobs()) != 0 || a.form != nil && a.form.shown {
		t.Fatal("expected cancel without any submitted job")
	}
}

func TestAgentsHostPresetsStayAnchored(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.driver = "tmux"
	a.driverKeys = &KeyObservation{Driver: KeyTmux, ReturnKey: ptr("C-b G")}
	a.workspace.Selected = ptr(memberTarget(ptr(sceneRoom), sceneMember))
	drawScene(a)
	cfg, err := configAt(t, sceneConfig)
	if err != nil {
		t.Fatal(err)
	}
	o, err := openHostActionOverlay(cfg, a.hostActionSelection(), nil)
	if err != nil {
		t.Fatal(err)
	}
	o.hostList(true)
	a.settings = o
	drawScene(a)
	if o.ui.frame == nil || o.ui.frame.List == nil || a.driverChipArea == nil || o.ui.frame.Areas.Outer.Y != a.driverChipArea.Bottom() {
		t.Fatal("z presets must stay under the toolbar")
	}
	for _, row := range o.ui.frame.List.Geometry {
		if row.ID == "pick:host-right" {
			clickAt(a, row.Visible)
			drawScene(a)
			if o.editing == nil || o.prompt.frame.Areas.Outer.Y != a.driverChipArea.Bottom() || o.editing.input.String() != "swap right" {
				t.Fatal("preset did not preview in place")
			}
			if len(o.host.buttons) != 4 || o.host.buttons[1] == nil {
				t.Fatal("missing preview controls")
			}
			pressKey(a, tui.KeyTab, 0)
			if o.host.footerFocus != 1 {
				t.Fatal("Tab did not reach Save")
			}
			pressKey(a, tui.KeyTab, 0)
			if o.host.footerFocus != 2 {
				t.Fatal("Tab did not reach Back")
			}
			pressKey(a, tui.KeyEnter, 0)
			if o.editing != nil {
				t.Fatal("Enter on Back should not save")
			}
			drawScene(a)
			pressKey(a, tui.KeyEnter, 0)
			drawScene(a)
			clickAt(a, *o.host.buttons[1])
			if o.editing != nil || a.settings == nil || len(a.TakeJobs()) > 0 {
				t.Fatal("Esc must return without a write")
			}
			return
		}
	}
	t.Fatal("missing swap preset")
}

func TestAgentsProfileAndPeek(t *testing.T) {
	a := populatedBoard(t, boardLooks()[0].look, 2, 8)
	a.workspaceSelect(3)
	before := *a.workspace.Selected
	screen := screenOf(a, 160, 36)
	if !strings.Contains(screen, "Bounded observed task") || !strings.Contains(screen, "blocked") {
		t.Fatal("missing empty Talk assignment or explicit blocked state")
	}
	r := a.agentPulse[0]
	a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Row: r.area.Y, Column: r.area.X})
	if s := screenOf(a, 160, 36); !strings.Contains(s, "Click to jump") || *a.workspace.Selected != before {
		t.Fatal("hover moved the current selection or lost the preview")
	}
	a.openMemberLabel()
	drawScene(a)
	a.workspaceSelect(4)
	a.jobs = nil
	pressKey(a, tui.KeyEnter, 0)
	if len(a.jobs) > 0 || a.menu != nil {
		t.Fatal("a stale label menu may not modify a different member")
	}
	a = sceneCase(t, "sent-replied", boardLooks()[0].look)
	if s := screenOf(a, 160, 36); !strings.Contains(s, sentReply) || strings.Contains(s, "No messages here yet") {
		t.Fatal("profile covered a conversation")
	}
}

func TestAgentsFormCaretFollowsFocus(t *testing.T) {
	for _, scene := range []string{"edit-member-form", "new-member-form"} {
		a := sceneCase(t, scene, boardLooks()[0].look)
		drawScene(a)
		if a.inputCaret == nil || a.inputBand == nil || !a.inputBand.Contains(*a.inputCaret) {
			t.Fatalf("%s: missing name caret", scene)
		}
		pressKey(a, tui.KeyLeft, 0)
		drawScene(a)
		pressKey(a, tui.KeyTab, 0)
		drawScene(a)
		pressKey(a, tui.KeyBackTab, 0)
		drawScene(a)
		if a.inputCaret == nil {
			t.Fatalf("%s: lost caret", scene)
		}
	}
}

func TestAgentsCompactPoolAndSquadNavigation(t *testing.T) {
	for _, size := range [][2]uint16{{80, 24}, {100, 26}, {160, 36}, {188, 53}} {
		a := populatedBoard(t, studioLook(boardLooks()[0].look), 3, 15)
		a.workspace.Selected = ptr(poolTarget())
		screen := screenOf(a, size[0], size[1])
		n := 0
		for _, hit := range a.hits {
			if hit.kind == hitRow {
				n++
			}
		}
		if n < 4 || !strings.Contains(screen, "p Palette") || !strings.Contains(screen, "Select a row to open") || strings.Contains(screen, "No current recipient") {
			t.Fatalf("%v: %d roster rows\n%s", size, n, screen)
		}
		find := func(kind workspaceHitKind) workspaceActionHit {
			t.Helper()
			for _, h := range a.workspaceActions {
				if h.kind == kind {
					return h
				}
			}
			t.Fatalf("%v: missing %d\n%s", size, kind, screen)
			return workspaceActionHit{}
		}
		hit := find(hitPoolEntry)
		a.workspaceSelect(3)
		other := *a.workspace.Selected
		clickAt(a, hit.area)
		if *a.workspace.Selected != other {
			t.Fatal("stale pool click changed the selection")
		}
		a.workspace.Selected = ptr(poolTarget())
		screenOf(a, size[0], size[1])
		clickAt(a, hit.area)
		if *a.workspace.Selected != hit.destination {
			t.Fatalf("%v: did not open the painted squad", size)
		}
		screen = screenOf(a, size[0], size[1])
		timer := find(hitSquadTimers)
		check := find(hitRoomChecklist)
		if check.owner != hit.destination || timer.owner != hit.destination {
			t.Fatal("chips refer to another squad")
		}
		a.workspaceSelect(3)
		a.jobs = nil
		clickAt(a, timer.area)
		if a.modalOpen() || len(a.jobs) != 0 {
			t.Fatal("stale timers opened")
		}
	}
}

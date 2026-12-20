package ops

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestTheKeysMenuMovesOverItsRowsAndOpensTheChosenKeyForm(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.driver = "tmux"
	app.driverKeys = &KeyObservation{Driver: KeyTmux, Settings: DriverKeys{Back: &DriverKey{Key: "G", Prefix: true}},
		Rows: []KeyRow{{Slot: "back", Label: "C-b G", Description: "Go to the Ops board"}}, ReturnKey: ptr("C-b G")}
	app.openDriverKeys(tui.NewRect(10, 0, 10, 1))
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 120, 40))) }
	paint()
	menu := app.menu
	if menu == nil || menu.entries[menu.selected].id != "edit-driver-key:back" {
		t.Fatalf("menu %+v", menu)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyUp}))
	if menu.entries[menu.selected].id != "edit-driver-key:back" {
		t.Fatal("the heading is never selected")
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
	if menu.entries[menu.selected].id != "host-action" {
		t.Fatalf("selected %+v", menu.entries[menu.selected])
	}
	app.key(plainKey(tui.CharKey('k')))
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if app.menu != nil || app.terminalKeys == nil || app.terminalKeys.slot != "back" || app.terminalKeys.guide {
		t.Fatalf("menu %+v form %+v", app.menu, app.terminalKeys)
	}
	app.hideTerminalKeys()
	app.openDriverKeys(tui.NewRect(10, 0, 10, 1))
	app.key(plainKey(tui.CharKey('z')))
	if jobs := app.TakeJobs(); app.menu != nil || len(jobs) != 1 || jobs[0].Progress() != "Loading settings…" {
		t.Fatalf("z on the keys menu loads the binding editor: %d jobs, menu %+v", len(jobs), app.menu)
	}
	app.openDriverKeys(tui.NewRect(10, 0, 10, 1))
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.menu != nil {
		t.Fatal("Esc closes the menu")
	}
}

func TestSettingsPickerHintsFitAfterResize(t *testing.T) {
	a := dispatchScene(t, boardLooks()[0].look)
	check := func(narrow string, wide string) {
		t.Helper()
		for _, width := range []uint16{80, 36, 48, 80} {
			want := narrow
			if width == 80 {
				want = wide
			}
			if screen := screenOf(a, width, 15); !strings.Contains(screen, want) {
				t.Fatalf("missing %q at width %d\n%s", want, width, screen)
			}
		}
	}
	drawSized(a, 36, 15)
	a.openWorkspaceLayout()
	check("Enter apply · Esc back", "Enter apply · Esc back")
	pressKey(a, tui.KeyEsc, 0)
	a.recipientMenu()
	check("Enter choose · Esc back", "↑↓ move · Enter choose · Esc back")
	screen := screenOf(a, 36, 15)
	for _, label := range []string{"22:00–08:00 urgent only", "every 15 min", "Routes · Who can send"} {
		if !strings.Contains(screen, label) {
			t.Fatalf("missing delivery detail %q\n%s", label, screen)
		}
	}
	pressKey(a, tui.KeyEsc, 0)
	a.recipientRule("batch")
	drawSized(a, 36, 15)
	a.key(tui.NewKeyEvent(tui.CharKey('p'), tui.KeyModControl))
	check("Enter toggle · Esc done", "Type to filter · ↑↓ · Enter toggle · Esc done")
	pressKey(a, tui.KeyEsc, 0)
	a.key(tui.NewKeyEvent(tui.CharKey('t'), tui.KeyModControl))
	check("Enter choose · Esc back", "↑↓ move · Enter choose · Esc back")
}

func TestTheLabelMenuAssignsAndClearsTheSelectedAgentsLabel(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, app)
	selected := memberTarget(ptr(sceneRoom), sceneMember)
	app.workspace.Selected = &selected
	app.workspaceAction("MemberLabel")
	if app.menu == nil {
		t.Fatalf("no menu: %+v", app.notice)
	}
	app.key(plainKey(tui.CharKey('1')))
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Saving label…" {
		t.Fatalf("jobs %q notice %+v", progress, app.notice)
	}
	raw, _ := os.ReadFile(app.snapshot().ConfigPath)
	if !strings.Contains(string(raw), "[workspace.labels.members]\n"+sceneMember+" = \"working\"") || app.notice == nil || app.notice.text != "Label saved." {
		t.Fatalf("ops.toml = %s notice %+v", raw, app.notice)
	}
	app.workspaceAction("MemberLabel")
	app.key(plainKey(tui.CharKey('0')))
	runJobs(t, app, core)
	if raw, _ := os.ReadFile(app.snapshot().ConfigPath); strings.Contains(string(raw), sceneMember+" =") {
		t.Fatalf("cleared ops.toml = %s notice %+v", raw, app.notice)
	}
}

func TestTheLabelEditorRecolorsMovesAndDeletesADefinition(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, app)
	app.openLabelEditor()
	app.menuChoose(boardMenuEntry{id: "label-new"})
	app.menuChoose(boardMenuEntry{id: "label-save"})
	if app.notice == nil || app.notice.text != "Label names must be nonblank text." {
		t.Fatalf("a nameless label: %+v", app.notice)
	}
	app.labelDraft = nil
	app.menuChoose(boardMenuEntry{id: "label-definition:review"})
	app.menuChoose(boardMenuEntry{id: "label-field:color"})
	app.menuChoose(boardMenuEntry{id: "label-color:blocked"})
	app.menuChoose(boardMenuEntry{id: "label-move:0"})
	if app.notice == nil || app.notice.text != "Save the label before changing its order." {
		t.Fatalf("an unsaved move: %+v", app.notice)
	}
	app.menuChoose(boardMenuEntry{id: "label-save"})
	if progress := runJobs(t, app, core); len(progress) != 1 || progress[0] != "Saving labels…" || app.labelDraft != nil {
		t.Fatalf("jobs %q notice %+v", progress, app.notice)
	}
	raw, _ := os.ReadFile(app.snapshot().ConfigPath)
	if !strings.Contains(string(raw), `{ id = "review", glyph = "◇", color = "blocked", name = "In review" }`) || app.notice.text != "Labels saved." {
		t.Fatalf("ops.toml = %s notice %+v", raw, app.notice)
	}
	app.menuChoose(boardMenuEntry{id: "label-definition:review"})
	app.menuChoose(boardMenuEntry{id: "label-delete"})
	if app.confirm == nil {
		t.Fatal("deleting asks first")
	}
	app.confirm.choose(app)
	app.confirm = nil
	runJobs(t, app, core)
	if raw, _ := os.ReadFile(app.snapshot().ConfigPath); strings.Contains(string(raw), `id = "review"`) {
		t.Fatalf("deleted ops.toml = %s notice %+v", raw, app.notice)
	}
}

func TestMovingIntoASquadTheAgentIsInReviewsThenOnlyLeavesTheSource(t *testing.T) {
	app := multiSquadCase(t, "agents-move-leave-review", boardLooks()[0].look)
	if app.confirm == nil || app.confirm.title != "Move worker" || app.moving == nil || app.moving.applying {
		t.Fatalf("review %+v moving %+v", app.confirm, app.moving)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.confirm != nil || app.moving == nil || app.moving.applying {
		t.Fatal("Esc closes the review and keeps the agent lifted")
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36)))
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if jobs := app.TakeJobs(); len(jobs) != 1 || jobs[0].Progress() != "Applying workspace operation…" || !app.moving.applying || *app.moving.stays != "infra" {
		t.Fatalf("Enter leaves product on the lane: %d jobs, moving %+v", len(jobs), app.moving)
	}
	app.finishedMembershipMove(Outcome{Document: Obj(), Complete: true}, nil)
	if app.notice == nil || app.notice.text != "worker left product; it stays in infra." || app.workspace.Selected.Room != "77777777-7777-4777-8777-777777777777" {
		t.Fatalf("notice %+v selected %+v", app.notice, app.workspace.Selected)
	}
}

func TestLabelFieldsOwnTypingAndRetainInvalidDrafts(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, app)
	app.newLabelDefinition()
	typeText(app, "n")
	pressKey(app, tui.KeyEnter, 0)
	if app.input == nil || app.notice == nil || app.notice.text != invalidLabelName {
		t.Fatal("blank name accepted")
	}
	typeText(app, "a1q")
	pressKey(app, tui.KeyEsc, 0)
	typeText(app, "n")
	app.paste(" review")
	pressKey(app, tui.KeyEnter, 0)
	typeText(app, "gX")
	pressKey(app, tui.KeyEnter, 0)
	if app.input == nil || app.notice == nil || app.notice.text != invalidGlyph {
		t.Fatal("invalid glyph accepted")
	}
	pressKey(app, tui.KeyBackspace, 0)
	pressKey(app, tui.KeyBackspace, 0)
	typeText(app, "⭐")
	pressKey(app, tui.KeyEnter, 0)
	typeText(app, "s")
	runJobs(t, app, core)
	raw, _ := os.ReadFile(app.snapshot().ConfigPath)
	if app.quit || !strings.Contains(string(raw), `glyph = "⭐", color = "muted", name = "a1q review"`) {
		t.Fatalf("saved %s notice %+v", raw, app.notice)
	}
}

func TestSettingsActionsOpensSelectedRoomChecklist(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.workspace.Selected = ptr(squadTarget(sceneRoom))
	drawSized(app, 160, 50)
	typeText(app, ",")
	for _, kind := range []tui.KeyCodeKind{tui.KeyEnd, tui.KeyUp, tui.KeyEnter} {
		drawSized(app, 160, 50)
		pressKey(app, kind, 0)
	}
	if app.menu == nil || app.help == nil {
		t.Fatalf("missing layered Actions menu: %+v", app.notice)
	}
	for range len(app.menu.entries) - 1 {
		pressKey(app, tui.KeyDown, 0)
	}
	drawSized(app, 160, 50)
	pressKey(app, tui.KeyEnter, 0)
	if !app.roomChecklistShown() || app.roomChecklist.room == nil || string(*app.roomChecklist.room) != sceneRoom {
		t.Fatalf("wrong checklist: %+v", app.notice)
	}
	pressKey(app, tui.KeyEsc, 0)
	if app.roomChecklistShown() || app.help == nil {
		t.Fatal("Esc did not return to settings")
	}
}

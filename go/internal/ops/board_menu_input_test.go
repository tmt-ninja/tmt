package ops

import (
	"os"
	"slices"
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
	if app.labelStudio == nil {
		t.Fatalf("no studio: %+v", app.notice)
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

func TestTheLabelStudioAddsRecolorsMovesDeletesAndResets(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, app)
	selected := memberTarget(ptr(sceneRoom), sceneMember)
	app.workspace.Selected = &selected
	config := func() string {
		runJobs(t, app, core)
		raw, _ := os.ReadFile(app.snapshot().ConfigPath)
		return string(raw)
	}
	char := func(c rune) { app.key(plainKey(tui.CharKey(c))) }
	app.workspaceAction("MemberLabel")
	char('n')
	pressKey(app, tui.KeyEnter, 0)
	if s := app.labelStudio; !s.failed || s.field != labelName || len(app.jobs) != 0 {
		t.Fatalf("a nameless label: %+v", s)
	}
	for _, c := range "QA" {
		char(c)
	}
	pressKey(app, tui.KeyDown, 0)
	app.paste("🚀")
	pressKey(app, tui.KeyEnter, 0)
	if raw := config(); !strings.Contains(raw, `glyph = "🚀"`) || !strings.Contains(raw, `name = "QA"`) {
		t.Fatalf("added ops.toml = %s", raw)
	}
	labels := app.labelDefinitions()
	if at := app.labelStudio.at; labels[at].Name != "QA" {
		t.Fatalf("the new label is not selected: %d of %+v", at, labels)
	}
	// Joined emoji do not fit a list cell.
	char('e')
	pressKey(app, tui.KeyDown, 0)
	app.paste("👩‍💻")
	if s := app.labelStudio; !s.failed || s.draft.Glyph != "🚀" {
		t.Fatalf("joined emoji: %+v", s.draft)
	}
	pressKey(app, tui.KeyDown, 0)
	before := app.labelStudio.draft.Color
	pressKey(app, tui.KeyRight, 0)
	after := app.labelStudio.draft.Color
	pressKey(app, tui.KeyEnter, 0)
	if raw := config(); after == before || !strings.Contains(raw, `color = "`+after+`", name = "QA"`) {
		t.Fatalf("recolored %s to %s: %s", before, after, raw)
	}
	app.key(tui.NewKeyEvent(tui.KeyCode{Kind: tui.KeyUp}, tui.KeyModShift))
	config()
	if labels = app.labelDefinitions(); labels[len(labels)-2].Name != "QA" || labels[app.labelStudio.at].Name != "QA" {
		t.Fatalf("moved: %+v", labels)
	}
	// Put it on the agent, then delete it: the agent has no label after.
	pressKey(app, tui.KeyEnter, 0)
	if raw := config(); app.labelStudio != nil || !strings.Contains(raw, sceneMember+` = "label-1"`) {
		t.Fatalf("assigned: %s", raw)
	}
	app.workspaceAction("MemberLabel")
	char('d')
	if app.labelStudio.ask != labelAskDelete || len(app.jobs) != 0 {
		t.Fatal("deleting asks first")
	}
	char('y')
	if raw := config(); strings.Contains(raw, "QA") || strings.Contains(raw, sceneMember+" =") {
		t.Fatalf("deleted: %s", raw)
	}
	char('d')
	char('y')
	config()
	char('1')
	config()
	app.workspaceAction("MemberLabel")
	char('R')
	pressKey(app, tui.KeyEsc, 0)
	if app.labelStudio.ask != labelAskNothing || len(app.jobs) != 0 {
		t.Fatal("Esc keeps the labels")
	}
	char('R')
	char('y')
	config()
	if !slices.Equal(app.labelDefinitions(), defaultLabels().Definitions) {
		t.Fatalf("reset: %+v", app.labelDefinitions())
	}
	char('1')
	config()
	app.workspaceAction("MemberLabel")
	char('R')
	char('a')
	if raw := config(); strings.Contains(raw, sceneMember+" =") || len(app.labelDefinitions()) != 6 {
		t.Fatalf("cleared: %s", raw)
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

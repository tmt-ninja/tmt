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
	if !strings.Contains(string(raw), "[workspace.labels.members]\n"+sceneMember+" = \"pr\"") || app.notice == nil || app.notice.text != "Label saved." {
		t.Fatalf("ops.toml = %s notice %+v", raw, app.notice)
	}
	app.workspaceAction("MemberLabel")
	app.key(plainKey(tui.CharKey('0')))
	runJobs(t, app, core)
	if raw, _ := os.ReadFile(app.snapshot().ConfigPath); strings.Contains(string(raw), sceneMember+" =") {
		t.Fatalf("cleared ops.toml = %s notice %+v", raw, app.notice)
	}
}

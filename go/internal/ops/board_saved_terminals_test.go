package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestSavedTerminalsShowUnderTheirPlacementAndMoveBetweenThem(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.tab = TabAgents
	room := sceneRoom
	app.workspace.Expanded[room] = true
	local, _ := parseSavedRow(runSceneResult())
	squad := local
	squad.terminalID, squad.placement = "00000000-0000-4000-8000-000000000676", savedPlacement{kind: TargetSquad, room: room}
	app.saved.rows = []savedRow{local, squad}
	rows := app.rows()
	index := map[OpsTarget]int{}
	for at, row := range rows {
		index[row.Target] = at
	}
	if index[OpsTarget{Kind: TargetLocalTerminals}] != 0 || index[local.target()] != 1 || rows[1].Depth != 1 {
		t.Fatalf("Local leads with its saved row: %+v", rows)
	}
	if at, ok := index[squad.target()]; !ok || at <= index[squadTarget(room)] || rows[at].Depth != rows[index[squadTarget(room)]].Depth+1 {
		t.Fatalf("the squad's saved row follows its members: %+v", rows)
	}
	target := local.target()
	app.workspace.Selected = &target
	app.key(plainKey(tui.CharKey('m')))
	pressKey(app, tui.KeyDown, 0)
	if app.saved.moving == nil || app.saved.moving.parent.target() == app.saved.moving.origin.target() {
		t.Fatalf("↓ chooses the next placement: %+v", app.saved.moving)
	}
	pressKey(app, tui.KeyEnter, 0)
	if app.saved.moving != nil || !app.standalone.pending || len(app.jobs) == 0 {
		t.Fatal("⏎ drops it with one move write")
	}
}

func TestASavedTerminalOpensItsOutputAndAsksBeforeClosingABusyShell(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.tab = TabAgents
	row, _ := parseSavedRow(runSceneResult())
	app.saved.rows = []savedRow{row}
	target := row.target()
	app.workspace.Selected = &target
	pressKey(app, tui.KeyEnter, 0)
	if !app.standalone.pending || len(app.jobs) == 0 {
		t.Fatal("⏎ reads the saved output")
	}
	app.jobs = nil
	app.savedActed("terminal.saved.get", row, runSceneResult(), nil)
	if !app.standalone.shown || app.standalone.page.kind != runPageSaved || !app.standalone.outputPage() {
		t.Fatalf("the output page: %+v", app.standalone.page)
	}
	app.standalone.close()
	app.savedActed("terminal.saved.remove", row, nil, &SquadError{Code: "TERMINAL_SAVED_SHELL_BUSY", Message: "busy"})
	if page := app.standalone.page; page == nil || page.kind != runPageRemove {
		t.Fatalf("a busy shell asks first: %+v", page)
	}
	task := app.standalone.choose(1)
	if task == nil || task.kind != taskSavedRemove || !app.standalone.pending {
		t.Fatalf("Close shell and remove forces it: %+v", task)
	}
	app.standaloneTaskDo(task)
	app.savedActed("terminal.saved.remove", row, Obj(), nil)
	if app.standalone.page != nil || len(app.saved.rows) != 0 || app.workspace.Selected != nil {
		t.Fatal("the removal closes the page and the row")
	}
}

func TestASavedTerminalShellOpensFramedOnItsSocket(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.tab = TabAgents
	row, _ := parseSavedRow(runSceneResult())
	app.saved.rows = []savedRow{row}
	target := row.target()
	app.workspace.Selected = &target
	app.key(plainKey(tui.CharKey('t')))
	if len(app.jobs) == 0 {
		t.Fatal("t opens a shell through Core")
	}
	app.jobs = nil
	app.savedActed("terminal.saved.openShell", row, Obj("shellId", "shell_1", "socket", "/tmp/s", "revision", Num(2)), nil)
	id, address, ok := app.wantedTerminalStream()
	if !ok || id != "shell_1" || address.socket != "/tmp/s" || app.terminalMemberName() != "make test" || app.saved.rows[0].revision != 2 {
		t.Fatalf("the frame streams the shell: %q %+v %v", id, address, ok)
	}
}

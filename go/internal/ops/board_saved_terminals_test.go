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

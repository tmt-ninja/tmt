package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const conflictStep = "tmt name --save builder"

// conflictBoard is the restart scene's squad; its last member, builder, runs in
// a pane that lost its mark, as `tmt ls --json` reports it.
func conflictBoard(t *testing.T) (*boardApp, string) {
	t.Helper()
	app := restartCase(t, "restart-agents", boardLooks()[0].look, [2]uint16{160, 36})
	app.restartBatch, app.modal = nil, false
	id := restartMemberID(4)
	agent := app.references.agents[id]
	agent.parameters = agent.parameters.Clone().Set("presence", "unknown").
		Set("conflict", Obj("pane", "%4", "nextStep", conflictStep))
	app.references.agents[id] = agent
	roster, loaded := app.view.home.workspace.Roster, loadedConflict(id, Obj("pane", "%4", "nextStep", conflictStep))
	roster.Members[id].Waiting = loaded.Members[id].Waiting
	roster.Squads[0].MemberStates[id] = loaded.Squads[0].MemberStates[id]
	target := memberTarget(ptr(sceneRoom), id)
	app.workspace.Selected = &target
	return app, id
}

// loadedConflict is the roster the board loads from a listing with conflict;
// the squad's own row does not carry it.
func loadedConflict(id string, conflict any) OpsRoster {
	room := Obj("id", sceneRoom, "name", roomName("product"), "retired", false, "revision", Num(1), "memberIds", []any{id})
	listed := Obj("id", id, "name", "builder", "presence", "unknown")
	if conflict != nil {
		listed.Set("conflict", conflict)
	}
	got := &acquired{documents: map[string]*Object{"product": Obj()}, rooms: map[string]any{"product": room},
		rows: map[string][]*projectedRow{"product": {{value: Obj("id", id, "name", "builder")}}}}
	return snapshotFromAcquired([]Squad{{Name: "product", RoomID: sceneRoom}}, got, Obj("identities", []any{listed})).Roster
}

func TestAMemberWhosePaneLostItsMarkNeedsYou(t *testing.T) {
	app, id := conflictBoard(t)
	screen := screenOf(app, 160, 36)
	if got := strings.Count(screen, "◆ needs you"); got != 2 {
		t.Fatalf("needs you is shown %d times, want the row and the header:\n%s", got, screen)
	}
	if got := strings.Count(screen, "Pane %4 lost its mark. Run there: "+conflictStep); got != 2 {
		t.Fatalf("the next step is shown %d times, want the row's line and the header:\n%s", got, screen)
	}
	// One state everywhere: the totals, the squad's dots and the member's card.
	for _, want := range []string{"◆ Waiting       1", "○ Idle          3", "● ◌ ◌ ◌ ◆", "Agent  ·  waiting"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("no %q:\n%s", want, screen)
		}
	}
	row := app.memberState(memberTarget(ptr(sceneRoom), id), 20)
	if text := lineText(row); !strings.Contains(text, "waiting") {
		t.Fatalf("the squad pane says %q", text)
	}
	if strings.Contains(screen, "z open") {
		t.Fatalf("the row offers to open a pane the board cannot reach:\n%s", screen)
	}
	agent := app.references.agents[id]
	agent.parameters = agent.parameters.Clone().Set("presence", "active")
	agent.parameters.Remove("conflict")
	app.references.agents[id] = agent
	if screen = screenOf(app, 160, 36); strings.Contains(screen, "needs you") || strings.Contains(screen, conflictStep) {
		t.Fatalf("a settled conflict is still shown:\n%s", screen)
	}
}

// The header and the squad count the member among those that wait for the user.
func TestAConflictCountsAsWaitingForYou(t *testing.T) {
	id := restartMemberID(4)
	count := func(conflict any) (int, bool) {
		roster := loadedConflict(id, conflict)
		return roster.counts(nil).Waiting, roster.Squads[0].MemberStates[id].Waiting
	}
	if all, squad := count(Obj("pane", "%4", "nextStep", conflictStep)); all != 1 || !squad {
		t.Fatal(all, squad)
	}
	if all, squad := count(nil); all != 0 || squad {
		t.Fatal(all, squad)
	}
}

func TestAConflictOffersItsNextStepAndNoSecondAgent(t *testing.T) {
	app, id := conflictBoard(t)
	screenOf(app, 160, 36)
	app.openRowActions()
	if app.menu == nil || len(app.menu.entries) == 0 || app.menu.entries[0].label != "Copy the command for pane %4" {
		t.Fatalf("Actions does not start with the next step: %+v", app.menu)
	}
	for _, entry := range app.menu.entries {
		if item := entry.rowAction; item != nil && (item.restart != nil || item.action != nil && uiIs(item.action, "SwitchTool")) {
			t.Fatalf("Actions offers %q, which starts an agent", entry.label)
		}
	}
	app.menu = nil

	// Session: the command to copy, and neither Resume nor Move.
	app.openMemberSession()
	var rows []string
	for _, row := range app.memberSession.rows() {
		rows = append(rows, row.id)
		if row.disabled {
			t.Fatalf("%s is disabled", row.id)
		}
	}
	if strings.Join(rows, " ") != "close copy" || app.memberSession.recovery == nil || *app.memberSession.recovery != conflictStep {
		t.Fatal(rows, app.memberSession.recovery)
	}
	app.memberSession = nil

	// Restart agents leaves the member out and says why.
	app.openRestartBatch(squadTarget(sceneRoom))
	found := false
	for _, row := range app.restartBatch.rows {
		if row.id == id {
			found = true
			if row.on || row.refusal != "needs you in pane %4" {
				t.Fatalf("%+v", row)
			}
		} else if !row.on {
			t.Fatalf("another member is refused: %+v", row)
		}
	}
	if !found {
		t.Fatal("the member is not listed")
	}
	app.restartBatch = nil

	// The jump key names the pane and the command instead of "unavailable".
	app.notice = nil
	app.perform(mustParseAction("jump"))
	if app.notice == nil || !strings.HasPrefix(app.notice.text, "Run in pane %4: "+conflictStep) {
		t.Fatalf("%+v", app.notice)
	}
}

func TestEditOfAConflictedMemberSavesNamesButNeverRestarts(t *testing.T) {
	observation := Obj("conflict", Obj("pane", "%4", "nextStep", conflictStep))
	edit := &memberEdit{target: editTarget{id: restartMemberID(4), name: "builder", observation: observation}}
	edit.initial[slotTool], edit.initial[slotModel] = "codex", "one"
	loaded := &launchLoaded{choices: map[string]launchChoices{"codex": {models: []string{"one", "two"}}}}
	draft := memberDraft{tools: []string{"codex"}}
	draft.set(slotName, "builder-2")
	draft.set(slotTool, "codex")
	draft.set(slotModel, "one")
	form := &newMemberForm{draft: draft, loaded: loaded}
	if plan, problem := edit.plan(&form.draft, loaded); problem != "" || plan.rename == nil || plan.runtime != nil {
		t.Fatal(plan, problem)
	}
	if edit.restartable(form) {
		t.Fatal("Edit offers Restart beside the running agent")
	}
	form.draft.set(slotModel, "two")
	if plan, problem := edit.plan(&form.draft, loaded); plan != nil || !strings.Contains(problem, conflictStep) {
		t.Fatal(plan, problem)
	}
}

// The list shows Common pool above the squads, and a step never wraps.
func TestMovingStepsThroughTheListAndStopsAtItsEnds(t *testing.T) {
	app := crudCase(t, "crud-moving", boardLooks()[0].look)
	rows := app.rows()
	first, last := -1, -1
	for index, row := range rows {
		if row.Target.Kind == TargetPool || row.Target.Kind == TargetSquad {
			if first < 0 {
				first = index
			}
			last = index
		}
	}
	if rows[first].Target.Kind != TargetPool || rows[last].Target.Kind != TargetSquad {
		t.Fatal("the list no longer starts with Common pool")
	}
	press := func(kind tui.KeyCodeKind) OpsTarget {
		app.movingKey(tui.KeyEvent{Code: tui.KeyCode{Kind: kind}})
		return groupTarget(app.moving.target)
	}
	for range rows {
		press(tui.KeyDown)
	}
	if got := groupTarget(app.moving.target); got != rows[last].Target {
		t.Fatalf("Down ends in %v, want the last squad %v", got, rows[last].Target)
	}
	for range rows {
		press(tui.KeyUp)
	}
	if got := groupTarget(app.moving.target); got != poolTarget() {
		t.Fatalf("Up ends in %v, want Common pool", got)
	}
}

func TestAConflictLineShortensTheReasonBeforeTheCommand(t *testing.T) {
	conflict := &memberConflict{pane: "%4", nextStep: conflictStep}
	for width, want := range map[int]string{
		76: "Pane %4 lost its mark. Run there: " + conflictStep,
		50: "Run in pane %4: " + conflictStep,
		30: "%4: " + conflictStep,
	} {
		if got := conflict.line(width); got != want {
			t.Fatalf("%d cells: %q", width, got)
		}
	}
	app, _ := conflictBoard(t)
	if screen := screenOf(app, 80, 24); strings.Count(screen, "Run there: "+conflictStep) != 2 {
		t.Fatalf("80 columns cut the command:\n%s", screen)
	}
}

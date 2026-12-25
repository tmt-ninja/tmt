package ops

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// restartMemberID names the restart scenes' members after the first.
func restartMemberID(index int) string {
	if index == 0 {
		return sceneMember
	}
	digit := string(rune('a' + index))
	block := func(count int) string { return strings.Repeat(digit, count) }
	return block(8) + "-" + block(4) + "-4" + block(3) + "-8" + block(3) + "-" + block(12)
}

// restartCase is a squad of five: every state of a member's operation on
// its row, or the Restart agents dialog.
func restartCase(t *testing.T, scene string, look Look, size [2]uint16) *boardApp {
	app := sceneBoard(t, look)
	workspace := app.view.home.workspace
	workspace.SquadLooks = nil
	squad := &workspace.Roster.Squads[0]
	var rows []string
	for index, member := range []struct{ name, tool, model, operation string }{
		{"worker", "claude", "claude-opus-5-6", `{"state":"waiting"}`},
		{"reviewer", "codex", "gpt-6.1-sol", `{"state":"handoff","driver":"claude","from":"codex"}`},
		{"tester", "codex", "gpt-6.1-sol", `{"state":"starting","driver":"claude","from":"codex"}`},
		{"writer", "codex", "gpt-6.1-sol", `{"state":"done"}`},
		{"builder", "codex", "gpt-6.1-sol", `{"state":"failed","reason":"builder did not stop, so nothing changed."}`},
	} {
		id := restartMemberID(index)
		operation := ""
		if strings.HasPrefix(scene, "restart-rows") {
			if scene == "restart-rows-login" && member.name == "builder" {
				member.operation = `{"state":"needs_you","reason":"codex waits. Its pane may ask for a login or trust."}`
			}
			operation = fmt.Sprintf(`,"operation":{"id":"op-%d","kind":"restart","sinceMs":%d,%s`, index, app.nowMS, member.operation[1:])
		}
		if scene != "restart-agents-mixed" {
			member.tool, member.model = "codex", "gpt-6.1-sol"
		}
		if index == 0 {
			operation += `,"session":{"activity":{"state":"working"}}`
		}
		rows = append(rows, fmt.Sprintf(`{"id":%q,"name":%q,"pane":"%%%d","driverSupport":"full","runningDriver":%q,"location":{"host":"tmux","session":"work"},"resume":{"driver":%q,"session":"s","model":%q}%s}`,
			id, member.name, index, member.tool, member.tool, member.model, operation))
		if index > 0 {
			copied := *workspace.Roster.Members[sceneMember]
			copied.ID, copied.Name, copied.Activity = id, member.name, ObservedActivity{Phase: PhaseIdle}
			workspace.Roster.Members[id] = &copied
			workspace.Rows[memberTarget(ptr(sceneRoom), id)] = workspace.Rows[memberTarget(ptr(sceneRoom), sceneMember)].Clone().Set("id", id).Set("name", member.name)
			squad.Members = append(squad.Members, id)
			squad.MemberStates[id] = OpsMembershipState{}
		}
	}
	listed, err := Decode([]byte(`{"identities":[` + strings.Join(rows, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	app.references = inventoryFromListed(listed.(*Object))
	if app.workspace.Expanded == nil {
		app.workspace.Expanded = map[string]bool{}
	}
	app.workspace.Expanded[sceneRoom] = true
	if strings.HasPrefix(scene, "restart-rows") {
		selected := map[string]int{"restart-rows-done": 3, "restart-rows-waiting": 0}
		index, ok := selected[scene]
		if !ok {
			index = 4
		}
		target := memberTarget(ptr(sceneRoom), restartMemberID(index))
		app.workspace.Selected = &target
		if scene == "restart-rows-waiting" {
			screenOf(app, size[0], size[1])
			app.openRowActions()
		}
		return app
	}
	target := squadTarget(sceneRoom)
	app.workspace.Selected = &target
	app.openRestartBatch(target)
	batch := app.restartBatch
	if batch == nil {
		t.Fatal(app.notice)
	}
	app.jobs = nil
	batch.loaded = bothToolsLoaded(t)
	for index := range batch.rows {
		batch.rows[index].effort = "medium"
	}
	if scene != "restart-agents" {
		batch.effort = "high"
	}
	app.modal = true
	if scene == "restart-agents-refused" {
		app.modal, app.restartBatch = false, nil
		refused := refusedRestarts("")
		for _, each := range refused {
			each.err.Message = each.name + " was not restarted, and nothing was stopped. It would start without these options: --settings. tmt does not keep their values, because a value can hold a secret."
			each.err.Suggestion = "Only a person can agree to this. They can run: tmt restart --accept-missing-options -- " + each.name
		}
		app.restartsRefused(refused, "")
	}
	return app
}

// restartTMT is a tmt that records each restart and refuses builder's.
func restartTMT(t *testing.T) (*Core, func() []string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "restarts")
	core := fakeTMT(t, `for id; do :; done
[ "$1" = restart ] || exit 9
printf '%s\n' "$*" >> '`+log+`'
if [ "$id" = '`+restartMemberID(4)+`' ]; then printf '%s\n' '{"error":{"code":"RUNTIME_CONFLICT","message":"shared agent","suggestion":"Run: tmt ls"}}'; exit 5; fi
printf '{"identity":{"id":"%s","name":"x"},"operation":{}}\n' "$id"`)
	return core, func() []string {
		raw, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

func TestAMembersOperationShowsOnItsRow(t *testing.T) {
	for _, size := range [][2]uint16{{80, 24}, {100, 36}, {160, 40}} {
		for _, look := range boardLooks() {
			app := restartCase(t, "restart-rows", look.look, size)
			screen := screenOf(app, size[0], size[1])
			words := []string{"✕ restart failed", "builder did not stop"}
			if size[1] == 40 {
				words = append(words, "◷ restarts later", "⠋ handoff", "⠋ restarting", "✓ restarted")
			}
			for _, words := range words {
				if !strings.Contains(screen, words) {
					t.Fatalf("%v %s: no %q\n%s", size, look.name, words, screen)
				}
			}
		}
	}
	app := restartCase(t, "restart-rows", boardLooks()[0].look, [2]uint16{160, 40})
	if screen := screenOf(app, 160, 40); !strings.Contains(screen, "✓ restarted") {
		t.Fatal(screen)
	}
	app.nowMS += operationShownMS
	if screen := screenOf(app, 160, 40); strings.Contains(screen, "✓ restarted") || !strings.Contains(screen, "✕ restart failed") {
		t.Fatalf("a finished restart leaves its row, a failed one stays\n%s", screen)
	}
}

func TestActionsOfferWhatARestartNeeds(t *testing.T) {
	for index, want := range map[int][]string{0: {"Restart now", "Cancel restart"}, 2: nil, 4: {"Retry restart"}} {
		app := restartCase(t, "restart-rows", boardLooks()[0].look, [2]uint16{160, 40})
		target := memberTarget(ptr(sceneRoom), restartMemberID(index))
		app.workspace.Selected = &target
		screenOf(app, 160, 40)
		app.openRowActions()
		var got []string
		for _, entry := range app.menu.entries {
			if entry.rowAction != nil && entry.rowAction.restart != nil {
				got = append(got, entry.label)
			}
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("member %d offers %q, want %q", index, got, want)
		}
	}
	app := restartCase(t, "restart-rows", boardLooks()[0].look, [2]uint16{160, 40})
	screenOf(app, 160, 40)
	app.openRowActions()
	core, sent := restartTMT(t)
	entry := app.menu.entries[0]
	app.menu = nil
	app.chooseRowAction(entry)
	runJobs(t, app, core)
	if got := sent(); len(got) != 1 || got[0] != "restart --when-idle --json -- "+restartMemberID(4) {
		t.Fatalf("%q", got)
	}
	if screen := screenOf(app, 160, 40); !strings.Contains(screen, "Restart agent · builder") || !strings.Contains(screen, "✕ builder · shared agent. Run: tmt ls") {
		t.Fatal(screen)
	}
}

func TestRestartAgentsSendsTheChosenMembersAndCloses(t *testing.T) {
	app := restartCase(t, "restart-agents", boardLooks()[0].look, [2]uint16{160, 40})
	screenOf(app, 100, 36)
	app.workspace.Expanded[sceneRoom] = false
	key := func(code tui.KeyCode) { app.key(plainKey(code)) }
	down, up := tui.KeyCode{Kind: tui.KeyDown}, tui.KeyCode{Kind: tui.KeyUp}
	// Space takes one member out, then Effort becomes one the tool offers.
	key(down)
	key(tui.CharKey(' '))
	key(up)
	key(up)
	key(up)
	key(tui.KeyCode{Kind: tui.KeyLeft})
	if b := app.restartBatch; b.effort != "high" || len(b.chosen()) != 4 || b.rows[1].on {
		t.Fatalf("effort %q, chosen %+v", b.effort, b.chosen())
	}
	if screen := screenOf(app, 100, 36); !strings.Contains(screen, "medium → high") || !strings.Contains(screen, "Restart 4") ||
		!strings.Contains(screen, "1 working agent restarts when its turn ends.") {
		t.Fatal(screen)
	}
	for app.restartBatch.dialog.Focus.Kind != tui.FocusButtons {
		key(tui.KeyCode{Kind: tui.KeyTab})
	}
	key(tui.KeyCode{Kind: tui.KeyEnter})
	if app.restartBatch != nil {
		t.Fatal("the dialog stayed open")
	}
	if !app.workspace.Expanded[sceneRoom] {
		t.Fatal("the progress would stay hidden in a collapsed squad")
	}
	app.modal = false // The fixture has it for the painted scene.
	core, sent := restartTMT(t)
	runJobs(t, app, core)
	var want []string
	for _, index := range []int{0, 2, 3, 4} {
		want = append(want, "restart --effort=high --when-idle --json -- "+restartMemberID(index))
	}
	if got := sent(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent %q", got)
	}
	if screen := screenOf(app, 100, 36); !strings.Contains(screen, "Restart agent · builder") || !strings.Contains(screen, "✕ builder · shared agent. Run: tmt ls") {
		t.Fatal(screen)
	}
}

// refusedRestarts refuses builder's and writer's restart as Core does.
func refusedRestarts(suggestion string) []refusedRestart {
	var refused []refusedRestart
	for index, name := range map[int]string{3: "writer", 4: "builder"} {
		refused = append(refused, refusedRestart{name: name, request: restartRequest{identity: restartMemberID(index), effort: "high"},
			err: &SquadError{Code: "START_OPTIONS_MISSING", Message: name + " was not started.", Suggestion: suggestion}})
	}
	slices.SortFunc(refused, func(a, b refusedRestart) int { return strings.Compare(a.name, b.name) })
	return refused
}

func TestSeveralRefusedRestartsShareOneDialog(t *testing.T) {
	app := restartCase(t, "restart-rows", boardLooks()[0].look, [2]uint16{160, 40})
	app.modal = false
	refused := refusedRestarts("Run: tmt resume")
	refused[1].err.Message = "shared agent" // Words that do not name the member.
	app.restartsRefused(refused, "")
	for _, size := range [][2]uint16{{80, 24}, {150, 43}} {
		screen := screenOf(app, size[0], size[1])
		for _, words := range []string{"Restart agents", "✕ builder was not started. Run: tmt resume", "✕ writer · shared agent. Run: tmt resume", "Close"} {
			if !strings.Contains(screen, words) {
				t.Fatalf("no %q\n%s", words, screen)
			}
		}
	}
	pressKey(app, tui.KeyEnter, tui.KeyModNone)
	if app.newMember != nil || len(app.refusedRestarts) != 0 {
		t.Fatal("Close leaves something behind")
	}
	app.restartsRefused(refusedRestarts(""), "the short words")
	if app.newMember != nil || app.notice == nil || app.notice.text != "the short words" {
		t.Fatalf("without advice the notice stays: %+v", app.notice)
	}
}

func TestARefusedRestartTakesNoKeysAndWaitsOnItsRow(t *testing.T) {
	kept := &newMemberForm{}
	for name, busy := range map[string]func(*boardApp){
		"an open dialog":   func(app *boardApp) { app.modal = true },
		"a kept draft":     func(app *boardApp) { app.newMember = kept },
		"a terminal":       func(app *boardApp) { app.terminal.framed = ptr(sceneMember) },
		"a search":         func(app *boardApp) { app.searching = true },
		"another pane":     func(app *boardApp) { app.focus = 1 },
		"a workspace form": func(app *boardApp) { app.form = &workspaceDraft{} },
	} {
		app := restartCase(t, "restart-agents", boardLooks()[0].look, [2]uint16{160, 40})
		app.modal, app.restartBatch = false, nil
		busy(app)
		app.restartsRefused(refusedRestarts("Run: tmt resume"), "")
		if app.newMember != nil && app.newMember != kept || app.notice == nil || app.notice.text != "2 agents were not restarted" {
			t.Fatalf("%s: form %+v, notice %+v", name, app.newMember, app.notice)
		}
	}
	app := restartCase(t, "restart-agents", boardLooks()[0].look, [2]uint16{160, 40})
	app.modal, app.restartBatch, app.focus = false, nil, 1
	app.workspace.Expanded[sceneRoom] = true
	app.restartsRefused(refusedRestarts("Run: tmt resume")[:1], "")
	if app.notice.text != "builder was not restarted" {
		t.Fatalf("notice %+v", app.notice)
	}
	app.focus, app.notice = 0, nil
	target := memberTarget(ptr(sceneRoom), restartMemberID(4))
	app.workspace.Selected = &target
	screen := screenOf(app, 160, 40)
	if !strings.Contains(screen, "✕ restart failed") || !strings.Contains(screen, "read what to do") {
		t.Fatal(screen)
	}
	app.openMemberEdit()
	if screen := screenOf(app, 160, 40); !strings.Contains(screen, "✕ builder was not started. Run: tmt resume") {
		t.Fatal(screen)
	}
	pressKey(app, tui.KeyEsc, tui.KeyModNone)
	if screen := screenOf(app, 160, 40); app.newMember != nil || strings.Contains(screen, "restart failed") {
		t.Fatalf("a refusal that was read stays\n%s", screen)
	}
	// A member that got another agent since shows no old refusal.
	app.focus = 1
	app.restartsRefused(refusedRestarts("Run: tmt resume")[:1], "")
	app.refusedRestarts[restartMemberID(4)].seen = "another agent"
	if app.operationOf(restartMemberID(4)) != nil {
		t.Fatal("the refusal outlived the agent")
	}
}

func TestRestartAgentsKeepsTheModelOfMixedTools(t *testing.T) {
	app := restartCase(t, "restart-agents-mixed", boardLooks()[0].look, [2]uint16{160, 40})
	b := app.restartBatch
	if screen := screenOf(app, 100, 36); len(b.choices(batchModel)) != 1 || !strings.Contains(screen, "claude and codex use different models") {
		t.Fatal(screen)
	}
	b.effort = "max"
	b.toggle(0)
	if len(b.choices(batchModel)) != 3 || b.effort != "" {
		t.Fatalf("one tool left: models %q, effort %q", b.choices(batchModel), b.effort)
	}
}

func TestEditSavesARestartAndCloses(t *testing.T) {
	restart := "restart --driver=codex"
	for scene, want := range map[string]string{
		"edit-member-form":             restart,
		"edit-member-new-conversation": restart + " --new",
		"edit-member-tool":             "restart --driver=claude --effort=high",
		"edit-member-retry":            restart + " --effort=high",
	} {
		app := editCase(t, scene, boardLooks()[0].look)
		screen := screenOf(app, 100, 36)
		label := "Save and restart"
		if scene == "edit-member-form" {
			label = " Restart "
		}
		if !strings.Contains(screen, label) {
			t.Fatalf("%s: no %q\n%s", scene, label, screen)
		}
		core, log := editTMT(t, app, `printf '%s\n' '{"identity":{"id":"`+sceneMember+`"},"operation":{}}'`)
		app.jobs = nil
		app.memberEditChoose(0, true)
		runJobs(t, app, core)
		raw, _ := os.ReadFile(log)
		if got := strings.TrimSpace(string(raw)); got != want+" --when-idle --json -- "+sceneMember || app.newMember != nil {
			result := ""
			if c := app.newMember; c != nil {
				result = c.result
				if c.notice != nil {
					result += *c.notice
				}
			}
			t.Errorf("%s: sent %q, want %q; form %q", scene, got, want, result)
		}
	}
}

func TestEditShowsWhatCoreAdvisesAfterARefusal(t *testing.T) {
	app := editCase(t, "edit-member-form", boardLooks()[0].look)
	screenOf(app, 100, 36)
	core, _ := editTMT(t, app, `printf '%s\n' '{"error":{"code":"START_OPTIONS_MISSING","message":"worker was not started.",`+
		`"suggestion":"To start it like this, run: tmt restart --accept-missing-options -- worker"}}'; exit 5`)
	app.jobs = nil
	app.memberEditChoose(0, true)
	runJobs(t, app, core)
	screen := strings.Join(strings.Fields(strings.ReplaceAll(screenOf(app, 100, 36), "│", " ")), " ")
	if !strings.Contains(screen, "✕ Not restarted · worker was not started. To start it like this, run: tmt restart") ||
		!strings.Contains(screen, "--accept-missing-options -- worker") {
		t.Fatal(screen)
	}
}

// editTMT answers what a save from Edit agent asks; log has the restart.
func editTMT(t *testing.T, app *boardApp, restart string) (core *Core, log string) {
	t.Helper()
	row := `{"id":"` + sceneMember + `","name":"worker",` + Encode(app.references.agents[sceneMember].parameters)[1:]
	log = filepath.Join(t.TempDir(), "restarts")
	room := app.newMember.edit.target.source
	core = fakeTMT(t, `case "$1" in
room) printf '%s\n' '{"room":{"id":"`+room.id+`","name":"`+roomName(room.name)+`","revision":`+strconv.FormatUint(room.revision, 10)+`,"retired":false}}' ;;
ls) printf '%s\n' '{"identities":[`+row+`]}' ;;
resume) printf '%s\n' '{"identity":"worker","launch":{"executable":"codex","effort":"medium","associated":true},"remembered":["codex"]}' ;;
restart) printf '%s\n' "$*" > '`+log+`'; `+restart+` ;;
*) exit 9 ;;
esac`)
	return core, log
}

func TestEditGivesTheMembersOwnToolItsSettingsBack(t *testing.T) {
	app := editCase(t, "edit-member-form", boardLooks()[0].look)
	screenOf(app, 100, 36)
	c := app.newMember
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyRight}))
	if tool := c.draft.text(slotTool); tool == "codex" || c.draft.text(slotEffort) != "" {
		t.Fatalf("tool %q effort %q", tool, c.draft.text(slotEffort))
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyLeft}))
	if c.draft.text(slotTool) != "codex" || c.draft.text(slotModel) != "gpt-6.1-sol" || c.draft.text(slotEffort) != "medium" {
		t.Fatalf("%q %q %q", c.draft.text(slotTool), c.draft.text(slotModel), c.draft.text(slotEffort))
	}
}

func TestEditKeepsOnlyAChangedDraft(t *testing.T) {
	app := editCase(t, "edit-member-form", boardLooks()[0].look)
	screenOf(app, 100, 36)
	escape := plainKey(tui.KeyCode{Kind: tui.KeyEsc})
	app.newMember.draft.set(slotEffort, "high")
	app.key(escape)
	if app.newMember == nil || app.newMember.shown {
		t.Fatal("a changed draft is kept")
	}
	app.newMember.shown = true
	app.newMember.draft.set(slotEffort, "medium")
	app.key(escape)
	if app.newMember != nil {
		t.Fatal("an unchanged form would hold the next Edit")
	}
}

func TestSwitchToolOpensEditOnTheTool(t *testing.T) {
	app := restartCase(t, "restart-rows", boardLooks()[0].look, [2]uint16{160, 40})
	target := memberTarget(ptr(sceneRoom), restartMemberID(1))
	app.workspace.Selected = &target
	screenOf(app, 160, 40)
	app.key(plainKey(tui.CharKey('S')))
	c := app.newMember
	if c == nil || c.edit == nil {
		t.Fatalf("Edit did not open: %v", app.notice)
	}
	if screen := screenOf(app, 160, 40); !strings.Contains(screen, "▌AI tool") {
		t.Fatalf("Edit did not open on the tool:\n%s", screen)
	}
}

// A member's Actions restarts its agent, or starts one that ended, also after a
// restart that failed (#9080).
func TestAMembersActionsStartItsAgent(t *testing.T) {
	open := func(phase Phase) *boardApp {
		app := restartCase(t, "restart-rows", boardLooks()[0].look, [2]uint16{160, 40})
		target := memberTarget(ptr(sceneRoom), restartMemberID(4))
		app.workspace.Selected = &target
		app.snapshot().Roster.Members[target.Identity].Activity = ObservedActivity{Phase: phase}
		screenOf(app, 160, 40)
		app.openRowActions()
		return app
	}
	entry := func(app *boardApp, label string) *boardMenuEntry {
		for index := range app.menu.entries {
			if app.menu.entries[index].label == label {
				return &app.menu.entries[index]
			}
		}
		return nil
	}
	app := open(PhaseIdle)
	restart := entry(app, "Restart…")
	if restart == nil || entry(app, "Resume") != nil {
		t.Fatalf("a running agent's actions %+v", app.menu.entries)
	}
	app.menu = nil
	app.chooseRowAction(*restart)
	if app.newMember == nil || app.newMember.edit == nil {
		t.Fatal("Restart… did not open Edit")
	}
	for label, want := range map[string]string{"Resume": "restart --driver=", "New conversation": "--new"} {
		app := open(PhaseEnded)
		choice := entry(app, label)
		if choice == nil || entry(app, "Restart…") != nil {
			t.Fatalf("an ended agent's actions %+v", app.menu.entries)
		}
		if got := strings.Join(choice.rowAction.restart.args(), " "); !strings.Contains(got, want) || strings.Contains(got, "--when-idle") {
			t.Fatalf("%s sends %q", label, got)
		}
	}
}

func TestASquadsActionsOfferRestartAgents(t *testing.T) {
	app := restartCase(t, "restart-rows", boardLooks()[0].look, [2]uint16{160, 40})
	target := squadTarget(sceneRoom)
	app.workspace.Selected = &target
	screenOf(app, 80, 24)
	app.openRowActions()
	if app.menu == nil || app.menu.entries[1].label != "Restart agents…" {
		t.Fatalf("actions %+v", app.menu)
	}
}

func TestEditSaysThatAWorkingMemberWaits(t *testing.T) {
	if screen := screenOf(editCase(t, "edit-member-working", boardLooks()[0].look), 100, 36); !strings.Contains(screen, "1 waits until this turn ends") ||
		!strings.Contains(screen, "2 codex starts in the same pane and continues this conversation") {
		t.Fatal(screen)
	}
}

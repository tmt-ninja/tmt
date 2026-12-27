package ops

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const askID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

// askScene is a member without a terminal that asks forms.
func askScene(t *testing.T, forms ...string) (*boardApp, func() string) {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	target := memberTarget(ptr(sceneRoom), sceneMember)
	a.workspace.Selected, a.rightTab, a.focus = &target, RightTalk, 1
	agent := a.references.agents[sceneMember]
	if agent.parameters == nil {
		agent.parameters = &Object{}
	}
	agent.parameters.Set("headless", true)
	if a.references.agents == nil {
		a.references.agents = map[string]inventoryAgent{}
	}
	a.references.agents[sceneMember] = agent
	draw := func() string { return screenOf(a, 160, 50) }
	a.takeForms(askForms(t, forms...))
	draw()
	a.glance.armedMS, a.jobs = 0, nil
	return a, draw
}

func askForms(t *testing.T, forms ...string) []providerForm {
	t.Helper()
	document, err := Decode([]byte(`{"forms":[` + strings.Join(forms, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	parsed, ok := parseProviderForms(document)
	if !ok {
		t.Fatal("the forms do not parse")
	}
	return parsed
}

func askForm(id, kind, rest string) string {
	return `{"formId":"` + id + `","identityId":"` + sceneMember + `","openedMs":10,"kind":"` + kind + `","truncated":false,"answerable":true,"answerIn":"client",` + rest + `}`
}

func askCommand(text string) string {
	return askForm(askID, "permission", `"tool":{"name":"Shell","summary":"x","command":"`+text+`","folder":"/work/shop","reason":"To see what changed"}`)
}

func show(t *testing.T, screen string) {
	if os.Getenv("SHOW") != "" {
		t.Log("\n" + screen)
	}
}

func TestAnApprovalIsNeverGivenByAccident(t *testing.T) {
	a, draw := askScene(t, askCommand("git push origin main"))
	screen := draw()
	show(t, screen)
	for _, want := range []string{"PERMISSION", "$ git push origin main", "in /work/shop", "To see what changed", "Allow once", "Refuse and say why"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("no %q:\n%s", want, screen)
		}
	}
	// Words meant for the message field, with their Enter, choose nothing.
	typeText(a, "jjj 1 yes")
	pressKey(a, tui.KeyEnter, 0)
	if a.input != nil {
		a.input = nil
	}
	a.focus = 1
	if a.glance.choice != -1 || a.glance.sending != "" {
		t.Fatalf("typed words chose %d", a.glance.choice)
	}
	draw()
	pressKey(a, tui.KeyDown, 0)
	a.glance.armedMS = nowMS() + 60_000
	pressKey(a, tui.KeyEnter, 0)
	if a.glance.sending != "" {
		t.Fatal("answered within the first half second")
	}
	a.glance.armedMS = 0
	show(t, draw())
	pressKey(a, tui.KeyEnter, 0)
	if a.glance.sending != sceneMember {
		t.Fatal("the chosen answer was not sent")
	}
	// The next one starts with nothing chosen.
	a.askAnswered(sceneMember, askID, "✓", formOutcome{kind: formDelivered})
	a.takeForms(askForms(t, strings.Replace(askCommand("rm -rf build"), askID, "bbbbbbbb-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 1)))
	if draw(); a.glance.choice != -1 || a.glance.armedMS <= nowMS() {
		t.Fatalf("the next question has choice %d", a.glance.choice)
	}
}

func TestALongApprovalIsReadBeforeItIsAllowed(t *testing.T) {
	var lines []string
	for i := range 90 {
		lines = append(lines, "+line "+itoa(i)+".")
	}
	a, draw := askScene(t, askForm(askID, "permission", `"tool":{"name":"Edit","summary":"x","files":[{"path":"a.go","change":"update","to":"b.go","diff":"`+strings.Join(lines, `\n`)+`"}]}`))
	seen, screen := map[string]bool{}, ""
	for page := range 20 {
		screen = draw()
		show(t, screen)
		for _, line := range lines {
			if strings.Contains(screen, line) {
				seen[line] = true
			}
		}
		if strings.Contains(screen, "Allow once") {
			if page == 0 || len(seen) != len(lines) {
				t.Fatalf("page %d offers Allow after %d of %d lines", page, len(seen), len(lines))
			}
			pressKey(a, tui.KeyPageUp, 0)
			if strings.Contains(draw(), "Allow once") {
				t.Fatal("the choices stay while the reader is above them")
			}
			return
		}
		pressKey(a, tui.KeyEnter, 0)
		if a.glance.sending != "" || a.input != nil {
			t.Fatal("answered before it was read")
		}
		pressKey(a, tui.KeyPageDown, 0)
	}
	t.Fatal("the choices never came:\n" + screen)
}

func TestWhatHidesInACommandIsShown(t *testing.T) {
	_, draw := askScene(t, askCommand(`echo a\u202eb\u001b[2Kc`))
	if screen := draw(); !strings.Contains(screen, "echo a‹U+202E›b‹U+001B›[2Kc") {
		t.Fatal(screen)
	}
}

func TestAFormThatClosesWithoutThePersonSaysSo(t *testing.T) {
	a, draw := askScene(t, askCommand("make"))
	a.takeForms(nil)
	if screen := draw(); a.notice == nil || !strings.Contains(a.notice.text, "Nothing was sent") || strings.Contains(screen, "Allow once") {
		t.Fatalf("%+v\n%s", a.notice, screen)
	}
}

func TestTheAnswersOfAMemberWithoutATerminal(t *testing.T) {
	question := askForm(askID, "question", `"questions":[{"text":"Which branch?","header":"Branch","choice":"single","options":[{"label":"main"},{"label":"next","description":"newer"}],"freeText":true}]`)
	for _, test := range []struct {
		form   string
		choice int
		text   string
		want   string
	}{
		{question, 1, "", `{"choices":[[1]],"other":[null]}`},
		{question, 2, "neither", `{"choices":[[]],"other":["neither"]}`},
		{askCommand("make"), 0, "", `{"decision":"allow"}`},
		{askCommand("make"), 1, "", `{"decision":"deny"}`},
		{askCommand("make"), 2, "use ninja", `{"decision":"deny","reason":"use ninja"}`},
		{strings.Replace(askCommand("make"), `"truncated":false`, `"truncated":true`, 1), 0, "", `{"decision":"deny"}`},
	} {
		a, draw := askScene(t, test.form)
		show(t, draw())
		if got := Encode(a.menuOf(sceneMember).answerOf(test.choice, test.text)); got != test.want {
			t.Fatalf("%s, want %s", got, test.want)
		}
	}
}

// Every state of Core's list has its line and an action on the board, and the
// way out; what only informs takes no card.
func TestEveryStateOfAChatOnlyMemberHasALineAndAnAction(t *testing.T) {
	const line = "The line from Core."
	for _, each := range []struct{ kind, actions, row, want string }{
		{"input", `"reply","moveNow"`, "◆ waits for you", stateLeave},
		{"plan", `"reply","moveNow"`, "◆ plan", stateLeave},
		{"usageLimit", `"reply","moveNow"`, "✕ usage limit", stateGoOn},
		{"signedOut", `"reply","moveNow"`, "✕ signed out", stateLeave},
		{"contextFull", `"reply","moveNow"`, "✕ context full", stateLeave},
		{"failed", `"reply","moveNow"`, "✕ turn failed", stateGoOn},
		{"network", `"reply","moveNow"`, "✕ no connection", stateGoOn},
		{"network", `"interrupt","moveNow"`, "✕ no connection", stateStop},
		{"retrying", `"interrupt","moveNow"`, "◆ tries again", stateStop},
		{"command", `"interrupt","moveNow"`, "", stateStop},
		{"unknownRequest", `"interrupt","moveNow"`, "◆ waits for you", stateStop},
		{"somethingNew", `"reply"`, "◆ waits for you", stateLeave},
		{"mcpSignIn", `"reply","moveNow"`, "◆ MCP sign-in", ""},
		{"mcpFailed", `"reply","moveNow"`, "✕ MCP failed", ""},
		{"updated", `"reply","moveNow"`, "", ""},
		{"review", `"interrupt","moveNow"`, "", stateStop},
		{"reviewStopped", `"interrupt","moveNow"`, "", stateStop},
		{"reviewStopped", `"reply","moveNow"`, "◆ not approved", stateLeave},
		{"notice", `"reply","moveNow"`, "", ""},
	} {
		a, draw := askScene(t)
		wait, err := Decode([]byte(`{"kind":"` + each.kind + `","line":"` + line + `","sinceMs":` + itoa(int(a.nowMS)-240_000) + `,"actions":[` + each.actions + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		a.references.agents[sceneMember].parameters.Set("wait", wait)
		screen := draw()
		show(t, screen)
		for _, want := range []string{line, each.row, each.want} {
			if !strings.Contains(screen, want) {
				t.Errorf("%s: no %q:\n%s", each.kind, want, screen)
			}
		}
		a.glance.armedMS = 0
		pressKey(a, tui.CharKey('t').Kind, 0)
		typeText(a, "t")
		if a.confirm == nil {
			t.Errorf("%s: t does not lead to a terminal", each.kind)
		}
	}
}

func TestAStoppedTurnThatDoesNotEndSaysSo(t *testing.T) {
	a, draw := askScene(t)
	parameters := a.references.agents[sceneMember].parameters
	working, err := Decode([]byte(`{"activity":{"state":"working"}}`))
	if err != nil {
		t.Fatal(err)
	}
	parameters.Set("session", working)
	a.glance.stopped = map[string]uint64{sceneMember: nowMS() - stopEndsWithin}
	if screen := draw(); !strings.Contains(screen, "its turn did not end yet") || !strings.Contains(screen, stateLeave) {
		t.Fatal(screen)
	}
	parameters.Set("session", nil)
	if screen := draw(); strings.Contains(screen, "did not end") || len(a.glance.stopped) != 0 {
		t.Fatal(screen)
	}
}

func TestALostQuestionCanBeAskedAgain(t *testing.T) {
	a, draw := askScene(t)
	parameters := a.references.agents[sceneMember].parameters
	parameters.Set("questionLost", true)
	screen := draw()
	show(t, screen)
	for _, want := range []string{"✕ question lost", "its open question was lost", stateAgain, stateLeave} {
		if !strings.Contains(screen, want) {
			t.Errorf("no %q:\n%s", want, screen)
		}
	}
	before := len(a.jobs)
	a.actOnState(sceneMember, stateAgain)
	if len(a.jobs) == before {
		t.Fatal("nothing was sent")
	}
	if screen := draw(); strings.Contains(screen, stateAgain) {
		t.Fatalf("the card stays after it was asked:\n%s", screen)
	}
	// Core did not take it: the card comes back.
	a.jobs[len(a.jobs)-1].work(&Core{executable: "/usr/bin/false"})(a)
	if screen := draw(); !strings.Contains(screen, stateAgain) {
		t.Fatalf("a send that failed took the card away:\n%s", screen)
	}
	a.actOnState(sceneMember, stateAgain)
	parameters.Set("questionLost", nil)
	draw()
	parameters.Set("questionLost", true)
	if screen := draw(); !strings.Contains(screen, stateAgain) {
		t.Fatalf("the next lost question is not shown:\n%s", screen)
	}
}

// A small window (80x30) shows at least six rows of a change on each page.
func TestASmallWindowShowsEnoughOfAChange(t *testing.T) {
	var lines []string
	for i := range 40 {
		lines = append(lines, "+line "+itoa(i)+".")
	}
	a, _ := askScene(t, askForm(askID, "permission", `"tool":{"name":"Edit","summary":"x","files":[{"path":"a.go","change":"update","diff":"`+strings.Join(lines, `\n`)+`"}]}`))
	pressKey(a, tui.KeyPageDown, 0)
	seen := 0
	for range 20 {
		screen := screenOf(a, 80, 30)
		show(t, screen)
		if strings.Contains(screen, "Allow once") {
			if seen < 2 {
				t.Fatalf("the choices came after %d pages:\n%s", seen, screen)
			}
			return
		}
		if at := strings.Count(screen, "+line"); seen > 0 && at < askPageRows {
			t.Fatalf("page %d shows %d rows:\n%s", seen, at, screen)
		}
		if !strings.Contains(screen, "PgDn") || strings.Contains(screen, "Show the choices") {
			t.Fatalf("nothing says how to read on:\n%s", screen)
		}
		seen++
		pressKey(a, tui.KeyPageDown, 0)
	}
	t.Fatal("the choices never came")
}

// Words that someone types never stop, move or allow anything, also when they
// think that they are in the message field, and when a card comes meanwhile.
func TestTypedWordsNeverActOnAChatOnlyMember(t *testing.T) {
	busy := func(a *boardApp) {
		wait, err := Decode([]byte(`{"kind":"command","line":"Runs make","sinceMs":1,"actions":["interrupt","moveNow"]}`))
		if err != nil {
			t.Fatal(err)
		}
		a.references.agents[sceneMember].parameters.Set("wait", wait)
	}
	for _, words := range []string{"stop it now", "stay", "sy", "try yes", "ty", "type y", "yes", "test 1"} {
		// The chat has the keys, no field is open.
		for _, forms := range [][]string{nil, {askCommand("rm -rf build")}} {
			a, draw := askScene(t, forms...)
			busy(a)
			draw()
			for _, r := range words {
				typeText(a, string(r))
				draw()
			}
			pressKey(a, tui.KeyEnter, 0)
			if len(a.jobs) != 0 || a.glance.sending != "" || a.glance.choice != -1 && len(forms) > 0 {
				t.Errorf("%q with %d forms did something: %d jobs, sending %q", words, len(forms), len(a.jobs), a.glance.sending)
			}
		}
		// The message field has the keys, and a card comes in the middle of a word.
		a, draw := askScene(t)
		busy(a)
		draw()
		a.composeMessage()
		half := len(words) / 2
		typeText(a, words[:half])
		a.takeForms(askForms(t, askCommand("rm -rf build")))
		draw()
		typeText(a, words[half:])
		draw()
		if a.input == nil || a.input.text.String() != words {
			t.Errorf("%q did not stay in the message field", words)
		}
		if a.confirm != nil || a.glance.sending != "" || a.glance.choice != -1 {
			t.Errorf("%q reached the card", words)
		}
	}
}

// s and t ask first, and their button does it.
func TestTheKeysOfAChatOnlyMemberAskFirst(t *testing.T) {
	for key, title := range map[rune]string{'s': "Stop this turn of worker?", 't': "Go on with worker in a terminal?"} {
		a, draw := askScene(t)
		wait, err := Decode([]byte(`{"kind":"command","line":"Runs make","sinceMs":1,"actions":["interrupt","moveNow"]}`))
		if err != nil {
			t.Fatal(err)
		}
		a.references.agents[sceneMember].parameters.Set("wait", wait)
		draw()
		typeText(a, string(key))
		if screen := draw(); !strings.Contains(screen, title) {
			t.Fatalf("no %q:\n%s", title, screen)
		} else {
			show(t, screen)
		}
		pressKey(a, tui.KeyLeft, 0)
		pressKey(a, tui.KeyEnter, 0)
		if a.confirm != nil || len(a.jobs) != 1 {
			t.Errorf("%c: the button did nothing (%d jobs)", key, len(a.jobs))
		}
	}
}

// A member that goes on only when the person does something counts for its
// squad and in the counts above, also in a folded squad. A state that passes
// does not, and neither does any state of a member with a terminal.
func TestAChatOnlyMemberThatNeedsThePersonCountsForItsSquad(t *testing.T) {
	for _, each := range []struct {
		kind, actions    string
		terminal         bool
		blocked, waiting string
	}{
		{"usageLimit", `"reply"`, false, "1", "0"},
		{"signedOut", `"reply"`, false, "1", "0"},
		{"failed", `"reply"`, false, "1", "0"},
		{"input", `"reply"`, false, "0", "1"},
		{"retrying", `"interrupt"`, false, "0", "0"},
		{"command", `"interrupt"`, false, "0", "0"},
		{"mcpFailed", `"reply"`, false, "0", "0"},
		{"review", `"interrupt"`, false, "0", "0"},
		{"reviewStopped", `"interrupt"`, false, "0", "0"},
		{"reviewStopped", `"reply"`, false, "0", "1"},
		{"usageLimit", `"reply"`, true, "0", "0"},
	} {
		for _, folded := range []bool{false, true} {
			a, draw := askScene(t)
			a.workspace.Expanded[sceneRoom] = !folded
			if folded {
				target := squadTarget(sceneRoom)
				a.workspace.Selected = &target
			}
			draw() // The squad's marks are kept from before the state came.
			wait, err := Decode([]byte(`{"kind":"` + each.kind + `","line":"A line.","sinceMs":1,"actions":[` + each.actions + `]}`))
			if err != nil {
				t.Fatal(err)
			}
			parameters := a.references.agents[sceneMember].parameters
			parameters.Set("wait", wait)
			parameters.Set("headless", !each.terminal)
			screen := draw()
			show(t, screen)
			name := each.kind + " folded " + map[bool]string{true: "yes", false: "no"}[folded]
			if got := regexp.MustCompile(`✕ Blocked +(\d+) ◆ Waiting +(\d+)`).FindStringSubmatch(screen); got == nil || got[1] != each.blocked || got[2] != each.waiting {
				t.Errorf("%s: counts %q, want %s and %s:\n%s", name, got, each.blocked, each.waiting, screen)
			}
			mark := map[string]string{"10": "✕", "01": "◆"}[each.blocked+each.waiting]
			row := regexp.MustCompile(`[▸▾] product[^│\n]*`).FindString(screen)
			if row == "" || mark != "" && !strings.Contains(row, mark) || mark == "" && strings.ContainsAny(row, "✕◆") {
				t.Errorf("%s: the squad's row is %q, want %q", name, row, mark)
			}
		}
	}
}

// When the runner does not confirm the stop, nothing is restarted, and the
// person reads the command that moves the member from a terminal.
func TestAWayOutThatCannotStopTheTurnNamesTheCommand(t *testing.T) {
	core, calls := wayOutTMT(t, `restart*) echo '{"identity":{"id":"`+sceneMember+`"},"operation":{"id":"op-1"}}' ;;
*) echo '{"version":1,"error":{"code":"MEMBER_UNAVAILABLE","message":"The runner did not confirm.","fix":"tmt restart --host pty --now -- ID"}}'; exit 1 ;;`)
	a, draw := askScene(t, askCommand("make"))
	a.focus = 0
	a.sendRestart("worker", restartRequest{identity: sceneMember, host: placeTerminal}, true)
	runJobs(t, a, core)
	screen := draw()
	show(t, screen)
	if !strings.Contains(screen, "tmt restart --host pty --now -- ID") {
		t.Errorf("no command:\n%s", screen)
	}
	want := []string{"restart --host=pty --json -- " + sceneMember, "api", "restart --cancel --json -- " + sceneMember}
	if got := calls(); !slices.Equal(got, want) {
		t.Errorf("calls %q, want the restart, the interrupt and no restart left behind", got)
	}
}

// When the terminal is held Core took no restart, so the turn runs on. And a
// restart that cannot be taken back is said.
func TestTheWayOutSaysWhatStayed(t *testing.T) {
	core, calls := wayOutTMT(t, `restart*) echo '{"error":{"code":"TERMINAL_BUSY","message":"busy"}}'; exit 5 ;;
*) echo '{"version":1,"result":{"reset":false,"running":["vim"],"seen":"x"}}' ;;`)
	a, _ := askScene(t, askCommand("make"))
	a.sendRestart("worker", restartRequest{identity: sceneMember, host: placeTerminal}, true)
	a.jobs[0].work(core)
	if got := calls(); !slices.Equal(got, []string{"restart --host=pty --json -- " + sceneMember, "api"}) {
		t.Errorf("held terminal: %q, want one check and no interrupt", got)
	}

	core, _ = wayOutTMT(t, `restart*--cancel*) echo '{"error":{"code":"X","message":"The store is busy."}}'; exit 5 ;;
restart*) echo '{"identity":{"id":"`+sceneMember+`"},"operation":{"id":"op-1"}}' ;;
*) echo '{"version":1,"error":{"code":"MEMBER_UNAVAILABLE","message":"The runner did not confirm.","fix":"tmt restart --host pty --now -- ID"}}'; exit 1 ;;`)
	a, draw := askScene(t, askCommand("make"))
	a.focus = 0
	a.sendRestart("worker", restartRequest{identity: sceneMember, host: placeTerminal}, true)
	runJobs(t, a, core)
	if screen := draw(); !strings.Contains(screen, "may still wait") || !strings.Contains(screen, "--now -- ID") {
		t.Errorf("nothing about the restart that stayed:\n%s", screen)
	}
}

// wayOutTMT is a tmt that answers by the cases of a shell and notes its calls.
func wayOutTMT(t *testing.T, cases string) (*Core, func() []string) {
	t.Helper()
	folder := t.TempDir()
	program, calls := filepath.Join(folder, "tmt"), filepath.Join(folder, "calls")
	script := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\ncat > /dev/null\ncase \"$*\" in\n" + cases + "\nesac\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Core{executable: program}, func() []string {
		got, _ := os.ReadFile(calls)
		return strings.Split(strings.TrimSpace(string(got)), "\n")
	}
}

// A start that would miss options stops nothing. The person reads which, and
// only the button goes on: neither a letter nor Enter does.
func TestAStartWithoutItsOptionsAsksBeforeItStopsTheTurn(t *testing.T) {
	core, calls := wayOutTMT(t, `restart*--accept-missing-options*) echo '{"identity":{"id":"`+sceneMember+`"},"operation":{"id":"op-1"}}' ;;
restart*) echo '{"error":{"code":"START_OPTIONS_MISSING","message":"worker was not started, and nothing was stopped. It would start without these options: -c.","suggestion":"To start it like this, run: tmt restart --accept-missing-options --host pty -- worker"}}'; exit 5 ;;
*) echo '{"version":1,"ok":true}' ;;`)
	first := "restart --host=pty --json -- " + sceneMember
	for name, away := range map[string]func(*boardApp){
		"a letter": func(a *boardApp) { typeText(a, "y") },
		"Enter":    func(a *boardApp) { pressKey(a, tui.KeyEnter, 0) },
	} {
		a, draw := askScene(t, askCommand("make"))
		a.sendRestart("worker", restartRequest{identity: sceneMember, host: placeTerminal}, true)
		runJobs(t, a, core)
		screen := draw()
		show(t, screen)
		for _, words := range []string{"Start worker without these options?", "-c.", "this turn is stopped", "later starts", "--host pty -- worker"} {
			if !strings.Contains(screen, words) {
				t.Fatalf("%s: no %q:\n%s", name, words, screen)
			}
		}
		a.jobs = nil
		if away(a); a.confirm != nil || len(a.jobs) != 0 {
			t.Fatalf("%s started it (%d jobs)", name, len(a.jobs))
		}
	}
	if got := calls(); !slices.Equal(got, []string{first, first}) {
		t.Fatalf("calls %q, want no interrupt", got)
	}
	a, draw := askScene(t, askCommand("make"))
	a.sendRestart("worker", restartRequest{identity: sceneMember, host: placeTerminal}, true)
	runJobs(t, a, core)
	draw()
	a.jobs = nil
	pressKey(a, tui.KeyLeft, 0)
	pressKey(a, tui.KeyEnter, 0)
	runJobs(t, a, core)
	if got := calls()[3:]; !slices.Equal(got, []string{"restart --accept-missing-options --host=pty --json -- " + sceneMember, "api"}) {
		t.Errorf("after the yes: %q", got)
	}
}

// A long command never takes the warning and the way out off the row.
func TestALongCommandKeepsTheWayOutInView(t *testing.T) {
	for _, size := range [][2]uint16{{155, 48}, {200, 50}, {100, 40}, {80, 30}} {
		a, _ := askScene(t)
		wait, err := Decode([]byte(`{"kind":"command","line":"Runs npm run e2e -- --project chromium --grep 'the whole of a long name' · If it waits for a key, continue in a terminal","sinceMs":1,"actions":["interrupt","moveNow"]}`))
		if err != nil {
			t.Fatal(err)
		}
		a.references.agents[sceneMember].parameters.Set("wait", wait)
		a.focus = 1
		screen := screenOf(a, size[0], size[1])
		show(t, screen)
		if !strings.Contains(screen, "waits for a key?") || !strings.Contains(screen, " t  ") || !strings.Contains(screen, "Runs") {
			t.Errorf("%v: the warning or the way out is not in view:\n%s", size, screen)
		}
		hit := a.glance.leaveHit
		if !a.glanceMouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.X + 1, Row: hit.Y}) || a.confirm == nil {
			t.Errorf("%v: the button does nothing", size)
		}
	}
}

// The buttons beside a state name their key only where it works: in the message
// field it is a letter of the message, and the button still does it.
func TestTheButtonsNameAKeyOnlyWhereItWorks(t *testing.T) {
	a, _ := askScene(t)
	draw := func() string { return screenOf(a, 220, 50) } // room for both
	wait, err := Decode([]byte(`{"kind":"command","line":"Runs make · If it waits for a key, continue in a terminal","sinceMs":1,"actions":["interrupt","moveNow"]}`))
	if err != nil {
		t.Fatal(err)
	}
	a.references.agents[sceneMember].parameters.Set("wait", wait)
	a.focus = 1
	if screen := draw(); !strings.Contains(screen, " s  "+stateStop) || !strings.Contains(screen, " t  "+stateLeave) {
		t.Errorf("no keys in the chat:\n%s", screen)
	}
	a.composeMessage()
	screen := draw()
	show(t, screen)
	if strings.Contains(screen, " s  "+stateStop) || strings.Contains(screen, " t  "+stateLeave) || !strings.Contains(screen, stateStop) || !strings.Contains(screen, stateLeave) {
		t.Errorf("in the message field the buttons stand without their keys:\n%s", screen)
	}
	hit := a.glance.stopHit
	if !a.glanceMouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.X + 1, Row: hit.Y}) || len(a.jobs) != 1 {
		t.Error("the button does nothing from the message field")
	}
}

// A line that names the terminal has the way there beside it.
func TestALineThatNamesTheTerminalHasTheWayThere(t *testing.T) {
	for kind, line := range map[string]string{
		"mcpSignIn": "MCP server docs requested a browser. Continue in a terminal.",
		"updated":   "The installed tool changed. Restart or continue in a terminal.",
	} {
		for _, action := range []string{"interrupt", "reply"} {
			for _, size := range [][2]uint16{{155, 48}, {100, 40}, {80, 30}} {
				a, _ := askScene(t)
				wait, err := Decode([]byte(`{"kind":"` + kind + `","line":"` + line + `","sinceMs":1,"actions":["` + action + `","moveNow"]}`))
				if err != nil {
					t.Fatal(err)
				}
				a.references.agents[sceneMember].parameters.Set("wait", wait)
				a.focus = 1
				screen := screenOf(a, size[0], size[1])
				show(t, screen)
				if !strings.Contains(screen, line[:18]) || !strings.Contains(screen, " t  ") {
					t.Errorf("%s %s %v: the line or the way there is not in view:\n%s", kind, action, size, screen)
				}
				hit := a.glance.leaveHit
				if !a.glanceMouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.X + 1, Row: hit.Y}) || a.confirm == nil {
					t.Errorf("%s %v: the button does nothing", kind, size)
				}
			}
		}
	}
}

// A notice in the background does not hide that a question was lost.
func TestALostQuestionShowsBesideAnMCPNotice(t *testing.T) {
	a, _ := askScene(t)
	wait, err := Decode([]byte(`{"kind":"mcpFailed","line":"The MCP server docs did not start.","sinceMs":1,"actions":["moveNow"]}`))
	if err != nil {
		t.Fatal(err)
	}
	parameters := a.references.agents[sceneMember].parameters
	parameters.Set("wait", wait)
	parameters.Set("questionLost", true)
	if state := a.stateOf(sceneMember); state == nil || state.kind != "questionLost" {
		t.Errorf("state %+v", state)
	}
	a.glance.askedAgain = map[string]bool{sceneMember: true}
	if state := a.stateOf(sceneMember); state == nil || state.kind != "mcpFailed" {
		t.Errorf("after it was asked again: %+v", state)
	}
}

// The words beside a name never touch it, however long the name is.
func TestChatOnlyNeverTouchesTheName(t *testing.T) {
	a, _ := askScene(t)
	hint := a.memberOpenHint(memberTarget(ptr(sceneRoom), sceneMember))
	shown := 0
	for width := uint16(16); width < 40; width++ {
		area := tui.NewRect(0, 0, width, 1)
		b := tui.EmptyBuffer(area)
		source := OpsTreeRow{Target: memberTarget(ptr(sceneRoom), sceneMember), Title: "broken-only"}
		paintTreeRow(b, area, []fieldSlot{{FieldAgent, area}}, &treeRowPaint{source: &source, openHint: hint}, boardLooks()[0].look)
		if bufferContains(b, "onlychat") {
			t.Errorf("%d: the name and the words run together", width)
		}
		if bufferContains(b, "broken-only") && bufferContains(b, " chat only") {
			shown++
		}
	}
	if shown == 0 {
		t.Error("the words never show")
	}
}

// A long typed answer stays open and in view in every window that showed the
// choices, and goes out whole.
func TestALongTypedAnswerKeepsItsCard(t *testing.T) {
	for _, size := range [][2]uint16{{80, 24}, {80, 30}, {100, 30}, {100, 40}, {160, 50}, {200, 50}} {
		for _, n := range []int{0, 3, 8, 12, 16, 20, 90} {
			lines := []string{}
			for i := range n {
				lines = append(lines, "+line "+itoa(i)+".")
			}
			a, _ := askScene(t, askForm(askID, "permission", `"tool":{"name":"Edit","summary":"x","files":[{"path":"a.go","change":"update","diff":"`+strings.Join(lines, `\n`)+`"}]}`))
			draw := func() string { return screenOf(a, size[0], size[1]) }
			for range 60 {
				if strings.Contains(draw(), "Allow once") {
					break
				}
				pressKey(a, tui.KeyPageDown, 0)
			}
			for range 3 {
				pressKey(a, tui.KeyDown, 0)
				draw()
			}
			said, seen := "", 0
			for i := range 80 {
				word := "word " + string(rune(0x2800+i)) // one cell, so no wrap splits it
				said += word
				typeText(a, word)
				if screen := draw(); !a.glance.editing || a.confirm != nil || !strings.Contains(screen, "Allow once") {
					t.Fatalf("%v, %d lines: the answer is lost after %d characters:\n%s", size, n, len(said), screen)
				} else if strings.Contains(screen, word[5:]) {
					seen++
				}
			}
			if seen < 70 { // a full last row leaves the text cursor on an empty one
				t.Fatalf("%v, %d lines: what is typed shows %d times of 80:\n%s", size, n, seen, draw())
			}
			if n == 90 && size[1] == 40 {
				show(t, draw())
			}
			if a.glance.text.String() != said || a.glance.ask.open != askID {
				t.Fatalf("%v, %d lines: the field has %q, open %q", size, n, a.glance.text.String(), a.glance.ask.open)
			}
			a.glance.armedMS = 0
			before := len(a.jobs)
			pressKey(a, tui.KeyEnter, 0)
			if len(a.jobs) == before {
				t.Fatalf("%v, %d lines: Enter sent nothing", size, n)
			}
		}
	}
}

// Other actions of a state are another card, so a chosen stop never turns into
// a message.
func TestAChosenActionNeverBecomesAnother(t *testing.T) {
	a, draw := askScene(t)
	parameters := a.references.agents[sceneMember].parameters
	wait := func(actions string) {
		value, err := Decode([]byte(`{"kind":"usageLimit","line":"The usage limit is reached.","sinceMs":1,"actions":[` + actions + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		parameters.Set("wait", value)
	}
	wait(`"interrupt"`)
	draw()
	a.glance.armedMS = 0
	pressKey(a, tui.KeyDown, 0)
	if screen := draw(); a.glance.choice != 0 || !strings.Contains(screen, stateStop) {
		t.Fatalf("choice %d:\n%s", a.glance.choice, screen)
	}
	wait("")
	before := len(a.jobs)
	if screen := draw(); a.glance.choice != -1 || !strings.Contains(screen, stateGoOn) {
		t.Fatalf("choice %d:\n%s", a.glance.choice, screen)
	}
	pressKey(a, tui.KeyEnter, 0)
	if len(a.jobs) != before {
		t.Fatal("Enter for the stop sent a message")
	}
}

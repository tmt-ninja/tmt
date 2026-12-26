package ops

import (
	"os"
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
	parameters.Set("questionLost", nil)
	draw()
	parameters.Set("questionLost", true)
	if screen := draw(); !strings.Contains(screen, stateAgain) {
		t.Fatalf("the next lost question is not shown:\n%s", screen)
	}
}

package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func glanceScene(t *testing.T) (*boardApp, func() string) {
	t.Helper()
	a := sceneBoard(t, boardLooks()[0].look)
	target := memberTarget(ptr(sceneRoom), sceneMember)
	a.workspace.Selected = &target
	a.focus = 1
	draw := func() string { return screenOf(a, 160, 50) }
	draw()
	a.setGlance(sceneMember, &memberGlance{phase: "menu", answerable: true, menu: &glanceMenu{
		id: "drink", state: "drink.0", title: "Which drink?", hint: "Enter to select · Esc to cancel",
		options: []glanceOption{{label: "Tea", cursor: true}, {label: "Coffee"}, {label: "Type something", text: true}},
	}})
	draw()
	a.glance.armedMS = 0
	a.jobs = nil
	return a, draw
}

func TestTypedFormAnswerHasTheRealTextCursor(t *testing.T) {
	a, draw := glanceScene(t)
	if a.inputCaret != nil {
		t.Fatal("a choice has no text cursor")
	}
	pressKey(a, tui.KeyDown, 0)
	pressKey(a, tui.KeyDown, 0)
	draw()
	if !a.glance.editing || a.inputCaret == nil {
		t.Fatalf("the text option takes typing at once: %+v", a.inputCaret)
	}
	start := *a.inputCaret
	typeText(a, "好像怪")
	draw()
	if got := *a.inputCaret; got.Y != start.Y || got.X != start.X+6 {
		t.Fatalf("cursor after three wide characters: %v from %v", got, start)
	}
	pressKey(a, tui.KeyLeft, 0)
	draw()
	if got := *a.inputCaret; got.X != start.X+4 || a.focused() != PaneReplies {
		t.Fatalf("cursor after Left: %v from %v", got, start)
	}
	// A long answer wraps, and the cursor goes with it.
	pressKey(a, tui.KeyEnd, 0)
	typeText(a, strings.Repeat("字", 60))
	draw()
	if got := *a.inputCaret; got.Y <= start.Y-1 || got.X >= 160 {
		t.Fatalf("wrapped cursor: %v", got)
	}
	// The other options stay one key away, and the text comes back.
	pressKey(a, tui.KeyUp, 0)
	draw()
	if a.glance.editing || a.glance.choice != 1 || a.inputCaret != nil {
		t.Fatal("Up leaves the text")
	}
	pressKey(a, tui.KeyDown, 0)
	if !a.glance.editing || !strings.HasPrefix(a.glance.text.String(), "好像怪") {
		t.Fatal("the text was lost")
	}
}

func TestEscapeCancelsAFormAfterAQuestion(t *testing.T) {
	a, draw := glanceScene(t)
	pressKey(a, tui.KeyEsc, 0)
	if screen := draw(); a.focused() != PaneReplies || !strings.Contains(screen, "Cancel this question?") || len(a.jobs) != 0 {
		t.Fatalf("Esc asks first and stays on the form\n%s", screen)
	}
	pressKey(a, tui.KeyEsc, 0)
	if a.glance.asking || len(a.jobs) != 0 {
		t.Fatal("Esc again keeps the form")
	}
	pressKey(a, tui.KeyLeft, 0)
	if a.focused() == PaneReplies {
		t.Fatal("Left goes to the list")
	}
	a.focus = 1
	draw()
	pressKey(a, tui.KeyEsc, 0)
	typeText(a, "y")
	if a.glance.sending != sceneMember || len(a.jobs) != 1 {
		t.Fatalf("y cancels once: %d jobs", len(a.jobs))
	}
}

func TestAnsweredFormsLeaveBeforeTheirRecord(t *testing.T) {
	a, _ := glanceScene(t)
	snapshot := a.snapshot()
	snapshot.Forms = []providerForm{{formID: "old", identityID: sceneMember, kind: "question"}, {formID: "new", identityID: sceneMember, kind: "question"}}
	a.glance.done = map[string]bool{"old": true}
	if forms := a.openForms(snapshot, sceneMember); len(forms) != 1 || forms[0].formID != "new" || len(snapshot.Forms) != 2 {
		t.Fatalf("open forms: %+v", forms)
	}
}

func TestScopedPermissionNeedsSeparateConfirmation(t *testing.T) {
	a, draw := glanceScene(t)
	m := &glanceMenu{scope: "decision", id: "p", state: "p.1", title: "Read sheet", options: []glanceOption{{label: "Scope · Allow once ▾"}, {label: "Reject"}, {label: "Allow", cursor: true}}}
	a.setGlance(sceneMember, &memberGlance{phase: "menu", answerable: true, menu: m})
	if screen := draw(); !strings.Contains(screen, "PERMISSION") || !strings.Contains(screen, "Allow once") {
		t.Fatal(screen)
	}
	a.glance.armedMS = 0
	pressKey(a, tui.KeyEnter, 0)
	draw()
	pressKey(a, tui.KeyEnter, 0)
	if !a.glance.confirming || len(a.jobs) != 0 {
		t.Fatal("Enter alone authorized a tool")
	}
	pressKey(a, tui.KeyEsc, 0)
	if a.glance.confirming || len(a.jobs) != 0 {
		t.Fatal("cancel sent input")
	}
	a.paintFormCard(tui.EmptyBuffer(tui.NewRect(0, 0, 25, 6)), tui.NewRect(0, 0, 25, 6), a.openForm(a.snapshot(), sceneMember))
	a.answerGlance(sceneMember, m)
	if len(a.jobs) != 0 || a.glance.confirming {
		t.Fatal("clipped form actionable")
	}
	draw()
	// Advance beyond the double-click guard without sleeping.
	a.glance.armedMS = 0
	pressKey(a, tui.KeyEnter, 0)
	if !a.glance.confirming || len(a.jobs) != 0 {
		t.Fatal("expected a fresh confirmation")
	}
	draw()
	typeText(a, "y")
	if len(a.jobs) != 1 {
		t.Fatal("no explicit answer")
	}
}

func TestAWorkingAgentIsQuietOnlyWithoutNewOutput(t *testing.T) {
	var g glanceState
	const minute = 60_000
	view := func(mark string) *memberGlance {
		return &memberGlance{phase: "working", status: "Churning…", mark: mark}
	}
	for at := uint64(0); at <= 4; at++ {
		g.look("a", view("same"), minute+at*minute)
	}
	if _, ok := g.quiet("a", 3*minute); ok {
		t.Fatal("two minutes are not quiet yet")
	}
	if quiet, ok := g.quiet("a", 5*minute); !ok || quiet != 4*minute {
		t.Fatalf("quiet = %d %v", quiet, ok)
	}
	if _, ok := g.quiet("a", 7*minute); ok {
		t.Fatal("an old look proves nothing")
	}
	g.look("a", view("new"), 5*minute)
	if _, ok := g.quiet("a", 5*minute); ok {
		t.Fatal("new output ends it")
	}
	g.look("a", &memberGlance{}, 6*minute)
	if len(g.moved) != 0 {
		t.Fatal("no work, no clock")
	}
}

func TestStatusLineSaysWhatBecameOfMyMessage(t *testing.T) {
	a, _ := glanceScene(t)
	a.setGlance(sceneMember, nil)
	target := *a.workspace.Selected
	now := nowMS()
	member := a.snapshot().Roster.Members[sceneMember]
	session := a.conversation.session(keyOf(a.viewerID(), sceneMember))
	session.outgoing = nil
	session.sent = []restoredSend{{request: "r", atMS: now - 5000, messageState: &deliveryFeedback{state: feedbackDelivered, text: "delivered"}}}
	session.working = &workingView{available: true, steps: 7}
	status := func(phase Phase, since uint64) string {
		member.Activity = ObservedActivity{Phase: phase, SinceMS: &since}
		return a.workingStatusFor(target)
	}
	if got := status(PhaseIdle, now-60_000); !strings.Contains(got, "delivered · waiting for") || !strings.Contains(got, "to start · 5s") {
		t.Fatalf("not begun: %q", got)
	}
	if got := status(PhaseWorking, now-4000); !strings.Contains(got, "on your message · ") || !strings.HasSuffix(got, ", step 7") {
		t.Fatalf("on it: %q", got)
	}
	if got := status(PhaseWorking, now-60_000); !strings.Contains(got, "has your message · ") {
		t.Fatalf("older turn: %q", got)
	}
	if got := status(PhaseIdle, now-1000); got != "" {
		t.Fatalf("a finished turn leaves no line: %q", got)
	}
	session.sent[0].messageState.state = feedbackAnswered
	if got := status(PhaseWorking, now-4000); strings.Contains(got, "message") {
		t.Fatalf("answered: %q", got)
	}
}

// Core says after a minute that an idle agent shows no sign of a text. Nothing
// changes in Core at that moment, so the open board has to ask again itself.
func TestOpenBoardReadsASilentMessageAgain(t *testing.T) {
	a, _ := glanceScene(t)
	a.setGlance(sceneMember, nil)
	target, member := *a.workspace.Selected, a.snapshot().Roster.Members[sceneMember]
	session := a.conversation.session(keyOf(a.viewerID(), sceneMember))
	session.outgoing = nil
	asks := func(sentAgo, idleFor uint64, phase Phase, feedback deliveryFeedback) bool {
		now := nowMS()
		since := now - idleFor
		member.Activity = ObservedActivity{Phase: phase, SinceMS: &since}
		session.sent = []restoredSend{{request: "r", atMS: now - sentAgo, messageState: &feedback}}
		session.silent, a.rowDetails.sentStale = silentRead{}, false
		a.workingStatusFor(target)
		first := a.rowDetails.sentStale
		a.rowDetails.sentStale = false
		a.workingStatusFor(target)
		if a.rowDetails.sentStale {
			t.Error("the same moment is read twice")
		}
		return first
	}
	delivered := deliveryFeedback{state: feedbackDelivered, text: "delivered"}
	for _, test := range []struct {
		name             string
		sentAgo, idleFor uint64
		phase            Phase
		feedback         deliveryFeedback
		want             bool
	}{
		{"a minute has passed", 63_000, 90_000, PhaseIdle, delivered, true},
		{"not yet", 55_000, 90_000, PhaseIdle, delivered, false},
		{"idle only now", 90_000, 5_000, PhaseIdle, delivered, false},
		{"idle for a minute after another turn", 200_000, 63_000, PhaseIdle, delivered, true},
		{"at work", 90_000, 80_000, PhaseWorking, delivered, false},
		{"answered", 90_000, 95_000, PhaseIdle, deliveryFeedback{state: feedbackAnswered, text: "answered"}, false},
		{"long ago", unseenLimitMS + 60_000, unseenLimitMS + 90_000, PhaseIdle, delivered, false},
	} {
		if got := asks(test.sentAgo, test.idleFor, test.phase, test.feedback); got != test.want {
			t.Errorf("%s: asks again %t", test.name, got)
		}
	}
	command := deliveryFeedback{state: feedbackDelivered, text: "sent, a command of the agent's own"}
	now := nowMS()
	since := now - 90_000
	member.Activity = ObservedActivity{Phase: PhaseIdle, SinceMS: &since}
	session.sent = []restoredSend{{request: "r", atMS: now - 70_000, messageState: &command}}
	if got := a.workingStatusFor(target); got != "" {
		t.Errorf("a command waits for no turn: %q", got)
	}
}

// A person cannot allow a command that the card has no room to show.
func TestAPermissionIsReadBeforeItIsAnswered(t *testing.T) {
	const command = "npm run test:contract -- --update-snapshots && rm -rf build"
	for _, size := range [][2]uint16{{80, 24}, {80, 30}, {80, 34}, {100, 30}, {80, 40}, {160, 50}} {
		open := func() (*boardApp, func() string) {
			a := sceneBoard(t, boardLooks()[0].look)
			a.focus = 1
			draw := func() string { return screenOf(a, size[0], size[1]) }
			draw()
			a.setGlance(sceneMember, &memberGlance{phase: "menu", answerable: true, menu: &glanceMenu{id: "p", state: "p.0", title: "Do you want to proceed?", hint: "Esc to cancel",
				body:    []string{"Bash command", "", command, "Run the contract tests", "", "This command requires approval"},
				options: []glanceOption{{label: "Yes", cursor: true}, {label: "Yes, and don't ask again for: npm run"}, {label: "No"}}}})
			draw()
			a.glance.armedMS, a.jobs = 0, nil
			return a, draw
		}
		a, draw := open()
		screen, seen := draw(), false
		if strings.Contains(screen, "3  No") {
			if !strings.Contains(screen, command) {
				t.Fatalf("%v: choices without the command\n%s", size, screen)
			}
			continue
		}
		typeText(a, "1 2")
		a.answerGlance(sceneMember, a.menuOf(sceneMember))
		if len(a.jobs) != 0 || a.glance.choice != 0 {
			t.Fatalf("%v: a hidden choice was taken", size)
		}
		for range 20 {
			screen = draw()
			seen = seen || strings.Contains(screen, command)
			if strings.Contains(screen, "3  No") {
				break
			}
			a.glance.armedMS = 0
			pressKey(a, tui.KeyEnter, 0)
			if len(a.jobs) != 0 {
				t.Fatalf("%v: Enter answered while reading\n%s", size, screen)
			}
		}
		if !seen || !strings.Contains(screen, "3  No") {
			t.Fatalf("%v: read %v, then no choices\n%s", size, seen, screen)
		}
		pressKey(a, tui.KeyEnter, 0)
		if len(a.jobs) != 0 {
			t.Fatalf("%v: the Enter that opened the choices answered", size)
		}
		a.glance.armedMS = 0
		pressKey(a, tui.KeyEnter, 0)
		if len(a.jobs) != 1 {
			t.Fatalf("%v: the read request takes its answer", size)
		}

		// The mouse goes the same way.
		a, draw = open()
		draw()
		for _, hit := range a.glance.hits {
			if hit.option >= 0 || hit.option == glanceAnswer {
				t.Fatalf("%v: a click can answer: %+v", size, hit)
			}
		}

		// Also with no card at all, and before the first frame of a new menu.
		a.paintFormCard(tui.EmptyBuffer(tui.NewRect(0, 0, 20, 3)), tui.NewRect(0, 0, 20, 3), a.openForm(a.snapshot(), sceneMember))
		a.glance.unread, a.glance.armedMS = "", 0
		pressKey(a, tui.KeyEnter, 0)
		if len(a.jobs) != 0 || a.notice == nil {
			t.Fatalf("%v: a form without room was answered", size)
		}
	}
}

func TestAQuestionShowsBeforeARestartThatWaitsForIt(t *testing.T) {
	a := restartCase(t, "restart-rows", boardLooks()[0].look, [2]uint16{160, 40})
	if screen := screenOf(a, 160, 40); !strings.Contains(screen, "◷ restarts") {
		t.Fatal(screen)
	}
	a.setGlance(sceneMember, &memberGlance{phase: "menu", answerable: true, menu: &glanceMenu{id: "q", state: "q.0", title: "Which drink?", options: []glanceOption{{label: "Tea", cursor: true}, {label: "Coffee"}}}})
	if screen := screenOf(a, 160, 40); !strings.Contains(screen, "◆ question") || strings.Contains(screen, "◷ restarts") || !strings.Contains(screen, "⠋ handoff") {
		t.Fatal(screen)
	}
	a.setGlance(sceneMember, nil)
	if screen := screenOf(a, 160, 40); !strings.Contains(screen, "◷ restarts") {
		t.Fatal(screen)
	}
}

func TestACutRequestOffersNoChoice(t *testing.T) {
	a, draw := glanceScene(t)
	show := func(title, options string) string {
		value, err := Decode([]byte(`{"phase":"menu","answerable":true,"menu":{"id":"` + title + `","state":"` + title + `","title":"` + title + `","body":["rm -rf build"],"hint":"Esc to cancel","cut":true,"options":[` + options + `]}}`))
		if err != nil {
			t.Fatal(err)
		}
		a.focus = 1
		a.setGlance(sceneMember, parseGlance(value))
		screen := draw()
		a.glance.armedMS, a.jobs, a.notice = 0, nil, nil
		return screen
	}
	screen := show("Do you want to proceed?", `{"label":"Yes","cursor":true},{"label":"No"}`)
	if strings.Contains(screen, "1  Yes") || !strings.Contains(screen, "Only a part of this request can be read here · t answers in the terminal") || !strings.Contains(screen, "Esc Cancel") {
		t.Fatal(screen)
	}
	typeText(a, "1")
	pressKey(a, tui.KeyEnter, 0)
	if len(a.jobs) != 0 || a.notice == nil {
		t.Fatal("a cut request was answered")
	}
	for _, hit := range a.glance.hits {
		if hit.option != glanceCancel {
			t.Fatalf("a click can answer: %+v", hit)
		}
	}
	const text = `{"label":"Tea","cursor":true},{"label":"Type something.","text":true}`
	if screen := show("Do you want to proceed?", text); strings.Contains(screen, "1  Tea") {
		t.Fatal(screen)
	}
	// A question asks for no permission.
	if screen := show("Which drink?", text); !strings.Contains(screen, "1  Tea") {
		t.Fatal(screen)
	}
}

// What the person saw is what the key answers.
func TestAKeyNeverAnswersARequestThatWasNotDrawn(t *testing.T) {
	a, draw := glanceScene(t)
	a.focus = 1
	ask := func(id string) {
		a.setGlance(sceneMember, &memberGlance{phase: "menu", answerable: true, menu: &glanceMenu{id: id, state: id + ".0", title: "Allow " + id + "?", options: []glanceOption{{label: "Yes", cursor: true}, {label: "No"}}}})
	}
	ask("one")
	draw()
	a.glance.armedMS, a.jobs = 0, nil
	var answer glanceHit
	for _, hit := range a.glance.hits {
		if hit.option == glanceAnswer {
			answer = hit
		}
	}
	click := func() {
		a.glanceMouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: answer.area.X, Row: answer.area.Y})
	}
	ask("two")
	for range 2 {
		pressKey(a, tui.KeyEnter, 0)
		click()
		a.glance.armedMS = 0 // However long the frame takes.
	}
	if len(a.jobs) != 0 {
		t.Fatal("the choice for the old request answered the new one")
	}
	draw()
	pressKey(a, tui.KeyEnter, 0)
	click()
	if len(a.jobs) != 0 || a.glance.armedMS == 0 {
		t.Fatal("the half second counts from the frame that drew the card")
	}
	armed := a.glance.armedMS
	if draw(); a.glance.armedMS != armed {
		t.Fatal("a later frame of the same card starts it again")
	}
	a.glance.armedMS = 0
	if pressKey(a, tui.KeyEnter, 0); len(a.jobs) != 1 {
		t.Fatal("the drawn request takes its answer")
	}
}

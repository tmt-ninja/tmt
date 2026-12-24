package ops

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// person types on a board as a terminal delivers it, with all keys in one run.
type person struct {
	t *testing.T
	b *BoardSession
	a *boardApp
	// closes, when set, closes the agent's form while an answer is on its way.
	closes func()
}

func newPerson(t *testing.T) *person {
	a := sceneBoard(t, boardLooks()[0].look)
	a.snapshot().Preferences.LiveBoardOff = false
	a.references.agents = map[string]inventoryAgent{sceneMember: {name: "worker", canonical: "worker"}}
	p := &person{t: t, b: &BoardSession{app: a}, a: a}
	p.b.Draw(160, 40)
	return p
}

func (p *person) press(code tui.KeyCode) {
	p.b.Input(tui.KeyInputEvent(code, tui.KeyModNone))
	p.b.Draw(160, 40)
}

func (p *person) types(text string) {
	for _, letter := range text {
		if letter == '\n' {
			p.press(tui.KeyCode{Kind: tui.KeyEnter})
		} else {
			p.press(tui.CharKey(letter))
		}
	}
}

func (p *person) rests() { p.a.typed.at = time.Now().Add(-typingGap) }

func (p *person) shows(want string) {
	p.t.Helper()
	if text := strings.Join(frameText(p.b.Draw(160, 40)), "\n"); !strings.Contains(text, want) {
		p.t.Fatalf("no %q in\n%s", want, text)
	}
}

const (
	writeTo    = "Press Enter to write to worker"
	pressAgain = "Enter right after typing does nothing here. Press it again."
)

// Edit agent opens for the e of "ex...", and takes nothing of the sentence:
// neither the name nor a save.
func TestASentenceDoesNotRenameTheAgent(t *testing.T) {
	for how, goOn := range map[string]func(p *person){
		"typed":  func(p *person) { p.types("xactly do it\n"); p.shows(pressAgain) },
		"pasted": func(p *person) { p.b.Input(tui.Event{Kind: tui.EventPaste, Paste: "xactly do it"}) },
	} {
		t.Run(how, func(t *testing.T) {
			p := newPerson(t)
			p.types("e")
			c := p.a.newMember
			if c == nil || !c.shown || c.edit == nil {
				t.Fatal("e does not open Edit agent")
			}
			before, jobs := c.draft.fields[slotName].String(), len(p.a.jobs)
			goOn(p)
			if got := c.draft.fields[slotName].String(); got != before || len(p.a.jobs) != jobs || p.a.newMember != c || !c.shown {
				t.Fatalf("name %q, was %q; %d jobs, were %d", got, before, len(p.a.jobs), jobs)
			}
		})
	}
}

func TestALetterInsideTypedTextIsNoShortcut(t *testing.T) {
	// f runs nothing on an agent, so any effect comes from a later letter.
	p := newPerson(t)
	jobs := len(p.a.jobs)
	p.types("first, please exit now, quit the test\n")
	if p.a.quit || p.a.modalOpen() || p.a.input != nil || p.a.searching || len(p.a.jobs) != jobs || p.a.typingHere() || p.a.tab != TabAgents {
		t.Fatalf("typed text ran something: quit %v, dialog %v, %d jobs, were %d, notice %+v", p.a.quit, p.a.modalOpen(), len(p.a.jobs), jobs, p.a.notice)
	}
	p.shows(writeTo)
	p.rests()
	p.press(tui.KeyCode{Kind: tui.KeyEnter})
	if p.a.input == nil {
		t.Fatal("Enter after a pause does not open the message")
	}
	p.types("quit")
	if got := p.a.input.text.String(); got != "quit" {
		t.Fatalf("the message got %q", got)
	}
}

func TestADialogTakesKeysAfterAPause(t *testing.T) {
	p := newPerson(t)
	p.types("ex")
	p.rests()
	p.types("yz")
	if got := p.a.newMember.draft.fields[slotName].String(); !strings.HasSuffix(got, "yz") {
		t.Fatalf("name %q after a pause", got)
	}
}

// People type into an empty field at once. Enter applies the search, or goes to
// the next field; the question at the end of a form still waits.
func TestAnEmptyFieldKeepsItsLetters(t *testing.T) {
	p := newPerson(t)
	p.types("/work\n")
	if p.a.searching || p.a.workspace.Query != "work" {
		t.Fatalf("search %q, open %v", p.a.workspace.Query, p.a.searching)
	}
	p.types("e")
	if c := p.a.newMember; c == nil || c.edit == nil {
		t.Fatal("a shortcut right after the search waits")
	}
	p = newPerson(t)
	p.types("nova\n")
	c := p.a.newMember
	if c == nil || !c.shown || c.draft.fields[slotName].String() != "ova" || c.at == focusSlot(slotName) {
		t.Fatal("a new agent's name lost its letters, or Enter does not go on")
	}
	jobs := len(p.a.jobs)
	p.types("\n\n\n\n\n\n\n\n")
	if !c.shown || len(p.a.jobs) != jobs {
		t.Fatal("Enter at typing speed created the agent")
	}
	p = newPerson(t)
	p.types("Nova\n")
	f := p.a.form
	if f == nil || f.kind != kindCreate || len(f.values) != 1 || f.values[0] != "ova" {
		t.Fatal("a new squad's name lost its letters, or Enter does not go on")
	}
	p.types("\n\n\n\n\n")
	if p.a.form != f || f.stage != stageReview {
		t.Fatalf("Enter at typing speed answered the review: stage %v", f.stage)
	}
	p.shows(pressAgain)
}

// j and k begin no run, so the letter after them is a shortcut too. What it
// opens still takes nothing.
func TestASentenceThatBeginsWithAMoveChangesNothing(t *testing.T) {
	for _, sentence := range []string{"just do it", "keep going"} {
		p := newPerson(t)
		roster, jobs, runs := p.a.snapshot().Roster, len(p.a.jobs), len(p.a.standalone.session)
		p.types(sentence + "\n")
		if c := p.a.newMember; c != nil && (c.edit == nil || c.draft.fields[slotName].String() != "worker") {
			t.Fatalf("%q reached the form: %q", sentence, c.draft.fields[slotName].String())
		}
		for _, job := range p.a.jobs[jobs:] {
			if job.progress != "Loading host templates…" {
				t.Fatalf("%q started %q", sentence, job.progress)
			}
		}
		if p.a.quit || p.a.confirm != nil || p.a.form != nil || p.a.input != nil || len(p.a.standalone.session) != runs ||
			!reflect.DeepEqual(roster, p.a.snapshot().Roster) {
			t.Fatalf("%q changed something: %+v", sentence, p.a.notice)
		}
	}
	p := newPerson(t)
	p.types("je")
	if c := p.a.newMember; c == nil || c.edit == nil {
		t.Fatal("a shortcut right after j waits")
	}
}

// y copies the text selected in the chat, and Enter right after it quotes it.
// Both answer the selection. T only changes the pane.
func TestKeysOfASelectionAndAPaneBeginNoRun(t *testing.T) {
	a := selectionCase(t, "selection-menu-bottom", boardLooks()[0].look)
	p := &person{t: t, b: &BoardSession{app: a}, a: a}
	if a.conversation.selection == nil || a.focused() != PaneReplies {
		t.Fatal("no text is selected in the chat")
	}
	for _, code := range []tui.KeyCode{tui.CharKey('y'), {Kind: tui.KeyEnter}} {
		p.b.Input(tui.KeyInputEvent(code, tui.KeyModNone)) // no Draw: the scene has its own size
	}
	if a.input == nil || len(a.input.inlineQuotes) != 1 {
		t.Fatalf("Enter right after y does not quote: %+v", a.notice)
	}
	p = newPerson(t)
	p.types("Te")
	if c := p.a.newMember; c == nil || c.edit == nil {
		t.Fatal("a shortcut right after T waits")
	}
}

// The keys of a dialog that the run did not open are no typing on the list.
func TestAShortcutRightAfterADialogsKeyActs(t *testing.T) {
	p := newPerson(t)
	p.types("?")
	p.rests()
	p.types("?q")
	if !p.a.quit {
		t.Fatal("q waits after the key that closed Help")
	}
}

// A sentence that begins with ! fills the command field, and its Enter runs
// nothing. After a pause Enter runs the command.
func TestASentenceThatBeginsWithTheRunKeyRunsNoCommand(t *testing.T) {
	const command = "make the build pass"
	for how, goOn := range map[string]func(p *person){
		"typed":  func(p *person) { p.types(command) },
		"pasted": func(p *person) { p.b.Input(tui.Event{Kind: tui.EventPaste, Paste: command}) },
	} {
		t.Run(how, func(t *testing.T) {
			p := newPerson(t)
			run := &p.a.standalone
			p.types("!")
			// The directory is known, so only the rule keeps Enter from running.
			resolveRunTarget(t, p.a)
			tasks := len(run.session)
			goOn(p)
			p.types("\n\n")
			if !run.editing() || run.page.form.command.String() != command || len(run.session) != tasks {
				t.Fatalf("editing %v, %d tasks, were %d", run.editing(), len(run.session), tasks)
			}
			p.shows(pressAgain)
			p.rests()
			p.types("\n")
			if !run.running() {
				t.Fatal("Enter after a pause does not run the command")
			}
			lastSessionRun(t, p.a)
		})
	}
}

func TestShortcutsStillActAtOnce(t *testing.T) {
	p := newPerson(t)
	down, up := tui.KeyCode{Kind: tui.KeyDown}, tui.KeyCode{Kind: tui.KeyUp}
	for _, code := range []tui.KeyCode{up, down, up, down} {
		p.press(code)
	}
	p.types("1213")
	if !p.a.flow.open {
		t.Fatal("a page key waits")
	}
	p.types("21")
	if p.a.flow.open || p.a.tab != TabAgents {
		t.Fatal("a page key waits after Flow")
	}
	p.types("e")
	if c := p.a.newMember; c == nil || c.edit == nil {
		t.Fatal("a shortcut after a move waits")
	}
	p = newPerson(t)
	p.types("?")
	if p.a.help == nil {
		t.Fatal("? does not open Help")
	}
	p.types("?")
	if p.a.help != nil {
		t.Fatal("the second ? does not close Help")
	}
	// The same key again is a repeat, not text.
	p = newPerson(t)
	hidden := func() bool { p.types("h"); return p.a.notice == nil || p.a.notice.text != writeTo }
	if !hidden() || !hidden() || !hidden() {
		t.Fatal("a repeated key does not act")
	}
}

func TestTheOwnTerminalTakesTextRightAfterT(t *testing.T) {
	p := newPerson(t)
	builtIn(p.a)
	p.types("t")
	if !p.a.typingHere() {
		t.Fatal("t opens no terminal")
	}
	p.types("he")
	if h := p.a.terminal.held; h == nil || len(h.events) != 2 {
		t.Fatal("the terminal lost typed letters")
	}
}

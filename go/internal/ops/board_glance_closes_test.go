package ops

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func drinkMenu() *memberGlance {
	return &memberGlance{phase: "menu", answerable: true, menu: &glanceMenu{
		id: "drink", state: "drink.0", title: "Which drink?", hint: "Enter to select · Esc to cancel",
		options: []glanceOption{{label: "Tea", cursor: true}, {label: "Coffee"}, {label: "Type something", text: true}},
	}}
}

// formPerson looks at an agent's open form, and may answer it.
func formPerson(t *testing.T) *person {
	a, _ := glanceScene(t)
	a.snapshot().Preferences.LiveBoardOff = false
	return &person{t: t, b: &BoardSession{app: a}, a: a}
}

func (p *person) shown(view *memberGlance) {
	p.a.setGlance(sceneMember, view)
	p.b.Draw(160, 50)
}

// answer sends the choice with Enter to a Core that says reply.
func (p *person) answer(reply string) {
	p.t.Helper()
	p.press(tui.KeyCode{Kind: tui.KeyEnter})
	if len(p.a.jobs) != 1 {
		p.t.Fatalf("%d answers", len(p.a.jobs))
	}
	exit := ""
	if strings.HasPrefix(reply, `{"error"`) {
		exit = "; exit 1"
	}
	path := filepath.Join(p.t.TempDir(), "tmt")
	writeRawExecutable(p.t, path, "cat >/dev/null; printf '%s\\n' '"+reply+"'"+exit+"\n")
	job := p.a.jobs[0]
	p.a.jobs = nil
	if p.closes != nil {
		p.closes()
	}
	job.work(&Core{executable: path})(p.a)
	p.b.Draw(160, 50)
}

func (p *person) draft() string {
	draft := p.a.composer.drafts[draftKey{sender: *p.a.view.meID, recipient: sceneMember}]
	return draft.text.String()
}

// A menu that was answered or that closed is a new question when it shows
// again: the agent's own option is selected, and an Enter meant for something
// else gives no answer (#9008).
func TestAMenuThatComesBackIsANewQuestion(t *testing.T) {
	for how, back := range map[string]func(p *person){
		"closed": func(p *person) {
			p.shown(&memberGlance{answerable: true})
			p.shown(drinkMenu())
		},
		"answered and never seen closed": func(p *person) {
			p.answer(`{"delivered":true,"answerable":true,"phase":"menu","menu":{"id":"drink","state":"drink.0","title":"Which drink?","options":[{"label":"Tea","cursor":true},{"label":"Coffee"},{"label":"Type something","text":true}]}}`)
		},
	} {
		t.Run(how, func(t *testing.T) {
			p := formPerson(t)
			p.press(tui.KeyCode{Kind: tui.KeyDown})
			p.a.setGlance(sceneMember, func() *memberGlance { v := drinkMenu(); v.menu.state = "drink.1"; return v }())
			p.b.Draw(160, 50)
			if p.a.glance.choice != 1 {
				t.Fatal("a refresh of the open menu moved the choice")
			}
			back(p)
			if g := &p.a.glance; g.choice != 0 || g.editing || !g.text.IsEmpty() {
				t.Fatalf("option %d of the last answer is selected", g.choice+1)
			}
			p.press(tui.KeyCode{Kind: tui.KeyEnter})
			if len(p.a.jobs) != 0 {
				t.Fatal("an Enter right when the question comes back answers it")
			}
			p.a.glance.armedMS = 0
			p.press(tui.KeyCode{Kind: tui.KeyEnter})
			if len(p.a.jobs) != 1 {
				t.Fatal("a later Enter does not answer")
			}
		})
	}
}

// The form closes while a person types an answer: the text goes into the
// message to the agent, and the rest of the typing runs nothing (#9009).
func TestAFormThatClosesKeepsTheTypedAnswer(t *testing.T) {
	const said = "Question closed, answer not sent. Your text is in worker's message field."
	for name, c := range map[string]struct {
		draft, want string
		next        *memberGlance
	}{
		"closed":           {"", "keep the old", &memberGlance{answerable: true}},
		"a draft is there": {"look at main", "look at main\n\nkeep the old", nil},
		"another question": {"", "keep the old", func() *memberGlance { v := drinkMenu(); v.menu.id, v.menu.state = "food", "food.0"; return v }()},
	} {
		t.Run(name, func(t *testing.T) {
			p := formPerson(t)
			if c.draft != "" && !p.a.addToMessage(sceneMember, c.draft) {
				t.Fatal("no draft")
			}
			p.types("3keep the old")
			p.shown(c.next)
			p.shows(said)
			p.types(" w or !touch x\n")
			p.shows(said)
			if a := p.a; a.modalOpen() || a.input != nil || a.searching || a.standalone.shown || len(a.jobs) != 0 {
				t.Fatalf("the rest of the sentence did something: %d jobs", len(a.jobs))
			}
			if got := p.draft(); got != c.want {
				t.Fatalf("message field %q, want %q", got, c.want)
			}
		})
	}
}

// Text that has no message field to go to is said, not lost.
func TestAFormThatClosesSaysTheTextWithoutASender(t *testing.T) {
	p := formPerson(t)
	p.types("3keep the old")
	p.a.view.meID = nil
	p.shown(nil)
	if p.a.notice == nil || !strings.HasSuffix(p.a.notice.text, "Your text: keep the old") {
		t.Fatalf("notice %+v", p.a.notice)
	}
}

// A person who writes a message when the form closes writes on in it.
func TestAFormThatClosesLeavesTheOpenMessageAlone(t *testing.T) {
	p := formPerson(t)
	p.types("3tea")
	p.a.composeMessage()
	p.types("helo")
	p.press(tui.KeyCode{Kind: tui.KeyLeft})
	p.shown(nil)
	p.types("l")
	if p.a.input == nil || p.a.input.text.String() != "hello\n\ntea" {
		t.Fatalf("message %+v", p.a.input)
	}
}

// Core says what became of an answer whose form closed meanwhile.
func TestAnAnswerThatDidNotArriveKeepsItsText(t *testing.T) {
	for code, want := range map[string]struct {
		open bool
		said string
	}{
		"FORM_CLOSED":             {false, "Question closed, answer not sent. Your text is in worker's message field."},
		"FORM_DELIVERY_UNCERTAIN": {false, "Question closed, answer maybe sent. Your text is in worker's message field."},
		"FORM_CLOSED again":       {true, ""},
	} {
		t.Run(code, func(t *testing.T) {
			p := formPerson(t)
			p.types("3keep the old")
			before := p.a.glance.views[sceneMember]
			if !want.open {
				p.closes = func() { p.a.setGlance(sceneMember, nil) }
			}
			p.answer(`{"error":{"code":"` + strings.Fields(code)[0] + `","message":"No."}}`)
			if !want.open {
				if got := p.draft(); got != "keep the old" {
					t.Fatalf("message field %q", got)
				}
				p.shows(want.said)
			} else if p.a.glance.views[sceneMember] != before || p.a.glance.text.String() != "keep the old" || p.draft() != "" {
				t.Fatal("the open form lost its text")
			}
		})
	}
}

// A choice for a question that closed first: a fact, not a failure of the person's.
func TestAChoiceForAClosedQuestionSaysNothingWasSent(t *testing.T) {
	p := formPerson(t)
	p.types("1")
	p.answer(`{"error":{"code":"FORM_CLOSED","message":"No."}}`)
	if n := p.a.notice; n == nil || n.failed || n.text != "The question was already closed in the terminal. Nothing was sent." {
		t.Fatalf("notice %+v", n)
	}
}

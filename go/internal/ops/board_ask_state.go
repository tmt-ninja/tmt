package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Why a member without a terminal waits or stands still: Core's line as it is
// (`wait`, contracts/headless-agents-v1.md) and what the person can do. A
// state that it cannot leave by itself is a card like a question; one that
// passes, or that only informs, is the line above the message field.

// stopEndsWithin is how long a stopped turn may take to end before the board
// says that it did not.
const stopEndsWithin = 10_000

type askState struct {
	kind, line string
	sinceMS    uint64
	busy       bool // its turn runs, so it can be stopped
	stands     bool // it goes on only when the person does something
	mayWait    bool // its command runs so long that it may wait for a key
	leave      bool // its line names the terminal, so the way there is beside it
}

const (
	// waitsForKey is how Core ends the line of a command that runs for long.
	waitsForKey = " · If it waits for a key, continue in a terminal"
	// inTerminal is how Core ends a line that only a terminal helps with.
	inTerminal   = " Continue in a terminal."
	stateGoOn    = "Send “Go on”"
	stateStop    = "Stop this turn"
	stateStart   = "Start it again"
	stateLeave   = "Go on in a terminal"
	stateForm    = "state" // the kind of a card that is a state
	stateFormID  = "state:"
	stateMessage = "Go on"
	stateAgain   = "Ask it to repeat the question"
	againMessage = "Your last question was lost when you started again, and nobody answered it. Please ask it again."
)

// stateOf is the member's state, nil when nothing holds it up.
func (a *boardApp) stateOf(identity string) *askState {
	if !a.chatOnly(identity) || a.snapshot() == nil {
		return nil
	}
	if o := a.operationOf(identity); o != nil && o.state != "done" && o.state != "failed" {
		return nil
	}
	parameters := a.references.agents[identity].parameters
	if a.agentGone(OpsTarget{Kind: TargetMember, Identity: identity}, parameters) {
		return &askState{kind: "ended", line: "Its agent is not running. The conversation is kept.", stands: true}
	}
	if at, ok := a.glance.stopped[identity]; ok {
		switch {
		case !inTurn(parameters):
			delete(a.glance.stopped, identity)
		case nowMS() >= at+stopEndsWithin:
			return &askState{kind: "notStopped", line: "You stopped it, but its turn did not end yet.", sinceMS: at, stands: true}
		}
	}
	if Path(parameters, "questionLost") != true {
		delete(a.glance.askedAgain, identity)
	}
	lost := Path(parameters, "questionLost") == true && !inTurn(parameters) && !a.glance.askedAgain[identity]
	wait := Path(parameters, "wait")
	state := &askState{}
	state.kind, _ = Str(Path(wait, "kind"))
	state.line, _ = Str(Path(wait, "line"))
	state.sinceMS, _ = U64(Path(wait, "sinceMs"))
	actions, _ := Arr(Path(wait, "actions"))
	for _, action := range actions {
		state.busy = state.busy || action == "interrupt"
	}
	switch state.kind {
	case "", "message", "question", "approval":
		// The answer, or the form, stands in the chat. A lost question has neither.
		if state.kind == "" && lost {
			return lostQuestion()
		}
		return nil
	case "command", "retrying", "network":
		state.stands = !state.busy
		// Core adds this after minutes: nobody can press a key without a terminal.
		state.line, state.mayWait = strings.CutSuffix(state.line, waitsForKey)
		state.leave = state.mayWait
	case "notice", "updated", "mcpFailed", "mcpSignIn":
		if lost {
			return lostQuestion() // what only informs does not hide it
		}
		// The button beside the line says it, also where the line is cut.
		state.line, state.leave = strings.CutSuffix(state.line, inTerminal)
		state.leave = state.leave || state.kind == "updated"
	case "review", "reviewStopped":
		if lost {
			return lostQuestion()
		}
		// An automatic review is no question to the person. Only a turn that
		// ended with a refusal, and nothing said after it, waits for a word.
		state.stands = state.kind == "reviewStopped" && !state.busy
	default:
		state.stands = true
	}
	return state
}

func lostQuestion() *askState {
	return &askState{kind: "questionLost", line: "It started again, and its open question was lost without an answer.", stands: true}
}

// word is the state in the member's row; empty while it only informs.
func (s *askState) word() string {
	switch s.kind {
	case "command", "notice", "updated", "review":
		return ""
	case "reviewStopped":
		if !s.stands {
			return ""
		}
		return "not approved"
	case "ended":
		return "not running"
	case "failed":
		return "turn failed"
	case "network":
		return "no connection"
	case "retrying":
		return "tries again"
	case "usageLimit":
		return "usage limit"
	case "signedOut":
		return "signed out"
	case "contextFull":
		return "context full"
	case "mcpSignIn":
		return "MCP sign-in"
	case "mcpFailed":
		return "MCP failed"
	case "plan":
		return "plan"
	case "questionLost":
		return "question lost"
	case "notStopped":
		return "does not stop"
	}
	return "waits for you"
}

func (s *askState) mark(ascii bool) string {
	glyph := cardGlyph{ascii: ascii}
	switch s.kind {
	case "ended", "questionLost", "failed", "network", "usageLimit", "signedOut", "contextFull", "mcpFailed":
		return glyph.pick("✕", "x")
	}
	return glyph.pick("◆", "!")
}

// stateMenu is the card of a state that stands.
func (a *boardApp) stateMenu(identity string) *glanceMenu {
	state := a.stateOf(identity)
	if state == nil || !state.stands {
		return nil
	}
	menu := &glanceMenu{waiting: 1}
	switch {
	case state.kind == "ended":
		menu.options = append(menu.options, glanceOption{label: stateStart})
	case state.kind == "questionLost":
		menu.options = append(menu.options, glanceOption{label: stateAgain})
	case state.busy:
		menu.options = append(menu.options, glanceOption{label: stateStop})
	case state.kind == "failed" || state.kind == "network" || state.kind == "retrying" || state.kind == "usageLimit":
		menu.options = append(menu.options, glanceOption{label: stateGoOn})
	}
	menu.options = append(menu.options, glanceOption{label: stateLeave})
	// Other actions are another card: what was chosen never becomes something else.
	menu.id = stateFormID + state.kind + ":" + itoa(int(state.sinceMS)) + ":" + menu.options[0].label
	menu.state = menu.id
	menu.ask = &providerForm{formID: menu.id, identityID: identity, openedMS: state.sinceMS, kind: stateForm, message: &state.line, answerable: true, answerIn: "client"}
	return menu
}

func (a *boardApp) actOnState(member, action string) {
	name := a.memberName(member)
	switch action {
	case stateLeave:
		a.leaveChatOnly(member)
	case stateStop:
		a.stopTurn(member)
	case stateStart:
		a.sendRestart(name, restartRequest{identity: member, driver: a.references.agents[member].lastTool()}, false)
	case stateGoOn, stateAgain:
		if a.view.meID == nil {
			a.say("Write to " + name + " to go on.")
			return
		}
		a.glance.choice = -1
		words := stateMessage
		if action == stateAgain {
			words = againMessage
			if a.glance.askedAgain == nil {
				a.glance.askedAgain = map[string]bool{}
			}
			a.glance.askedAgain[member] = true
		}
		a.sendPlainChat("Message/"+member, *a.view.meID, member, name, words, words, func(a *boardApp) {
			if action == stateAgain {
				delete(a.glance.askedAgain, member) // it was not asked: the card comes back
			}
		})
	}
}

// heldUp is the state in which a member without a terminal counts for its
// squad: "blocked" or "waiting" while it goes on only when the person does
// something, else empty.
func (a *boardApp) heldUp(identity string) string {
	if !a.chatOnly(identity) {
		return ""
	}
	if state := a.stateOf(identity); state != nil && state.stands {
		if state.mark(true) == "x" {
			return "blocked"
		}
		return "waiting"
	}
	if a.asksNow(identity) {
		return "waiting"
	}
	return ""
}

// asksNow: a question or an approval of the member is open.
func (a *boardApp) asksNow(identity string) bool {
	menu := a.menuOf(identity)
	return menu != nil && (menu.ask == nil || menu.ask.kind != stateForm) || len(a.openForms(a.snapshot(), identity)) > 0
}

// keyAdvice stands in the row beside the button that goes on in a terminal.
const keyAdvice = " · waits for a key?"

// stateLine is a state that passes, in the row above the message field.
func (a *boardApp) stateLine(identity string) (*askState, string) {
	state := a.stateOf(identity)
	if state == nil || state.stands {
		return nil, ""
	}
	text := singleLine(state.line)
	if state.mayWait {
		text += keyAdvice
	}
	if now := nowMS(); state.sinceMS > 0 && now > state.sinceMS {
		text += " · " + workingElapsed((now-state.sinceMS)/1000)
		a.clock.changesAt(now - now%1000 + 1000)
	}
	return state, state.mark(a.asciiGlyphs) + " " + text
}

// stateRow is the state in the member's row.
func (a *boardApp) stateRow(identity string) (tui.Line, int, bool) {
	state := a.stateOf(identity)
	if state == nil || state.word() == "" {
		return tui.Line{}, 0, false
	}
	marker, role := state.mark(a.asciiGlyphs)+" "+state.word(), clistyle.RoleWaiting
	if strings.HasPrefix(marker, "✕") || strings.HasPrefix(marker, "x") {
		role = clistyle.RoleBlocked
	}
	return tui.LineFromSpans(tui.StyledSpan(marker, a.role(role)), tui.StyledSpan(" "+singleLine(state.line), a.role(clistyle.RoleMuted))), clistyle.DisplayWidth(marker), true
}

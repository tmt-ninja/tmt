package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// heldInput is what a person typed while the framed terminal still connects.
// It goes to the program once, in order, when the first screen is there.
type heldInput struct {
	identity string
	events   []tui.Event
	size     int
	// over: the limit was reached, and nothing after it is kept either.
	over bool
}

const (
	// heldInputLimit is the largest paste that a live terminal takes at once.
	heldInputLimit = messageLimit
	// heldKeySize is more than any one key's encoding.
	heldKeySize = 32
)

// typingInto names the terminal that has the keys: the framed one, the one
// typed into in the right panel, or the one that is still opening for it.
func (a *boardApp) typingInto() (string, bool) {
	if identity, framed := a.terminal.framedIdentity(); framed {
		return identity, true
	}
	switch m := &a.terminals; {
	case m.typing != nil:
		return *m.typing, true
	case m.opening != nil:
		return openingTerminal(*m.opening), true
	}
	return "", false
}

func openingTerminal(identity string) string { return "opening " + identity }

// typeInTerminal is a key or paste for the terminal that has the keys, kept
// while that one connects.
func (a *boardApp) typeInTerminal(event tui.Event) {
	t := &a.terminal
	t.typedAt = time.Now()
	identity, _ := a.typingInto()
	if !a.typingConnects() {
		a.typeNow(event)
		return
	}
	if t.held == nil || t.held.identity != identity {
		t.held = &heldInput{identity: identity}
	}
	size := heldKeySize + len(event.Paste)
	if t.held.over = t.held.over || t.held.size+size > heldInputLimit; t.held.over {
		t.setNotice(identity, ptr(noticeOverLimit))
		return
	}
	t.held.events = append(t.held.events, event)
	t.held.size += size
	t.setNotice(identity, ptr(noticeWaiting))
}

func (a *boardApp) typeNow(event tui.Event) {
	if event.Kind == tui.EventPaste {
		a.typeTerminalBytes(tui.TerminalPasteBytes(event.Paste, a.terminal.modes()))
		return
	}
	a.terminalKey(event.Key)
}

// typingConnects: the terminal that has the keys has no screen of this
// connection yet, and nothing says that its program cannot take input.
func (a *boardApp) typingConnects() bool {
	identity, typing := a.typingInto()
	if !typing {
		return false
	}
	if a.isFramed() {
		if term, _ := a.terminal.memberTerm(identity); term.paused || term.ended != nil {
			return false
		}
	} else if a.terminals.typing != nil {
		if _, row := a.terminals.find(identity); row == nil || row.ended {
			return false
		}
	}
	open := a.terminal.open
	return open == nil || open.identity != identity || open.view.condition.kind == conditionConnecting
}

// settleHeld sends the kept input when the terminal takes it, and says so
// when it never will.
func (a *boardApp) settleHeld() {
	t := &a.terminal
	held := t.held
	if held == nil || a.typingConnects() {
		return
	}
	t.held = nil
	identity, typing := a.typingInto()
	if !typing || identity != held.identity {
		return
	}
	t.setNotice(identity, nil)
	// One write: a full queue takes all of it or none.
	var data []byte
	t.gather = &data
	for _, event := range held.events {
		a.typeNow(event)
	}
	t.gather = nil
	a.sendTerminalBytes(data)
	if held.over && t.notice == nil {
		t.setNotice(identity, ptr(noticeOverLimit))
	}
}

// leaveTyping gives the keys back to the list, as the person asked.
func (a *boardApp) leaveTyping() {
	m := &a.terminals
	if a.terminal.held != nil {
		a.say("Not sent: the terminal was still connecting.")
	}
	a.terminal.held, m.typing, m.opening, m.lost, a.focus = nil, nil, nil, "", 0
}

// loseTyping takes the keys from a terminal that closed by itself. What the
// person goes on typing is for that terminal, so it runs no shortcut.
func (a *boardApp) loseTyping(why string) {
	m := &a.terminals
	if a.terminal.held != nil {
		why = "Your typing was not sent. " + why
	}
	a.terminal.held, m.typing, m.opening, a.focus = nil, nil, nil, 0
	m.lost = why + " Esc goes back to the list."
	a.say(m.lost)
}

// typingLost: keys still belong to a terminal that closed, and nothing the
// person opened since takes them.
func (a *boardApp) typingLost() bool {
	return a.terminals.lost != "" && !a.isFramed() && a.input == nil && !a.searching && !a.modalOpen()
}

// typingSelected: the selected row is the terminal that has the keys, still
// listed or not.
func (a *boardApp) typingSelected() bool {
	selected, typing := a.workspace.Selected, a.terminals.typing
	return typing != nil && selected != nil && selected.Kind == TargetTerminal && selected.Terminal == *typing
}

// settleTyping looks where the keys belong before one of them acts.
func (a *boardApp) settleTyping() {
	m := &a.terminals
	switch {
	case m.typing != nil && !a.typingSelected():
		// The person went to another row.
		m.typing = nil
	case m.typing != nil && !a.typingSelectedTerminal():
		a.loseTyping("The terminal you typed into is gone.")
	case a.tab != TabAgents && (m.typing != nil || m.opening != nil):
		// The terminal is not on this page.
		a.leaveTyping()
	case m.opening != nil && (a.input != nil || a.searching || a.modalOpen()):
		// Something the person opened since has the keys.
		a.leaveTyping()
	}
}

// typingHere: a terminal has the keys now.
func (a *boardApp) typingHere() bool {
	return a.isFramed() || a.terminals.typing != nil || a.terminals.opening != nil
}

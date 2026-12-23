package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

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

// typeInTerminal is a key or paste for the open terminal, kept while the
// framed one connects.
func (a *boardApp) typeInTerminal(event tui.Event) {
	t := &a.terminal
	identity, _ := t.framedIdentity()
	if !a.frameConnecting() {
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

// frameConnecting: the framed member's terminal has no screen of this
// connection yet, and nothing says that its program cannot take input.
func (a *boardApp) frameConnecting() bool {
	identity, framed := a.terminal.framedIdentity()
	if !framed {
		return false
	}
	if term, _ := a.terminal.memberTerm(identity); term.paused || term.ended != nil {
		return false
	}
	open := a.terminal.open
	return open == nil || open.identity != identity || open.view.condition.kind == conditionConnecting
}

// settleHeld sends the kept input when the terminal takes it, and says so
// when it never will.
func (a *boardApp) settleHeld() {
	t := &a.terminal
	held := t.held
	if held == nil || a.frameConnecting() {
		return
	}
	t.held = nil
	identity, framed := t.framedIdentity()
	if !framed || identity != held.identity {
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

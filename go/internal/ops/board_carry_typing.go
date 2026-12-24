package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// carriedTyping is the terminal that had the keys when a reload began, and
// what the person typed for it until it is open again.
type carriedTyping struct {
	// framed: the terminal filled the board; else it is in the right panel.
	framed   bool
	terminal string
	events   []tui.Event
	size     int
	over     bool
	since    time.Time
}

// carriedTypingWait bounds the wait for the terminal in the new board's lists.
const carriedTypingWait = 20 * time.Second

// typingCarried is the terminal with the keys as a reload carries it; false
// while it has something that only this process knows.
func (a *boardApp) typingCarried() (*carriedTyping, bool) {
	t, m := &a.terminal, &a.terminals
	if !a.typingHere() {
		return nil, m.lost == ""
	}
	if a.reload.older || m.opening != nil || a.typingConnects() || t.held != nil || t.menu != nil || t.selection != nil || t.pressed {
		return nil, false
	}
	identity, _ := a.typingInto()
	view := a.terminal.view(identity)
	if view == nil || view.condition.kind != conditionLive || view.screen == nil || view.screen.Scrolled != 0 {
		return nil, false
	}
	return &carriedTyping{framed: a.isFramed(), terminal: identity}, true
}

// keepCarried keeps input for the carried terminal until it is open.
func (a *boardApp) keepCarried(event tui.Event) bool {
	c := a.pendingTyping
	if c == nil || event.Kind != tui.EventKey && event.Kind != tui.EventPaste && event.Kind != tui.EventMouse {
		return false
	}
	size := heldKeySize + len(event.Paste)
	if c.over = c.over || c.size+size > heldInputLimit; !c.over && event.Kind != tui.EventMouse {
		c.events, c.size = append(c.events, event), c.size+size
	}
	return true
}

// restoreTyping gives the keys back to the carried terminal, with what was
// typed meanwhile, once the lists of this board have it.
func (b *BoardSession) restoreTyping(now time.Time) {
	a := b.app
	c := a.pendingTyping
	if c == nil {
		return
	}
	late := now.Sub(c.since) >= carriedTypingWait
	if a.view == nil || a.loading || a.pendingResume != nil {
		if late {
			a.dropCarried()
		}
		return
	}
	member, row := a.terminals.find(c.terminal)
	switch isMember := canonicalIdentity(c.terminal); {
	case c.framed && isMember && a.snapshot().Roster.Members[c.terminal] != nil:
		a.openMemberFrame(c.terminal)
	case c.framed && row != nil:
		a.terminal.openFrame(row.id)
	case !c.framed && row != nil && a.selectTerminalOf(member, row.id):
		a.terminals.typing, a.focus = &row.id, 1
	case !(c.framed && isMember) && !late:
		return
	default:
		a.dropCarried()
		return
	}
	a.pendingTyping = nil
	for _, event := range c.events {
		b.Input(event)
	}
	if c.over {
		a.terminal.setNotice(c.terminal, ptr(noticeOverLimit))
	}
}

// dropCarried says that the carried terminal did not come back.
func (a *boardApp) dropCarried() {
	why := "The terminal that was open did not come back."
	if len(a.pendingTyping.events) != 0 {
		why = "Your typing was not sent. " + why
	}
	a.pendingTyping = nil
	a.loseTyping(why)
}

// selectTerminalOf selects a member's terminal row: under the selected
// member when it is that one, else under its first row.
func (a *boardApp) selectTerminalOf(identity, terminal string) bool {
	var member *OpsTarget
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetMember && selected.Identity == identity {
		member = selected
	} else {
		for _, row := range a.rows() {
			if row.Target.Kind == TargetMember && row.Target.Identity == identity {
				member = &row.Target
				break
			}
		}
	}
	if member == nil {
		return false
	}
	target, _ := terminalTarget(*member, terminal)
	delete(a.workspace.FoldedMembers, *member)
	a.workspace.Selected = &target
	return true
}

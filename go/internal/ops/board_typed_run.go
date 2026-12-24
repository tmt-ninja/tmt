package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// typedRun is a run of typing that began on the agent list, or in an agent's
// form that then closed: keys with less than typingGap between them. Its first
// key on the list may be a shortcut; what follows is text that a person types,
// and runs nothing (#8932, #9009).
type typedRun struct {
	at   time.Time
	last tui.KeyCode
	// acted: last ran its shortcut, so the same key again repeats it.
	acted bool
	// closed: the run began in an agent's form that closed; what to say to it.
	closed string
}

// typedKey is one key of the person. It keeps a run of typing from the list's
// shortcuts and from a dialog that the run's first key opened.
func (a *boardApp) typedKey(key tui.KeyEvent) {
	if key.Kind != tui.KeyRelease && !a.typingHere() && !a.typingLost() {
		if a.typedOn(key) {
			return
		}
	}
	a.key(key)
}

// typedOn answers a key that only continues a run of typing, and notes the run.
func (a *boardApp) typedOn(key tui.KeyEvent) bool {
	run := &a.typed
	letter := key.Code.Kind == tui.KeyChar && !key.Modifiers.Intersects(tui.KeyModControl|tui.KeyModAlt|tui.KeyModSuper)
	enter := key.Code.Kind == tui.KeyEnter && key.Modifiers == tui.KeyModNone
	running := time.Since(run.at) < typingGap
	if !letter && !enter {
		if key.Code.Kind != tui.KeyBackspace {
			*run = typedRun{}
		}
		return false
	}
	list := a.listHasKeys()
	if !running {
		*run = typedRun{}
		if letter && list && !a.movesOnly(key) && !a.answersSelection(key) {
			run.at, run.last, run.acted = time.Now(), key.Code, true
		}
		return false
	}
	if !list && a.emptyFieldOpened() && (letter || !a.standalone.shown) {
		if letter {
			run.at, run.last, run.acted = time.Now(), key.Code, false
		} else if a.searchOpened() {
			*run = typedRun{} // the search is applied: a shortcut may follow
		}
		return false
	}
	// The key that opened Help also closes it.
	repeats := letter && (list || a.help != nil) && run.acted && run.last == key.Code
	if letter {
		run.at, run.last, run.acted = time.Now(), key.Code, repeats
	}
	switch {
	case repeats:
	case run.closed != "":
		a.say(run.closed)
	case list:
		a.sayTyped()
	case enter:
		a.say("Enter right after typing does nothing here. Press it again.")
	}
	return !repeats
}

// typedPaste: a paste goes on with a run of typing whose first key opened a
// dialog, so it is not for that dialog.
func (a *boardApp) typedPaste() bool {
	return !a.typingHere() && !a.typingLost() && !a.listHasKeys() && time.Since(a.typed.at) < typingGap &&
		!a.emptyFieldOpened()
}

// listHasKeys: a letter is a shortcut of the agent list. No dialog, menu, form
// or text field has the keys.
func (a *boardApp) listHasKeys() bool {
	if a.tab != TabAgents || a.flow.open || a.modalOpen() || a.input != nil || a.searching {
		return false
	}
	if a.cron.list != nil || a.cron.draft != nil && a.cron.draft.shown || a.digest.menu != nil || a.digest.held != nil {
		return false
	}
	if _, menu := a.glanceMember(); menu != nil && a.focused() == PaneReplies {
		return false
	}
	return a.kept.picker == nil && !a.keptBrowserActive()
}

// searchOpened: the search has the keys.
func (a *boardApp) searchOpened() bool { return a.searching && !a.modalOpen() }

// emptyFieldOpened is the one rule for what a shortcut opens. An empty text
// field (the search, a new agent's or squad's name, a command to run) keeps
// the letters, because people type into it at once. Enter waits for the pause
// only where it creates or runs something, which is the command; in the others
// it applies the search or goes to the next field. A field that already holds
// a value, as in Edit agent, and every question take nothing.
func (a *boardApp) emptyFieldOpened() bool {
	if c := a.newMember; c != nil && c.shown {
		return c.edit == nil && (c.stage == memberStageTemplate && c.focus == 0 ||
			c.stage == memberStageForm && c.at.kind == "slot" && c.at.slot.typed())
	}
	if f := a.form; f != nil && f.shown {
		return f.kind == kindCreate && f.stage == stageFields
	}
	if r := &a.standalone; r.shown && r.page != nil {
		return r.page.form != nil
	}
	return a.searchOpened()
}

// movesOnly: the key moves the selection, the view or the page. A command may
// follow it at once, so it begins no run. j and k count as such a key also
// where they are unbound or the person gave them a command.
func (a *boardApp) movesOnly(key tui.KeyEvent) bool {
	name, ok := eventName(key)
	action := a.bindings()[name]
	if name == "j" || name == "k" || name == "3" && action == nil { // 3 is Flow, the page beside 1 and 2
		return true
	}
	return ok && action != nil && uiIs(action, "Previous", "Next", "First", "Last", "PageUp", "PageDown", "Agents", "Activity",
		"ScrollUp", "ScrollDown", "ScrollTop", "ScrollBottom", "ScrollPageUp", "ScrollPageDown", "DeckPrevious", "DeckNext",
		"PaneTalk", "PaneMeasure")
}

// answersSelection: the key copies, notes or quotes the text selected in the
// chat, as selectionKey says. It is no shortcut of the list.
func (a *boardApp) answersSelection(key tui.KeyEvent) bool {
	return a.conversation.selection != nil && a.focused() == PaneReplies &&
		(key.Code == tui.CharKey('y') || key.Code == tui.CharKey('n') || key.Code == tui.CharKey('q'))
}

// sayTyped says where typed text goes.
func (a *boardApp) sayTyped() {
	if member := a.selectedMember(); member != nil && a.tab == TabAgents {
		if name, ok := Str(a.selectedRow().Get("name")); ok {
			a.say("Press Enter to write to " + name)
			return
		}
	}
	a.say("Typed text runs no shortcuts here.")
}

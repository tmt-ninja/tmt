package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// A tmux member fills the board like a built-in one, but Core has no stream of
// it: the board runs `tmt attach` on a terminal of its own, which shows the pane
// without a change for the other tmux clients. Closing the frame ends that client and nothing else.

const tmuxHost = "tmux"

// tmuxMember is where the frame finds identity's pane when that is in tmux.
func (a *boardApp) tmuxMember(identity string) (located, bool) {
	row := a.identityRow(identity)
	if row == nil || Path(row, "presence") != "active" || Path(row, "pane", "location", "host") != tmuxHost {
		return located{}, false
	}
	activity := a.activityOf(identity)
	return located{kind: locatedStream, address: streamAddress{focus: identity},
		term: memberTerm{tmux: true, suspended: activity.Phase == PhasePaused, held: activity.HoldsTerminal}}, true
}

// heldRefresh is how often a frame that says "restart it" looks whether the
// restart, which may come from another terminal, has brought the agent back.
const heldRefresh = time.Second

// framesHeldMember: the open frame shows a tmux member that a signal paused.
func (a *boardApp) framesHeldMember() bool {
	term, _ := a.framedTerm()
	return term.tmux && term.suspended && term.held
}

// activityOf is the activity that Core last listed for identity.
func (a *boardApp) activityOf(identity string) ObservedActivity {
	if snapshot := a.snapshot(); snapshot != nil {
		if member := snapshot.Roster.Members[identity]; member != nil {
			return member.Activity
		}
	}
	return ObservedActivity{}
}

// endedMember: the terminal of row's member is gone, and its conversation can go on.
func (a *boardApp) endedMember(row *Object) bool {
	id, _ := Str(row.Get("id"))
	return Path(row, "presence") == "offline" && a.activityOf(id).Phase == PhaseEnded
}

// tmuxState is the header's word for a tmux member. While it is paused its
// shell has the terminal, so the word to type stands where Resume would. After
// a signal from outside no shell has it, and only a restart helps.
func (t memberTerm) tmuxState() (string, bool) {
	if t.tmux && t.suspended && t.held {
		return "■ paused · restart it", true
	}
	if t.tmux && t.suspended {
		return "■ paused · type fg", true
	}
	return "", false
}

// Left is the end of a tmux member's client. When the person detached or the
// session ended, the board is back; a refusal stays in the frame until it closes.
func (l *TerminalLink) Left(refusal string) BoardEvent {
	if refusal != "" {
		return l.event(streamEvent{kind: "denied", lost: sanitize(refusal)})
	}
	return BoardEvent{apply: func(a *boardApp) {
		if open := a.terminal.open; open != nil && open.epoch == l.epoch && a.isFramed() {
			a.closeMemberFrame()
		}
	}}
}

// Asks is the question of `tmt attach` in a split window.
func (l *TerminalLink) Asks() BoardEvent { return l.event(streamEvent{kind: "asks"}) }

// activateFramed is the person's yes: the member's pane becomes the active one.
func (a *boardApp) activateFramed() {
	open := a.terminal.open
	if open == nil || open.view.condition.kind != conditionAsks {
		return
	}
	if open.stream.InputAt(open.attempt, []byte(ptyprotocol.ActivateYes)) {
		a.terminal.setNotice(open.identity, nil)
		open.view.condition = condition{kind: conditionConnecting, attempt: 1}
	}
}

func (a *boardApp) activateWords(name string) (question, elsewhere string) {
	return name + " is not the active pane of its tmux window. To show it here, that pane becomes the active one for everybody who looks at this window.",
		"or in a terminal: " + flavor.Binary + " focus -- " + ShellWord(name)
}

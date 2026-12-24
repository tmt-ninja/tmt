package ops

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
	return located{kind: locatedStream, address: streamAddress{focus: identity},
		term: memberTerm{tmux: true, suspended: a.phaseOf(identity) == PhasePaused}}, true
}

// phaseOf is the activity that Core last listed for identity.
func (a *boardApp) phaseOf(identity string) Phase {
	if snapshot := a.snapshot(); snapshot != nil {
		if member := snapshot.Roster.Members[identity]; member != nil {
			return member.Activity.Phase
		}
	}
	return PhaseUnknown
}

// endedMember: the terminal of row's member is gone, and its conversation can go on.
func (a *boardApp) endedMember(row *Object) bool {
	id, _ := Str(row.Get("id"))
	return Path(row, "presence") == "offline" && a.phaseOf(id) == PhaseEnded
}

// tmuxState is the header's word for a tmux member. While it is paused its
// shell has the terminal, so the word to type stands where Resume would.
func (t memberTerm) tmuxState() (string, bool) {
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

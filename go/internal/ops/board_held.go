package ops

import (
	"maps"
	"slices"
)

// boardHeld is what the person has in this board that a new process would
// not have.
type boardHeld struct {
	// terminal: a member's terminal has the keys, full screen or in its panel.
	terminal bool
	// open: a dialog, menu, editor or lifted row has the keys.
	open bool
	// unsent names each text that was kept without being sent or saved, and
	// each command that would end with this process.
	unsent []string
}

// held is the one answer to "does the person have something open or
// unsaved". A surface that takes keys, or keeps text after Esc, reports here;
// a reload and a session handoff both ask.
func (a *boardApp) held() boardHeld {
	return boardHeld{
		terminal: a.isFramed() || a.typingSelectedTerminal(),
		open: a.modalOpen() || a.input != nil || a.searching || a.glance.editing && a.glance.typed() ||
			a.moving != nil || a.saved.moving != nil || a.kept.picker != nil,
		unsent: a.unsent(),
	}
}

func (a *boardApp) unsent() []string {
	var unsent []string
	keep := func(kept bool, name string) {
		if kept {
			unsent = append(unsent, name)
		}
	}
	for _, key := range slices.SortedFunc(maps.Keys(a.composer.drafts), draftKey.compare) {
		name := "an agent"
		if snapshot := a.snapshot(); snapshot != nil && snapshot.Roster.Members[key.recipient] != nil {
			name = singleLine(snapshot.Roster.Members[key.recipient].Name)
		}
		keep(true, "a message to "+name)
	}
	for _, draft := range a.notes.drafts {
		keep(!draft.untouched() && !draft.sent(), "a checklist item")
	}
	keep(a.roomChecklist != nil && a.roomChecklist.draft != nil, "a squad checklist item")
	keep(a.providerAnswer.draft.answered(), "an answer to an agent's question")
	keep(!a.glance.text.IsEmpty() && a.glance.typed(), "a typed answer to an agent's form")
	keep(a.form != nil, "a squad or agent form")
	keep(a.newMember != nil, "a new agent form")
	for range a.keptMembers {
		keep(true, "another agent form")
	}
	keep(a.idleEditor != nil, "an idle alert")
	keep(a.cron.draft != nil, "a timer")
	keep(a.orch.form != nil, "a rule")
	keep(a.terminalKeysDraft != nil, "a terminal key")
	keep(a.recovery != nil && a.recovery.reopened, "a snapshot name")
	keep(a.recovery != nil && a.recovery.unknown != nil, "a workspace restore to check")
	keep(a.standalone.running(), "a running command")
	keep(a.standalone.finished() && !a.standalone.resultDelivered, "a command result")
	return unsent
}

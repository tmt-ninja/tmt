package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"strconv"
	"strings"
)

// Delete a squad from its row (board/workspace/delete_squad.rs): the shared
// Delete dialog freezes the room and its agents, the membership service
// moves each to Common pool, and only an emptied room retires. The lead
// preview and the deletion join with the input port's action lane.

// frozenSquad is what the person reviewed: the room and its agents.
type frozenSquad struct {
	room    roomTarget
	members [][2]string // identity, shown name, in list order
	lead    bool
	// publication is whose rights end with a squad that has a lead.
	publication    *LeadsPreview
	publicationErr *SquadError
	read           bool
}

func (f *frozenSquad) review() []string {
	if len(f.members) == 0 {
		return []string{f.room.name + " has no agents. Its room history is kept."}
	}
	names := make([]string, len(f.members))
	for i, member := range f.members {
		names[i] = member[1]
	}
	moves := strconv.Itoa(len(names)) + " agents move to Common pool and keep running"
	if len(names) == 1 {
		moves = "1 agent moves to Common pool and keeps running"
	}
	return []string{moves + ": " + strings.Join(names, ", ") + ".", "Room history is kept."}
}

func (f *frozenSquad) name(id string) string {
	for _, member := range f.members {
		if member[0] == id {
			return member[1]
		}
	}
	return id
}

func deletionReason(message string) string {
	return strings.TrimRight(strings.TrimSpace(message), ".")
}

func andList(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// notice is the bottom-line result: who moved, who did not, and whether the
// squad still exists; failed marks it.
func (f *frozenSquad) notice(document any, err *SquadError) (string, bool) {
	squad := f.room.name
	if err != nil {
		return "Could not delete " + squad + ": " + deletionReason(err.Message) + ". Nothing moved.", true
	}
	var moved []string
	items, _ := Arr(Path(document, "moved"))
	for _, item := range items {
		if id, ok := Str(Path(item, "id")); ok {
			moved = append(moved, f.name(id))
		}
	}
	failed := Path(document, "failed")
	if failed == nil && Path(document, "closed") == true {
		switch len(moved) {
		case 0:
			return "✓ Deleted squad " + squad + ".", false
		case 1:
			return "✓ Deleted squad " + squad + ". " + moved[0] + " is in Common pool.", false
		}
		return "✓ Deleted squad " + squad + ". " + andList(moved) + " are in Common pool.", false
	}
	// The bottom line cuts a long text, so the paused jobs come first.
	paused := "Its jobs may be paused now."
	if jobs := Path(document, "jobs"); jobs != nil {
		paused = strings.TrimSpace(jobsText("Paused now: ", jobs))
	}
	if paused == "" {
		return f.stopped(moved, failed), true
	}
	return paused + " " + f.stopped(moved, failed) + " Delete again to finish, or add the agents again and resume the jobs.", true
}

// stopped is the step at which a delete ended early.
func (f *frozenSquad) stopped(moved []string, failed any) string {
	squad := f.room.name
	unknown := Path(failed, "status") == "Unknown"
	reason := "not confirmed"
	if message, ok := Str(Path(failed, "error", "message")); ok {
		reason = message
	}
	reason = deletionReason(reason)
	if stage := Path(failed, "stage"); stage == "room" || stage == "jobs" {
		closing := "closing the room failed"
		if stage == "jobs" {
			closing = "pausing its jobs failed"
		}
		if unknown {
			closing = strings.TrimSuffix(closing, "failed") + "was not confirmed"
		}
		if len(moved) == 0 {
			return "Could not delete " + squad + ": " + reason + ". Nothing moved."
		}
		return "Moved " + andList(moved) + " to Common pool; " + closing + ": " + reason + ". " + squad + " still exists."
	}
	id, _ := Str(Path(failed, "id"))
	member := f.name(id)
	state := "failed"
	if unknown {
		state = "not confirmed"
	}
	if len(moved) == 0 {
		return "Could not delete " + squad + ": " + member + " " + state + " (" + reason + "). Nothing moved."
	}
	return "Moved " + andList(moved) + " to Common pool; " + member + " " + state + ". " + squad + " still exists."
}

// deleteSquadBegin is `x` on a squad row.
func (a *boardApp) deleteSquadBegin() {
	if a.form != nil && a.form.stage == stagePending {
		a.say("An operation is still pending; wait for its result.")
		return
	}
	selected := a.workspace.Selected
	if selected == nil || selected.Kind != TargetSquad {
		a.say("Select a squad first.")
		return
	}
	snapshot, target := a.snapshot(), a.workspaceRoom(selected.Room)
	squad := a.rosterSquad(selected.Room)
	if target == nil || squad == nil {
		a.readDeleteSquad(*selected)
		return
	}
	// The sorted list omits missing identities. Check every link first.
	for _, id := range squad.Members {
		if found := snapshot.Roster.Members[id]; found == nil || found.ID != id {
			a.readDeleteSquad(*selected)
			return
		}
	}
	var members [][2]string
	for _, id := range placementMembers(&snapshot.Roster, &selected.Room) {
		found := snapshot.Roster.Members[id]
		members = append(members, [2]string{found.ID, found.Name})
	}
	a.reviewDeleteSquad(target, members, squad.Lead != nil)
}

func (a *boardApp) readDeleteSquad(selected OpsTarget) {
	viewer, prior := a.viewer(), a.form
	requested := roomTarget{id: selected.Room, name: selected.Room}
	if held := a.rosterSquad(selected.Room); held != nil {
		requested.name = held.Name
	}
	a.submit("Checking squad membership…", func(core *Core) func(*boardApp) {
		squad, err := requested.current(core)
		var target roomTarget
		var members []*Member
		if err == nil {
			var room any
			members, room, err = squad.RosterSnapshot(core, false)
			if err == nil {
				target, err = deletionTarget(squad, room)
			}
		}
		return func(a *boardApp) {
			if a.form != prior || !a.stripEnabled() || a.snapshot() == nil || a.tab != TabAgents || a.workspace.Selected == nil || *a.workspace.Selected != selected || !sameViewer(viewer, a.viewer()) {
				return
			}
			if err != nil {
				a.say("Nothing deleted. TMT could not read the squad. " + singleLine(err.Message))
				return
			}
			rows := make([][2]string, 0, len(members))
			for _, member := range members {
				rows = append(rows, [2]string{member.ID, member.Name})
			}
			a.reviewDeleteSquad(&target, rows, len(leadsOf(members)) != 0)
		}
	})
}

func (a *boardApp) reviewDeleteSquad(target *roomTarget, members [][2]string, lead bool) {
	a.form = &workspaceDraft{kind: kindDeleteSquad, stage: stageReview, room: target, identities: a.snapshot().Roster.Members,
		shown: true, losesLead: lead, review: reviewStart(kindDeleteSquad, false),
		close: &closeDialog{viewer: a.viewer(), squad: &frozenSquad{room: *target, members: members, lead: lead}}}
	if lead {
		room := *target
		a.submit("Checking who else this changes…", func(core *Core) func(a *boardApp) {
			preview, err := previewAfterDelete(core, room)
			return func(a *boardApp) { a.finishedDeleteSquadLeadPreview(room, preview, err) }
		})
	}
}

// finishedDeleteSquadLeadPreview takes the leads preview for the reviewed squad.
func (a *boardApp) finishedDeleteSquadLeadPreview(room roomTarget, preview *LeadsPreview, err *SquadError) {
	draft := a.form
	if draft == nil || draft.kind != kindDeleteSquad || draft.stage != stageReview || draft.close == nil {
		return
	}
	squad := draft.close.squad
	if squad == nil || squad.room != room || !squad.lead {
		return
	}
	cancel := 0
	if err == nil {
		cancel = 1
	}
	squad.read, squad.publication, squad.publicationErr = true, preview, err
	draft.review.Focus = tui.Focus{Kind: tui.FocusButtons, Index: cancel}
	draft.invalidate()
}

// finishedDeleteSquad closes the review and says what happened.
func (a *boardApp) finishedDeleteSquad(document any, err *SquadError) {
	draft := a.form
	if draft == nil || draft.kind != kindDeleteSquad || draft.stage != stagePending {
		return
	}
	frozen := draft.close.squad
	message, failed := frozen.notice(document, err)
	if err == nil && Path(document, "closed") == true {
		pool := poolTarget()
		a.workspace.Selected, a.workspace.PoolExpanded = &pool, true
	} else if err == nil && Path(document, "coreLeads", "status") == "applied" {
		message += " It has no lead now."
	}
	a.form = nil
	a.say(message)
	a.notice.failed = failed
}

package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// squad delete (membership/workspace.rs): move every member to Common pool,
// then retire the emptied room, after its lead steps down.

type roomTarget struct {
	id, name string
	revision uint64
}

func roomChanged(message string) *SquadError { return newError("ROOM_REVISION_CONFLICT", message) }

func deletionTarget(squad *Squad, room any) (roomTarget, *SquadError) {
	changed := roomChanged("The squad changed. Review it again before deleting.")
	revision, ok := U64(Path(room, "revision"))
	if !ok || revision == 0 {
		return roomTarget{}, changed
	}
	id, _ := Str(Path(room, "id"))
	name, _ := Str(Path(room, "name"))
	retired, isBool := Path(room, "retired").(bool)
	if id != squad.RoomID || name != roomName(squad.Name) || !isBool || retired {
		return roomTarget{}, changed
	}
	return roomTarget{squad.RoomID, squad.Name, revision}, nil
}

// planDelete is the lead change a deletion needs; nil for a squad without one.
func planDelete(core *Core, squad *Squad) (*leadPlan, *SquadError) {
	members, _, err := squad.RosterSnapshot(core, false)
	if err != nil || len(leadsOf(members)) == 0 {
		return nil, err
	}
	return planLeads(core, squad, nil, "delete "+squad.Name+", because it has a lead",
		ShellLine([]string{"tmt", "ops", "squad", "delete", squad.Name, "--yes"}))
}

// DeleteSquad prints the plan, asks, takes the lead's rights and deletes.
func DeleteSquad(core *Core, name string, room *string, print bool, consent Consent, prompt asker) (Outcome, *SquadError) {
	var squad *Squad
	var err *SquadError
	if room != nil {
		squad, err = squadByRoom(core, name, *room)
	} else {
		squad, err = ResolveSquad(core, &name)
	}
	if err != nil {
		return Outcome{}, err
	}
	members, shown, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return Outcome{}, err
	}
	target, err := deletionTarget(squad, shown)
	if err != nil {
		return Outcome{}, err
	}
	lead := false
	rows := []any{}
	ids := make([]string, 0, len(members))
	for _, member := range members {
		lead = lead || member.IsLead()
		rows = append(rows, Obj("id", member.ID, "name", member.Name))
		ids = append(ids, member.ID)
	}
	jobs, err := squadJobs(core, target.id)
	if err != nil {
		return Outcome{}, err
	}
	jobRows := []any{}
	for _, job := range jobs {
		jobRows = append(jobRows, Obj("id", job.display, "jobId", job.id, "owner", job.ownerValue(), "paused", job.paused))
	}
	plan := Obj("squad", name, "roomId", target.id, "revision", Num(target.revision), "lead", lead, "members", rows, "jobs", jobRows)
	if print {
		return done(plan), nil
	}
	question := strings.TrimRight(deleteText(plan), " \t\n")
	var stepDown *leadPlan
	if lead {
		if stepDown, err = planDelete(core, squad); err != nil {
			return Outcome{}, err
		}
		if stepDown != nil {
			question += "\n" + stepDown.preview.Text()
		}
	}
	if err := prompt.ask(consent, question, "Delete this squad?"); err != nil {
		return Outcome{}, err
	}
	outcome, err := deleteRoom(core, target, ids, stepDown)
	if err != nil {
		return Outcome{}, err
	}
	outcome.Document.Set("plan", plan)
	return outcome, nil
}

// rosterChange says who joined or left since the review; empty when nobody did.
func rosterChange(core *Core, roster []*Member, reviewed []string) string {
	var joined, left, changes []string
	current := make([]string, 0, len(roster))
	for _, member := range roster {
		current = append(current, member.ID)
		if !slices.Contains(reviewed, member.ID) {
			joined = append(joined, member.Name)
		}
	}
	for _, id := range reviewed {
		if slices.Contains(current, id) {
			continue
		}
		name := "A deleted agent"
		if known, _, err := coreIdentity(core, id); err == nil {
			name = known.name
		}
		left = append(left, name)
	}
	if len(joined) > 0 {
		changes = append(changes, andList(joined)+" joined")
	}
	if len(left) > 0 {
		changes = append(changes, andList(left)+" left")
	}
	return strings.Join(changes, " and ")
}

func deleteRoom(core *Core, room roomTarget, members []string, stepDown *leadPlan) (Outcome, *SquadError) {
	squad := &Squad{Name: room.name, RoomID: room.id}
	roster, shown, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return Outcome{}, err
	}
	if _, err := deletionTarget(squad, shown); err != nil {
		return Outcome{}, err
	}
	if changed := rosterChange(core, roster, members); changed != "" {
		return Outcome{}, roomChanged(changed + " in the meantime. Review the squad again, then delete it.")
	}
	moved := []any{}
	document := Obj("squad", squad.Name, "moved", moved, "failed", nil, "closed", false)
	if stepDown != nil {
		applied, _, err := stepDown.apply(core)
		if err != nil {
			return Outcome{}, err
		}
		document.Set("coreLeads", applied)
	}
	for _, id := range members {
		removed, err := RemoveMember(core, squad, id)
		if err != nil {
			outcome := removalFailed(document.Set("jobs", pausedJobs(core, squad)), "membership", err)
			outcome.Document.Get("failed").(*Object).Set("id", id)
			return outcome, nil
		}
		if !removed.Complete {
			failed := removed.Document.Get("failed").(*Object)
			failed.Set("id", id)
			document.Set("failed", failed).Set("jobs", pausedJobs(core, squad))
			return Outcome{document, false}, nil
		}
		moved = append(moved, removed.Document.Get("removed"))
		document.Set("moved", moved)
	}
	jobs, err := pauseSquadJobs(core, squad)
	if err != nil {
		return removalFailed(document.Set("jobs", pausedJobs(core, squad)), "jobs", err), nil
	}
	document.Set("jobs", jobs)
	retire := func() *SquadError {
		roster, shown, err := squad.RosterSnapshot(core, false)
		if err != nil {
			return err
		}
		target, err := deletionTarget(squad, shown)
		if err != nil {
			return err
		}
		if len(roster) > 0 {
			return roomChanged("The squad has new members. Review it again before deleting.")
		}
		result, err := core.APIWrite("rooms.retire", Obj("roomId", target.id, "expectedRevision", Num(target.revision)), "")
		if err != nil {
			return err
		}
		if id, _ := Str(Path(result, "id")); id != target.id || Path(result, "retired") != true {
			return unavailable("Core did not confirm the room retirement.")
		}
		return nil
	}
	if err := retire(); err != nil {
		return removalFailed(document, "room", err), nil
	}
	document.Set("closed", true)
	return done(document), nil
}

// stoppedDelete says what a delete that did not finish has already changed: its
// jobs are paused, and nothing resumes them by itself.
func stoppedDelete(squad string, moved, jobs any) string {
	finish := "To finish the delete, run it again: " + ShellLine([]string{"tmt", "ops", "squad", "delete", squad}) + "\n"
	if jobs == nil {
		return "Its jobs may be paused now. See them: tmt orch job ls\n" + finish
	}
	paused := jobsText("These jobs are paused now: ", jobs)
	if paused == "" {
		return ""
	}
	keep := "To keep the squad, "
	if rows, _ := Arr(moved); len(rows) > 0 {
		add := []string{"tmt", "ops", "squad", "add"}
		for _, row := range rows {
			if name, ok := Str(Path(row, "name")); ok {
				add = append(add, name)
			}
		}
		keep += "add its agents again: " + ShellLine(append(add, "--squad", squad)) + "\nThen "
	}
	first, _ := Arr(jobs)
	id, _ := Str(Path(first[0], "id"))
	return paused + finish + keep + "resume each job: tmt orch job resume " + ShellWord(id) + "\n"
}

func deleteText(document any) string {
	squad, _ := Str(Path(document, "squad"))
	names := func(rows any) string {
		items, _ := Arr(rows)
		var out []string
		for _, row := range items {
			if name, ok := Str(Path(row, "name")); ok {
				out = append(out, clistyle.Escape(name))
			}
		}
		return strings.Join(out, ", ")
	}
	object, _ := document.(*Object)
	if object.Has("members") {
		text := "Delete squad " + squad + ". Its history is kept.\n"
		if members := names(object.Get("members")); members != "" {
			text = "Delete squad " + squad + ". Move " + members + " to Common pool and keep them running. Room history is kept.\n"
		}
		return text + jobsText("These jobs lose their owner and are paused: ", object.Get("jobs"))
	}
	var b strings.Builder
	if moved := names(object.Get("moved")); moved != "" {
		b.WriteString("Moved " + moved + " to Common pool.\n")
	}
	if object.Get("closed") == true {
		b.WriteString("Deleted squad " + squad + ". Room history is kept.\n")
		b.WriteString(jobsText("Its jobs are paused and have no owner: ", object.Get("jobs")))
	} else if message, ok := Str(Path(object, "failed", "error", "message")); ok {
		b.WriteString("Deletion of " + squad + " was not confirmed. " + clistyle.Escape(message) + "\n")
		b.WriteString(stoppedDelete(squad, object.Get("moved"), object.Get("jobs")))
	}
	if message, ok := Str(Path(object, "coreLeads", "message")); ok {
		b.WriteString(message + "\n")
	}
	return b.String()
}

// jobsText lists a squad's jobs with the agent that owns each.
func jobsText(lead string, rows any) string {
	items, _ := Arr(rows)
	var names []string
	for _, row := range items {
		name, _ := Str(Path(row, "id"))
		if owner, ok := Str(Path(row, "owner")); ok {
			name += " (" + clistyle.Escape(owner) + ")"
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	return lead + strings.Join(names, ", ") + ".\n"
}

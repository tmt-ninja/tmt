package ops

import (
	"sort"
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
func DeleteSquad(core *Core, name string, print bool, consent Consent, prompt asker) (Outcome, *SquadError) {
	squad, err := ResolveSquad(core, &name)
	if err != nil {
		return Outcome{}, err
	}
	members, room, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return Outcome{}, err
	}
	target, err := deletionTarget(squad, room)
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
	plan := Obj("squad", name, "roomId", target.id, "revision", Num(target.revision), "lead", lead, "members", rows)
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

func deleteRoom(core *Core, room roomTarget, members []string, stepDown *leadPlan) (Outcome, *SquadError) {
	squad := &Squad{Name: room.name, RoomID: room.id}
	roster, shown, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return Outcome{}, err
	}
	if current, err := deletionTarget(squad, shown); err != nil {
		return Outcome{}, err
	} else if current != room {
		return Outcome{}, roomChanged("The squad changed. Review it again before deleting.")
	}
	current := make([]string, 0, len(roster))
	for _, member := range roster {
		current = append(current, member.ID)
	}
	frozen := append([]string(nil), members...)
	sort.Strings(current)
	sort.Strings(frozen)
	if strings.Join(current, "\x00") != strings.Join(frozen, "\x00") || len(current) != len(frozen) {
		return Outcome{}, roomChanged("The squad's agents changed; close and refresh before deleting.")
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
			outcome := removalFailed(document, "membership", err)
			outcome.Document.Get("failed").(*Object).Set("id", id)
			return outcome, nil
		}
		if !removed.Complete {
			failed := removed.Document.Get("failed").(*Object)
			failed.Set("id", id)
			document.Set("failed", failed)
			return Outcome{document, false}, nil
		}
		moved = append(moved, removed.Document.Get("removed"))
		document.Set("moved", moved)
	}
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
		if members := names(object.Get("members")); members != "" {
			return "Delete squad " + squad + ". Move " + members + " to Common pool and keep them running. Room history is kept.\n"
		}
		return "Delete squad " + squad + ". Its history is kept.\n"
	}
	var b strings.Builder
	if moved := names(object.Get("moved")); moved != "" {
		b.WriteString("Moved " + moved + " to Common pool.\n")
	}
	if object.Get("closed") == true {
		b.WriteString("Deleted squad " + squad + ". Room history is kept.\n")
	} else if message, ok := Str(Path(object, "failed", "error", "message")); ok {
		b.WriteString("Deletion of " + squad + " was not confirmed. " + clistyle.Escape(message) + "\n")
	}
	if message, ok := Str(Path(object, "coreLeads", "message")); ok {
		b.WriteString(message + "\n")
	}
	return b.String()
}

package ops

import (
	"slices"
	"strings"
)

// Confirmed workspace operations (membership/workspace.rs apply and
// membership/assign.rs): the board's reviewed membership writes through the
// same Core ports and membership service as the CLI. Frozen room and
// identity IDs are authority; a display name never picks another target.

// admit is the reviewed squad for a write that goes by its name. Others who
// joined or left do not concern it.
func (r roomTarget) admit(core *Core) (*Squad, *SquadError) {
	shown, err := core.JSON("room", "show", r.id)
	if err != nil {
		return nil, err
	}
	room := Path(shown, "room")
	if Path(room, "id") != r.id || Path(room, "name") != roomName(r.name) || Path(room, "retired") != false {
		return nil, roomChanged("Squad " + r.name + " was renamed or deleted in the meantime. Nothing was changed.")
	}
	return &Squad{Name: r.name, RoomID: r.id}, nil
}

// current is the reviewed squad as it is now. Others who joined, left or
// renamed it do not concern one member's link.
func (r roomTarget) current(core *Core) (*Squad, *SquadError) {
	shown, err := core.JSON("room", "show", r.id)
	if err != nil {
		return nil, err
	}
	named, _ := Str(Path(shown, "room", "name"))
	name, squad := strings.CutPrefix(named, roomName(""))
	if !squad || Path(shown, "room", "id") != r.id || Path(shown, "room", "retired") != false {
		return nil, roomChanged("Squad " + r.name + " was deleted. Nothing was changed.")
	}
	return &Squad{Name: name, RoomID: r.id}, nil
}

func workspaceFailed(document *Object, stage string, err *SquadError) Outcome {
	document.Set("failed", Obj("stage", stage, "status", "Unknown or partially applied", "error", errorObject(err)))
	return Outcome{document, false}
}

// currentRoom is assign.rs current_room.
func currentRoom(core *Core, squad *Squad) *SquadError {
	shown, err := core.JSON("room", "show", squad.RoomID)
	if err != nil {
		return err
	}
	if Path(shown, "room", "id") != squad.RoomID || Path(shown, "room", "name") != roomName(squad.Name) || Path(shown, "room", "retired") != false {
		return roomChanged("The displayed squad changed; refresh before assigning a member.")
	}
	return nil
}

// assignMember adds a member to destination, or moves it there from source:
// its timers in source pause durably before the leave can commit.
func assignMember(core *Core, source, destination *Squad, name string, move bool, layout Layout) (Outcome, *SquadError) {
	if err := currentRoom(core, destination); err != nil {
		return Outcome{}, err
	}
	member, _, err := coreIdentity(core, name)
	if err != nil {
		return Outcome{}, err
	}
	if !move || source != nil && source.RoomID == destination.RoomID {
		return joinWorkspace(core, destination, member.id, layout, move)
	}
	if source == nil {
		return Outcome{}, newError("SQUAD_NOT_MEMBER", "Not moved: this agent is in no squad. Add it to one instead.")
	}
	if err := currentRoom(core, source); err != nil {
		return Outcome{}, err
	}
	roster, _, err := source.RosterSnapshot(core, false)
	if err != nil {
		return Outcome{}, err
	}
	present := false
	for _, candidate := range roster {
		present = present || candidate.ID == member.id
	}
	if !present {
		return Outcome{}, newError("SQUAD_NOT_MEMBER", "Not moved: the agent left the squad in the meantime. Look again.")
	}
	stepDown, err := planStepDown(core, source, member, "take "+member.name+", the lead, out of "+source.Name,
		leadCommand(source.Name, nil))
	if err != nil {
		return Outcome{}, err
	}
	var added Outcome
	var addErr *SquadError
	left := false
	paused, _, leaveErr, err := withDeparturePause(core, source.RoomID, member.id, func() (any, *SquadError) {
		added, addErr = AddMembers(core, destination, layout, []string{member.id})
		// A failed or unknown join never authorizes leaving the source squad.
		if addErr != nil || !added.Complete {
			return nil, nil
		}
		left = true
		if stepDown != nil {
			if _, _, err := stepDown.apply(core); err != nil {
				return nil, err
			}
		}
		return core.JSON("room", "leave", source.RoomID, "--identity", member.id)
	})
	if err != nil {
		return Outcome{}, err
	}
	document := Obj("source", source.Name, "destination", destination.Name, "member", Obj("id", member.id, "name", member.name),
		"pausedTimers", paused, "sourceRemoval", nil)
	if addErr != nil {
		return removalFailed(document, "destination membership", addErr), nil
	}
	document.Set("destinationResult", added.Document)
	if !added.Complete || !left {
		return Outcome{document, false}, nil
	}
	removed := finishRemove(core, source, member, paused, leaveErr)
	document.Set("sourceRemoval", removed.Document)
	return Outcome{document, removed.Complete}, nil
}

// A same-room move can confirm an existing link, never recreate a lost one.
func joinWorkspace(core *Core, squad *Squad, id string, layout Layout, sameRoomMove bool) (Outcome, *SquadError) {
	roster, _, err := squad.RosterSnapshot(core, false)
	if err != nil {
		return Outcome{}, err
	}
	for _, joined := range roster {
		if joined.ID == id {
			return Outcome{Obj("alreadyMember", joined.Name, "squad", squad.Name), true}, nil
		}
	}
	if sameRoomMove {
		return Outcome{}, newError("SQUAD_NOT_MEMBER", "Not moved: the agent left the squad in the meantime. Look again.")
	}
	return AddMembers(core, squad, layout, []string{id})
}

// applyWorkspace is membership/workspace.rs apply for a reviewed operation.
func applyWorkspace(core *Core, config *Config, op *workspaceOperation, publication *LeadsPreview) (Outcome, *SquadError) {
	member := ""
	if op.member != nil {
		member = *op.member
	}
	admitted := func() (*Squad, *SquadError) { return op.room.admit(core) }
	switch op.kind {
	case "create":
		return createSquad(core, config, op.name, op.member, op.members, publication)
	case "add":
		squad, err := op.room.current(core)
		if err != nil {
			return Outcome{}, err
		}
		layout, err := config.Layout(squad.Name)
		if err != nil {
			return Outcome{}, err
		}
		return joinWorkspace(core, squad, member, layout, false)
	case "lead":
		squad, err := op.room.current(core)
		if err != nil {
			return Outcome{}, err
		}
		return setReviewedLead(core, squad, op.member, publication)
	case "remove":
		squad, err := op.room.current(core)
		if err != nil {
			return Outcome{}, err
		}
		roster, _, err := squad.RosterSnapshot(core, false)
		if err != nil {
			return Outcome{}, err
		}
		if !slices.ContainsFunc(roster, func(joined *Member) bool { return joined.ID == member }) {
			return Outcome{}, newError("SQUAD_NOT_MEMBER", "This agent is no longer in "+squad.Name+". Nothing was changed.")
		}
		return RemoveMember(core, squad, member)
	case "assign":
		var source *Squad
		if op.source != nil {
			var err *SquadError
			if source, err = op.source.current(core); err != nil {
				return Outcome{}, err
			}
		}
		destination, err := op.room.current(core)
		if err != nil {
			return Outcome{}, err
		}
		layout, err := config.Layout(destination.Name)
		if err != nil {
			return Outcome{}, err
		}
		return assignMember(core, source, destination, member, op.moveMember, layout)
	case "delete-squad":
		squad, err := admitted()
		if err != nil {
			return Outcome{}, err
		}
		plan, err := planDelete(core, squad)
		if err != nil {
			return Outcome{}, err
		}
		if plan != nil {
			if publication == nil {
				return Outcome{}, roomChanged("Not deleted: the squad has a lead now. Look again and repeat it.")
			}
			if err := plan.sameAs(publication); err != nil {
				return Outcome{}, err
			}
		}
		return deleteRoom(core, *op.room, op.members, plan)
	case "rename-squad":
		if _, err := admitted(); err != nil {
			return Outcome{}, err
		}
		return RenameSquad(core, config, RenameRequest{RoomID: op.room.id, Old: op.room.name, New: op.name})
	}
	return Outcome{}, unavailable("Unknown workspace operation.")
}

// createSquad makes a squad with kept members and an optional lead,
// resolving every identity before anything is created.
func createSquad(core *Core, config *Config, name string, leader *string, members []string, reviewed *LeadsPreview) (Outcome, *SquadError) {
	if !validSquadName(name) {
		return Outcome{}, squadNameInvalid(name)
	}
	layout, err := config.Layout(name)
	if err != nil {
		return Outcome{}, err
	}
	ids := make([]string, 0, len(members))
	for _, each := range members {
		found, _, err := coreIdentity(core, each)
		if err != nil {
			return Outcome{}, err
		}
		ids = append(ids, found.id)
	}
	var lead *resolved
	if leader != nil {
		found, _, err := coreIdentity(core, *leader)
		if err != nil {
			return Outcome{}, err
		}
		lead = &found
	}
	if _, err := core.JSON("room", "show", roomName(name)); err == nil {
		return Outcome{}, newError("SQUAD_ALREADY_EXISTS", "Nothing was created: a squad with this name exists. Choose another name.")
	} else if err.Code != "ROOM_NOT_FOUND" {
		return Outcome{}, err
	}
	if lead != nil {
		plan := &leadPlan{squad: &Squad{Name: name}, want: []resolved{*lead}, action: "create a squad with a lead",
			command: ShellLine([]string{"tmt", "ops", "squad", "init", name})}
		if plan.preview, err = previewLeads(core, leadChange{leads: plan.want}); err != nil {
			return Outcome{}, plan.refused(core, err)
		}
		if reviewed == nil && plan.othersMove() {
			return done(Obj("coreLeads", plan.preview.document)), nil
		}
		if reviewed != nil {
			if err := plan.sameAs(reviewed); err != nil {
				return done(Obj("coreLeads", plan.preview.document)), nil
			}
		}
		reviewed = plan.preview
	}
	created, err := InitSquad(core, name, nil)
	if err != nil {
		return Outcome{}, err
	}
	if created.Document.Get("created") != true {
		return Outcome{}, newError("SQUAD_ALREADY_EXISTS", "Nothing was created: a squad with this name was made at the same moment. Choose another name.")
	}
	roomID, ok := Str(Path(created.Document, "squad", "roomId"))
	if !ok || !uuidLike(roomID) {
		return Outcome{}, unavailable("Core did not confirm the new room UUID; refresh before trying again.")
	}
	squad := &Squad{Name: name, RoomID: roomID}
	document := Obj("created", created.Document, "members", nil, "lead", nil)
	added, err := AddMembers(core, squad, layout, ids)
	if err != nil {
		return workspaceFailed(document, "members", err), nil
	}
	document.Set("members", added.Document)
	if !added.Complete {
		return Outcome{document, false}, nil
	}
	if lead == nil {
		return done(document), nil
	}
	changed, err := setReviewedLead(core, squad, &lead.id, reviewed)
	if err != nil {
		return workspaceFailed(document, "lead", err), nil
	}
	document.Set("coreLeads", changed.Document.Get("coreLeads"))
	changed.Document.Remove("coreLeads")
	if saved := changed.Document.Get("saved"); saved != nil {
		document.Set("saved", saved)
	}
	document.Set("lead", changed.Document)
	return Outcome{document, changed.Complete}, nil
}

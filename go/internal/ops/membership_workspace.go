package ops

// Confirmed workspace operations (membership/workspace.rs apply and
// membership/assign.rs): the board's reviewed membership writes through the
// same Core ports and membership service as the CLI. Frozen room and
// identity IDs are authority; a display name never picks another target.

// admit is RoomTarget::admit: the room is still the one reviewed.
func (r roomTarget) admit(core *Core) (*Squad, *SquadError) {
	shown, err := core.JSON("room", "show", r.id)
	if err != nil {
		return nil, err
	}
	room := Path(shown, "room")
	revision, _ := U64(Path(room, "revision"))
	if Path(room, "id") != r.id || Path(room, "name") != roomName(r.name) || revision != r.revision || Path(room, "retired") != false {
		return nil, roomChanged("The displayed squad changed; close and refresh before applying.")
	}
	return &Squad{Name: r.name, RoomID: r.id}, nil
}

// savedIdentity is membership.rs saved: only a kept identity joins a squad.
func savedIdentity(core *Core, name string) (resolved, *SquadError) {
	found, record, err := coreIdentity(core, name)
	if err != nil {
		return resolved{}, err
	}
	if lifetime, _ := Str(Path(record, "lifetime")); lifetime != "saved" {
		return resolved{}, newError("SQUAD_IDENTITY_NOT_SAVED", "'"+found.name+"' is temporary; save it first with tmt identity create "+found.name+" (or tmt name -s).")
	}
	return found, nil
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
	member, err := savedIdentity(core, name)
	if err != nil {
		return Outcome{}, err
	}
	if !move {
		return AddMembers(core, destination, layout, []string{member.id})
	}
	if source == nil {
		return Outcome{}, newError("SQUAD_NOT_MEMBER", "Common pool members can be added, not moved from a virtual room.")
	}
	if source.RoomID == destination.RoomID {
		return Outcome{}, newError("SQUAD_ASSIGN_INVALID", "Choose a different destination squad.")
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
		return Outcome{}, newError("SQUAD_NOT_MEMBER", "The selected source membership no longer exists.")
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

// applyLeadsAfterDelete publishes the reviewed leads replacement only while
// Core's leads still match what the operator saw.
func applyLeadsAfterDelete(core *Core, preview *LeadsPreview) *Object {
	mutation, _, err := leadIntent(core, "")
	if err == nil && !sameIntent(Path(preview.document, "preview", "mutation"), mutation) {
		err = leadsInvalid("Squad leads changed. Review the current leads before publishing.")
	}
	if err == nil {
		var applied *Object
		if applied, err = preview.apply(core); err == nil {
			return applied
		}
	}
	return publicationFailure(err)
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
		return createSquad(core, config, op.name, op.member, op.members)
	case "add":
		squad, err := admitted()
		if err != nil {
			return Outcome{}, err
		}
		layout, err := config.Layout(squad.Name)
		if err != nil {
			return Outcome{}, err
		}
		return AddMembers(core, squad, layout, []string{member})
	case "lead":
		squad, err := admitted()
		if err != nil {
			return Outcome{}, err
		}
		return SetLead(core, squad, op.member)
	case "remove":
		squad, err := admitted()
		if err != nil {
			return Outcome{}, err
		}
		return RemoveMember(core, squad, member)
	case "assign":
		var source *Squad
		if op.source != nil {
			var err *SquadError
			if source, err = op.source.admit(core); err != nil {
				return Outcome{}, err
			}
		}
		destination, err := admitted()
		if err != nil {
			return Outcome{}, err
		}
		layout, err := config.Layout(destination.Name)
		if err != nil {
			return Outcome{}, err
		}
		return assignMember(core, source, destination, member, op.moveMember, layout)
	case "delete-squad":
		outcome, err := deleteRoom(core, *op.room, op.members)
		if err != nil {
			return Outcome{}, err
		}
		if outcome.Complete && publication != nil {
			outcome.Document.Set("coreLeads", applyLeadsAfterDelete(core, publication))
		}
		return outcome, nil
	case "rename-squad":
		if _, err := admitted(); err != nil {
			return Outcome{}, err
		}
		revision := op.room.revision
		return RenameSquad(core, config, RenameRequest{RoomID: op.room.id, Old: op.room.name, New: op.name, ExpectedRevision: &revision})
	}
	return Outcome{}, unavailable("Unknown workspace operation.")
}

// createSquad makes a squad with kept members and an optional lead,
// resolving every identity before anything is created.
func createSquad(core *Core, config *Config, name string, leader *string, members []string) (Outcome, *SquadError) {
	if !validSquadName(name) {
		return Outcome{}, squadNameInvalid(name)
	}
	layout, err := config.Layout(name)
	if err != nil {
		return Outcome{}, err
	}
	ids := make([]string, 0, len(members))
	for _, each := range members {
		found, err := savedIdentity(core, each)
		if err != nil {
			return Outcome{}, err
		}
		ids = append(ids, found.id)
	}
	var lead *string
	if leader != nil {
		found, err := savedIdentity(core, *leader)
		if err != nil {
			return Outcome{}, err
		}
		lead = &found.id
	}
	if _, err := core.JSON("room", "show", roomName(name)); err == nil {
		return Outcome{}, newError("SQUAD_ALREADY_EXISTS", "That squad already exists; nothing created.")
	} else if err.Code != "ROOM_NOT_FOUND" {
		return Outcome{}, err
	}
	created, err := InitSquad(core, name, nil)
	if err != nil {
		return Outcome{}, err
	}
	if created.Document.Get("created") != true {
		return Outcome{}, newError("SQUAD_ALREADY_EXISTS", "That squad now exists; no members were changed.")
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
	changed, err := SetLead(core, squad, lead)
	if err != nil {
		return workspaceFailed(document, "lead", err), nil
	}
	document.Set("lead", changed.Document)
	return Outcome{document, changed.Complete}, nil
}

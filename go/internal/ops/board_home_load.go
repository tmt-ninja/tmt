package ops

import (
	"maps"
	"slices"
	"sort"
)

// Reading the board's home (board/home.rs load and
// workspace/observe.rs from_acquired): the roster rows Home already
// acquired, projected into the workspace snapshot. No second Core read.

func observedMember(row any) *OpsMember {
	id, ok := Str(Path(row, "id"))
	if !ok {
		return nil
	}
	name, ok := Str(Path(row, "name"))
	if !ok {
		return nil
	}
	member := &OpsMember{ID: id, Name: name, Waiting: waitsOnYou(row) || readMemberConflict(row) != nil}
	if state, ok := Str(Path(row, "state")); ok {
		member.State = &state
	}
	switch Path(row, "presence") {
	case "active":
		member.Presence = ptr(true)
	case "offline":
		member.Presence = ptr(false)
	}
	return member
}

func poolRow(row any) *Object {
	projected := row.(*Object).Clone()
	if pane, ok := observedPane(row); ok {
		projected.Set("pane", pane)
	}
	return projected
}

// observedMemberRow: a squad row keeps its metadata, with presence, pane and
// session from the same global observation as the workspace.
func observedMemberRow(row *Object, observed *Object) *Object {
	projected := row.Clone()
	get := func(key string, otherwise any) any {
		if observed != nil && observed.Has(key) {
			return observed.Get(key)
		}
		return otherwise
	}
	projected.Set("presence", get("presence", "unknown"))
	projected.Set("pane", get("pane", nil))
	projected.Set("session", get("session", nil))
	return projected
}

func idleAlertSettingOf(document *Object) *IdleAlertSetting {
	enabled, ok := Path(document, "squad", "idleAlert", "enabled").(bool)
	if !ok {
		return nil
	}
	after, ok := U64(Path(document, "squad", "idleAlert", "afterMs"))
	if !ok {
		return nil
	}
	return &IdleAlertSetting{Enabled: enabled, AfterMS: after}
}

func roomAdmitted(squad Squad, room any) bool {
	revision, ok := U64(Path(room, "revision"))
	ids, listed := Arr(Path(room, "memberIds"))
	if room == nil || Path(room, "id") != squad.RoomID || Path(room, "name") != roomName(squad.Name) ||
		Path(room, "retired") != false || !ok || revision == 0 || !listed {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		text, ok := Str(id)
		if !ok || !uuidLike(text) || seen[text] {
			return false
		}
		seen[text] = true
	}
	return true
}

// snapshotFromAcquired is OpsWorkspaceSnapshot::from_acquired.
func snapshotFromAcquired(squads []Squad, got *acquired, listed any) OpsWorkspaceSnapshot {
	result := OpsWorkspaceSnapshot{Rows: map[OpsTarget]*Object{poolTarget(): Obj("name", "Common pool", "kind", "pool")},
		Roster: OpsRoster{Members: map[string]*OpsMember{}}}
	identities, listedOK := Arr(Path(listed, "identities"))
	result.Roster.Observation = ObservationUnavailable
	if listedOK {
		complete := true
		for _, row := range identities {
			if Path(row, "retired") != true && observedMember(row) == nil {
				complete = false
			}
		}
		if complete {
			result.Roster.Observation = ObservationComplete
		}
	}
	result.Roster.MembershipComplete = len(got.documents) == len(squads) && len(got.failures) == 0
	for _, row := range identities {
		if Path(row, "retired") == true {
			continue
		}
		if member := observedMember(row); member != nil {
			member.Activity = ObservedActivityOf(row)
			result.Rows[memberTarget(nil, member.ID)] = poolRow(row)
			result.Roster.Members[member.ID] = member
		}
	}
	for _, squad := range squads {
		document := got.documents[squad.Name]
		room := got.rooms[squad.Name]
		admitted := roomAdmitted(squad, room)
		result.Roster.MembershipComplete = result.Roster.MembershipComplete && admitted
		projected := OpsSquad{RoomID: squad.RoomID, Name: squad.Name, MemberStates: map[string]OpsMembershipState{}}
		switch {
		case document != nil && admitted:
			projected.Observation = ObservationComplete
		case document != nil:
			projected.Observation = ObservationPartial
		default:
			projected.Observation = ObservationUnavailable
		}
		var lead any
		if document != nil {
			if id, ok := Str(Path(document, "squad", "lead", "id")); ok {
				projected.Lead = &id
				projected.LeadRepair, _ = Str(Path(document, "squad", "leadRights", "command"))
				projected.LeadDoubt = leadDoubt(document.Get("squad"))
			}
			projected.IdleAlert = idleAlertSettingOf(document)
			lead = Path(document, "squad", "lead")
		}
		if admitted {
			ids, _ := Arr(Path(room, "memberIds"))
			for _, id := range ids {
				text, _ := Str(id)
				projected.Members = append(projected.Members, text)
			}
		}
		var revision, memberIDs any
		if room != nil {
			revision, memberIDs = Path(room, "revision"), Path(room, "memberIds")
		}
		result.Rows[squadTarget(squad.RoomID)] = Obj("name", squad.Name, "squad", squad.Name, "roomId", squad.RoomID,
			"revision", revision, "memberIds", memberIDs, "kind", "squad", "lead", lead)
		roomID := squad.RoomID
		for _, row := range got.rows[squad.Name] {
			member := observedMember(row.value)
			if member == nil {
				continue
			}
			// A squad's own rows do not carry what the listing found.
			if readMemberConflict(result.Rows[memberTarget(nil, member.ID)]) != nil {
				member.Waiting = true
			}
			rank := row.rank
			projected.Members = append(projected.Members, member.ID)
			projected.MemberStates[member.ID] = OpsMembershipState{State: member.State, Waiting: member.Waiting, Rank: &rank,
				IdleOver: Path(row.value, "idleAlert", "state") == "over"}
			result.Rows[memberTarget(&roomID, member.ID)] = observedMemberRow(row.value, result.Rows[memberTarget(nil, member.ID)])
			// Presence belongs to the global identity observation.
			if _, ok := result.Roster.Members[member.ID]; !ok {
				result.Roster.Members[member.ID] = member
			}
		}
		sort.Strings(projected.Members)
		projected.Members = slices.Compact(projected.Members)
		result.Roster.Squads = append(result.Roster.Squads, projected)
	}
	return result
}

// loadHome is home.rs load: the home snapshot and each squad's rate input.
func loadHome(core *Core, config *Config, squads []Squad, me *Me, listed any, listedErr *SquadError) (*boardHome, map[string]rateView, *SquadError) {
	var idleSource any
	if listedErr == nil {
		idleSource = listed
	}
	got := homeSources(core, config, squads, me, idleSource)
	got.digest(core)
	leadRights(core, slices.Collect(maps.Values(got.documents)))
	resumes := map[string]any{}
	if listedErr != nil {
		failure := listedErr.document()
		failure.Set("source", "models")
		got.failures = append(got.failures, failure)
	} else {
		rows, _ := Arr(Path(listed, "identities"))
		for _, row := range rows {
			if id, ok := Str(Path(row, "id")); ok {
				resumes[id] = Path(row, "resume")
			}
		}
	}
	rates := map[string]rateView{}
	for _, squad := range squads {
		if _, ok := got.documents[squad.Name]; !ok {
			continue
		}
		settings, err := config.TokenRate(squad.Name)
		if err != nil {
			return nil, nil, err
		}
		input := rateInput{room: squad.RoomID, names: map[string]string{}, resumes: map[string]any{}}
		for _, row := range got.rows[squad.Name] {
			id, ok := Str(Path(row.value, "id"))
			if !ok {
				continue
			}
			if name, ok := Str(Path(row.value, "name")); ok {
				input.names[id] = name
			}
			input.resumes[id] = resumes[id]
		}
		rates[squad.Name] = rateView{input: input, settings: settings}
	}
	home := &boardHome{workspace: snapshotFromAcquired(squads, got, idleSource), inboxWhole: got.inboxWhole}
	if err := home.workspace.configure(config); err != nil {
		return nil, nil, err
	}
	settings, err := config.TokenRate("")
	if err != nil {
		return nil, nil, err
	}
	home.reducedMotion = settings.ReducedMotion
	// Live rates include the Common pool and count a member of two squads once.
	input := rateInput{names: map[string]string{}, resumes: map[string]any{}}
	for id, member := range home.workspace.Roster.Members {
		input.names[id], input.resumes[id] = member.Name, resumes[id]
	}
	home.live = rateView{input: input, settings: settings}
	return home, rates, nil
}

// digest is one batched Digest policy read for source documents and rows.
func (got *acquired) digest(core *Core) {
	var values []*Object
	for _, document := range got.documents {
		values = append(values, document)
	}
	for _, rows := range got.rows {
		for _, row := range rows {
			values = append(values, row.value)
		}
	}
	EnrichDigest(core, values, got.active)
}

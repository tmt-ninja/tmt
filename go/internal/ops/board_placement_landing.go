package ops

// After a read lands (workspace/moving.rs prune_member_placement and
// save_landing, placement.rs pruned): a confirmed move saves where it
// landed once the roster shows it; otherwise members that left a group
// are pruned from its saved order.

func (o MemberOrder) sameMembers(members []string) bool {
	if len(o) != len(members) {
		return false
	}
	admitted := map[string]bool{}
	for _, member := range members {
		admitted[member] = true
	}
	for _, entry := range o {
		if !admitted[entry.member] {
			return false
		}
	}
	return true
}

// remove drops member; its children take its place under its parent.
func (o *MemberOrder) remove(member string) {
	index := -1
	for i, entry := range *o {
		if entry.member == member {
			index = i
		}
	}
	if index < 0 {
		return
	}
	parent := (*o)[index].parent
	var kept, promoted MemberOrder
	insert := 0
	for at, entry := range *o {
		switch {
		case at == index:
		case entry.parent != nil && *entry.parent == member:
			entry.parent = parent
			promoted = append(promoted, entry)
		default:
			if at < index {
				insert++
			}
			kept = append(kept, entry)
		}
	}
	*o = append(append(append(MemberOrder{}, kept[:insert]...), promoted...), kept[insert:]...)
}

// pruned drops members no longer observed in their group; false when
// nothing changes or the roster cannot say.
func (p Placements) pruned(roster *OpsRoster) (Placements, bool) {
	if len(p) == 0 || roster.Observation != ObservationComplete {
		return nil, false
	}
	var next Placements
	for room, group := range p {
		var observed map[string]bool
		var squad *OpsSquad
		for i := range roster.Squads {
			if roster.Squads[i].RoomID == room {
				squad = &roster.Squads[i]
			}
		}
		switch {
		case squad != nil && squad.Observation == ObservationComplete:
			observed = map[string]bool{}
			for _, id := range squad.Members {
				observed[id] = true
			}
		case squad == nil && room == "" && roster.complete():
			observed = map[string]bool{}
			for _, member := range roster.pool() {
				observed[member.ID] = true
			}
		case squad == nil && roster.complete():
			observed = map[string]bool{}
		default:
			continue
		}
		var removed []string
		for _, entry := range group {
			if !observed[entry.member] {
				removed = append(removed, entry.member)
			}
		}
		if len(removed) == 0 {
			continue
		}
		if next == nil {
			next = Placements{}
			for key, value := range p {
				next[key] = append(MemberOrder(nil), value...)
			}
		}
		pruned := next[room]
		for _, id := range removed {
			pruned.remove(id)
		}
		next[room] = pruned
	}
	if next == nil {
		return nil, false
	}
	for room, group := range next {
		if len(group) == 0 {
			delete(next, room)
		}
	}
	return next, true
}

// pruneMemberPlacement runs after each landed read.
func (a *boardApp) pruneMemberPlacement() {
	if m := a.moving; m != nil && m.awaitingRoster {
		a.saveLanding()
		return
	}
	snapshot := a.snapshot()
	if a.savingPlacement || a.placementPruneFailed || a.moving != nil || snapshot == nil {
		return
	}
	if next, ok := a.workspace.Placements.pruned(&snapshot.Roster); ok {
		a.savePlacement(next, nil, savePrune, "")
	}
}

func (a *boardApp) selectLanding(m *boardMoving) {
	if a.tab != TabAgents {
		return
	}
	if m.target != nil {
		if a.workspace.Expanded == nil {
			a.workspace.Expanded = map[string]bool{}
		}
		a.workspace.Expanded[*m.target] = true
	} else {
		a.workspace.PoolExpanded = true
	}
	a.workspace.Selected = ptr(memberTarget(m.target, m.member))
	a.follow = true
}

// saveLanding saves a confirmed move's landing once the roster shows it.
func (a *boardApp) saveLanding() {
	m := a.moving
	order := m.order
	snapshot := a.snapshot()
	if snapshot == nil || a.err != nil {
		return
	}
	roster := &snapshot.Roster
	complete := completeForPlacement(roster, m.source) && completeForPlacement(roster, m.target)
	if !complete && !roster.complete() {
		return
	}
	sourceMembers, targetMembers := placementMembers(roster, m.source), placementMembers(roster, m.target)
	// A read sent before the write can land after the membership reply.
	if complete && order.source.sameMembers(sourceMembers) && order.initial.sameMembers(targetMembers) {
		return
	}
	sourceAfter := append(MemberOrder(nil), order.source...)
	if !m.alsoJoin {
		sourceAfter.remove(m.member)
	}
	landed := complete && sourceAfter.sameMembers(sourceMembers) && order.draft.sameMembers(targetMembers)
	a.moving = nil
	if !landed || a.savingPlacement {
		a.say("Membership updated. Placement not saved: The member list changed. Lift the agent again.")
		return
	}
	next := Placements{}
	for key, value := range a.workspace.Placements {
		next[key] = value
	}
	var reveal *OpsTarget
	if parent := order.draft.parent(m.member); parent != nil {
		target := memberTarget(m.target, *parent)
		reveal = &target
	}
	next[placementKey(m.target)] = order.draft
	notice := saveLanded
	if m.alsoJoin {
		notice = saveLinked
	}
	a.selectLanding(m)
	a.savePlacement(next, reveal, notice, m.name)
}

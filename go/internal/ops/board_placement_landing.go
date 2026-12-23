package ops

import (
	"maps"
	"slices"
)

// A confirmed move saves where it landed once the roster shows it. A read
// that does not show a member never changes the saved order: the member may be
// back on the next one (a restored workspace fills up one member at a time).
// Only a person's own move or leave deletes a saved place.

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

// keeping is draft, an order over the members a person could see, with every
// saved place it could not show: an unseen member stays after the one it
// followed, and a member the person did not renest keeps its unseen parent.
func (o MemberOrder) keeping(draft MemberOrder) MemberOrder {
	seen := make([]string, len(draft))
	for index, entry := range draft {
		seen[index] = entry.member
	}
	shown := o.admitted(seen)
	next := append(MemberOrder(nil), draft...)
	for index, entry := range next {
		if o.index(entry.member) >= 0 && sameParent(entry.parent, shown.parent(entry.member)) {
			next[index].parent = o.parent(entry.member)
		}
	}
	at := 0
	for _, entry := range o {
		if index := next.index(entry.member); index >= 0 {
			at = index + 1
			continue
		}
		next = slices.Insert(next, at, entry)
		at++
	}
	return next
}

func (o MemberOrder) index(member string) int {
	return slices.IndexFunc(o, func(entry placementEntry) bool { return entry.member == member })
}

// placing is the saved placements with one group's new order.
func (p Placements) placing(room *string, draft MemberOrder) Placements {
	next := maps.Clone(p)
	if next == nil {
		next = Placements{}
	}
	next[placementKey(room)] = p[placementKey(room)].keeping(draft)
	return next
}

// leaving is the placements without member's place in room.
func (p Placements) leaving(room *string, member string) Placements {
	next, key := maps.Clone(p), placementKey(room)
	group := append(MemberOrder(nil), p[key]...)
	group.remove(member)
	if len(group) == 0 {
		delete(next, key)
	} else {
		next[key] = group
	}
	return next
}

// forgetPlace deletes the place of a member that a person took out of room.
func (a *boardApp) forgetPlace(room *string, member string) {
	if a.savingPlacement || a.workspace.Placements[placementKey(room)].index(member) < 0 {
		return
	}
	a.savePlacement(a.workspace.Placements.leaving(room, member), nil, saveLeft, "")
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
	if m == nil || !m.awaitingRoster {
		return
	}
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
	next := a.workspace.Placements
	if !m.alsoJoin {
		next = next.leaving(m.source, m.member)
	}
	next = next.placing(m.target, order.draft)
	var reveal *OpsTarget
	if parent := order.draft.parent(m.member); parent != nil {
		target := memberTarget(m.target, *parent)
		reveal = &target
	}
	notice := saveLanded
	if m.alsoJoin {
		notice = saveLinked
	}
	a.selectLanding(m)
	a.savePlacement(next, reveal, notice, m.name)
}

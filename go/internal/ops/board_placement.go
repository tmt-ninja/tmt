package ops

// Durable display order of roster appearances (workspace/placement.rs):
// per group, members in order with an optional parent. The live roster
// still owns membership. Reading and writing member-placement.json join
// with the input port's save lane; this holds and walks the order.

type placementEntry struct {
	member string
	parent *string
}

// MemberOrder is one group's placement.
type MemberOrder []placementEntry

type placementShift int

const (
	shiftEarlier placementShift = iota
	shiftLater
	shiftNest
	shiftOutdent
)

type placedMember struct {
	id    string
	depth int
}

// walk admits only roster members, depth first; a member whose parent is not
// among them shows under its nearest ancestor that is. Broken parent links
// and cycles render as roots, then members the order never named.
func (o MemberOrder) walk(members []string) []placedMember {
	live := map[string]bool{}
	for _, id := range members {
		live[id] = true
	}
	seen := map[string]bool{}
	children := map[string][]string{} // "" is the roots
	for _, entry := range o {
		if !live[entry.member] || seen[entry.member] {
			continue
		}
		seen[entry.member] = true
		parent, above := "", entry.parent
		for range o {
			if above == nil || live[*above] {
				break
			}
			above = o.parent(*above)
		}
		if above != nil && live[*above] {
			parent = "\x00" + *above
		}
		children[parent] = append(children[parent], entry.member)
	}
	for _, id := range members {
		if !seen[id] {
			children[""] = append(children[""], id)
		}
	}
	seen = map[string]bool{}
	var stack []placedMember
	roots := children[""]
	delete(children, "")
	for index := len(roots) - 1; index >= 0; index-- {
		stack = append(stack, placedMember{roots[index], 0})
	}
	var out []placedMember
	next := 0
	for {
		if len(stack) == 0 {
			for next < len(members) && seen[members[next]] {
				next++
			}
			if next == len(members) {
				return out
			}
			seen[members[next]] = true
			out = append(out, placedMember{members[next], 0})
			continue
		}
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[node.id] {
			continue
		}
		seen[node.id] = true
		kids := children["\x00"+node.id]
		delete(children, "\x00"+node.id)
		for index := len(kids) - 1; index >= 0; index-- {
			stack = append(stack, placedMember{kids[index], node.depth + 1})
		}
		out = append(out, node)
	}
}

// admitted is the walk written back as an order.
func (o MemberOrder) admitted(members []string) MemberOrder {
	var parents []string
	var entries MemberOrder
	for _, placed := range o.walk(members) {
		parents = parents[:min(placed.depth, len(parents))]
		entry := placementEntry{member: placed.id}
		if len(parents) > 0 {
			entry.parent = ptr(parents[len(parents)-1])
		}
		entries = append(entries, entry)
		parents = append(parents, placed.id)
	}
	return entries
}

func (o MemberOrder) parent(member string) *string {
	for _, entry := range o {
		if entry.member == member {
			return entry.parent
		}
	}
	return nil
}

func (o MemberOrder) hasVisibleChild(parent string, admitted func(string) bool) bool {
	for _, entry := range o {
		if entry.parent != nil && *entry.parent == parent && entry.member != parent && admitted(entry.member) {
			return true
		}
	}
	return false
}

func sameParent(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// shift moves a member among its siblings, under the previous one, or out.
func (o *MemberOrder) shift(member string, direction placementShift) {
	entries := *o
	index := -1
	for at, entry := range entries {
		if entry.member == member {
			index = at
		}
	}
	if index < 0 {
		return
	}
	parent := entries[index].parent
	switch direction {
	case shiftEarlier:
		for at := index - 1; at >= 0; at-- {
			if sameParent(entries[at].parent, parent) {
				entries[at], entries[index] = entries[index], entries[at]
				return
			}
		}
	case shiftLater:
		for at := index + 1; at < len(entries); at++ {
			if sameParent(entries[at].parent, parent) {
				entries[at], entries[index] = entries[index], entries[at]
				return
			}
		}
	case shiftNest:
		for at := index - 1; at >= 0; at-- {
			if sameParent(entries[at].parent, parent) {
				entry := entries[index]
				entry.parent = ptr(entries[at].member)
				*o = append(append(append(MemberOrder(nil), entries[:index]...), entries[index+1:]...), entry)
				return
			}
		}
	case shiftOutdent:
		if parent == nil {
			return
		}
		for at, candidate := range entries {
			if candidate.member != *parent {
				continue
			}
			entry := entries[index]
			rest := append(append(MemberOrder(nil), entries[:index]...), entries[index+1:]...)
			if index < at {
				at--
			}
			entry.parent = rest[at].parent
			*o = append(append(append(MemberOrder(nil), rest[:at+1]...), entry), rest[at+1:]...)
			return
		}
	}
}

func (o MemberOrder) atGroupEdge(member string, direction placementShift) bool {
	var roots []string
	for _, entry := range o {
		if entry.parent == nil {
			roots = append(roots, entry.member)
		}
	}
	switch {
	case len(roots) == 0:
		return false
	case direction == shiftEarlier:
		return roots[0] == member
	case direction == shiftLater:
		return roots[len(roots)-1] == member
	}
	return false
}

// land places an arriving member first (from above) or last as a root.
func (o *MemberOrder) land(member string, direction placementShift) {
	var kept MemberOrder
	for _, entry := range *o {
		if entry.member != member {
			kept = append(kept, entry)
		}
	}
	if direction == shiftLater {
		kept = append(MemberOrder{{member: member}}, kept...)
	} else {
		kept = append(kept, placementEntry{member: member})
	}
	*o = kept
}

func (o MemberOrder) orderedMembers() []placedMember {
	members := make([]string, len(o))
	for index, entry := range o {
		members[index] = entry.member
	}
	return o.walk(members)
}

// Placements are the groups by room; "" is the Common pool.
type Placements map[string]MemberOrder

func placementKey(room *string) string {
	if room == nil {
		return ""
	}
	return *room
}

func (p Placements) group(room *string) (MemberOrder, bool) {
	group, ok := p[placementKey(room)]
	return group, ok
}

// placementDraft is the lifted order shown for its group.
type placementDraft struct {
	room  *string
	order MemberOrder
}

func (d *placementDraft) forRoom(room *string) (MemberOrder, bool) {
	if d == nil || placementKey(d.room) != placementKey(room) || (d.room == nil) != (room == nil) {
		return nil, false
	}
	return d.order, true
}

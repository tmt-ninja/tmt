package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Lift and drop in the Agents list (workspace/moving.rs): the lifted row,
// its placeholder and where it would land. Keys, the placement save and
// the guarded membership change join with the input port.

type movingOrder struct {
	source, initial, draft MemberOrder
}

type boardMoving struct {
	member, name   string
	source, target *string
	order          *movingOrder
	// applying: its membership operation is on the lane; awaitingRoster:
	// it applied and the landing waits for the roster to show it.
	applying, awaitingRoster bool
	alsoJoin                 bool
	// stays names the squads the agent stays in when the move only leaves
	// its source.
	stays *string
}

func sameRoom(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

func groupTarget(room *string) OpsTarget {
	if room == nil {
		return poolTarget()
	}
	return squadTarget(*room)
}

// draft is the lifted display order for its target group.
func (m *boardMoving) draft() *placementDraft {
	if m == nil || m.order == nil {
		return nil
	}
	return &placementDraft{room: m.target, order: m.order.draft}
}

func shortName(name string) string {
	if clistyle.DisplayWidth(name) > 40 {
		return fit(name, 40)
	}
	return name
}

func (m *boardMoving) targetName(rows []OpsTreeRow) string {
	if sameRoom(m.target, m.source) && m.order != nil {
		if parent := m.order.draft.parent(m.member); parent != nil {
			want := memberTarget(m.target, *parent)
			for _, row := range rows {
				if row.Target == want {
					return row.Title
				}
			}
			return "parent member"
		}
	}
	if m.target == nil {
		return "Common pool"
	}
	for _, row := range rows {
		if row.Target == squadTarget(*m.target) {
			return row.Title
		}
	}
	return *m.target
}

// movingTargets are the groups a lifted row can land in, in list order: nil is
// Common pool.
func movingTargets(rows []OpsTreeRow) []*string {
	var targets []*string
	for _, row := range rows {
		switch row.Target.Kind {
		case TargetSquad:
			targets = append(targets, ptr(row.Target.Room))
		case TargetPool:
			targets = append(targets, nil)
		}
	}
	return targets
}

func groupEnd(rows []OpsTreeRow, group OpsTarget) (int, bool) {
	for start, row := range rows {
		if row.Target != group {
			continue
		}
		end := start
		for end+1 < len(rows) && rows[end+1].Depth > row.Depth {
			end++
		}
		return end, true
	}
	return 0, false
}

// movingPlacement is where the lifted row paints: in place, or as an
// extra line after `after`.
type movingPlacement struct {
	source int
	after  *int
	depth  int
}

func (p *movingPlacement) line(index int) int {
	if p.after != nil && index > *p.after {
		return index + 1
	}
	return index
}

func (a *boardApp) movingPlacement(rows []OpsTreeRow) *movingPlacement {
	m := a.moving
	if m == nil {
		return nil
	}
	source := -1
	for index, row := range rows {
		if row.Target == memberTarget(m.source, m.member) {
			source = index
		}
	}
	if source < 0 {
		return nil
	}
	if sameRoom(m.target, m.source) {
		return &movingPlacement{source: source, depth: rows[source].Depth}
	}
	group := groupTarget(m.target)
	start := -1
	for index, row := range rows {
		if row.Target == group {
			start = index
			break
		}
	}
	end, ok := groupEnd(rows, group)
	if start < 0 || !ok {
		return nil
	}
	after, depth := &end, rows[start].Depth+1
	if m.order != nil {
		if _, ok := a.existingLanding(rows); ok {
			after = nil
		} else {
			members := m.order.draft.orderedMembers()
			for at, placed := range members {
				if placed.id != m.member {
					continue
				}
				depth += placed.depth
				for _, later := range members[at+1:] {
					found := false
					for index := start + 1; index <= end; index++ {
						if rows[index].Target.Kind == TargetMember && rows[index].Target.Identity == later.id {
							before := index - 1
							after, found = &before, true
							break
						}
					}
					if found {
						break
					}
				}
				break
			}
		}
	}
	return &movingPlacement{source: source, after: after, depth: depth}
}

func (a *boardApp) existingLanding(rows []OpsTreeRow) (int, bool) {
	m := a.moving
	if m == nil || m.order == nil || sameRoom(m.source, m.target) {
		return 0, false
	}
	for index, row := range rows {
		if row.Target == memberTarget(m.target, m.member) {
			return index, true
		}
	}
	return 0, false
}

func (a *boardApp) paintLifted(buffer *tui.Buffer, area tui.Rect, rows []OpsTreeRow, depth int) {
	title, ok := a.savedMovingTitle(rows)
	if m := a.moving; !ok && m != nil {
		title, ok = shortName(m.name)+"  → "+m.targetName(rows), true
	}
	if !ok {
		return
	}
	text := " " + strings.Repeat("  ", min(depth, int(area.Width)/2)) + "⇅ " + title
	style := a.look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	fill := max(int(area.Width)-clistyle.DisplayWidth(text), 0)
	tui.PaintLeft(buffer, area, tui.LineFromSpans(tui.StyledSpan(text, style), tui.RawSpan(strings.Repeat(" ", fill))))
}

func (a *boardApp) paintPlaceholder(buffer *tui.Buffer, area tui.Rect, depth int) {
	var name string
	switch {
	case a.saved.moving != nil:
		name = a.saved.moving.row.command
	case a.moving != nil:
		name = a.moving.name
	default:
		return
	}
	text := " " + strings.Repeat("  ", min(depth, int(area.Width)/2)) + "┆ " + shortName(name) + " · moving"
	tui.PaintLeft(buffer, area, tui.StyledLine(text, a.look.role(clistyle.RoleDim)))
}

// placementMembers is a group's default member order, including members a
// fold or search hides.
func placementMembers(roster *OpsRoster, room *string) []string {
	var members []*OpsMember
	var lead *string
	if room == nil {
		members = append(members, roster.pool()...)
	} else {
		found := false
		for index := range roster.Squads {
			if squad := &roster.Squads[index]; squad.RoomID == *room {
				members, lead, found = roster.squadMembers(squad), squad.Lead, true
			}
		}
		if !found {
			return nil
		}
	}
	sortTreeMembers(members, lead)
	var ids []string
	for _, member := range members {
		if len(ids) == 0 || ids[len(ids)-1] != member.ID {
			ids = append(ids, member.ID)
		}
	}
	return ids
}

func completeForPlacement(roster *OpsRoster, room *string) bool {
	if roster.Observation != ObservationComplete {
		return false
	}
	if room == nil {
		return roster.complete()
	}
	for _, squad := range roster.Squads {
		if squad.RoomID == *room && squad.Observation == ObservationComplete {
			return true
		}
	}
	return false
}

// admittedMemberOrder is the group's order over its live members; with no
// saved placement, unread members first.
func (a *boardApp) admittedMemberOrder(room *string) (MemberOrder, bool) {
	snapshot := a.snapshot()
	if snapshot == nil || !completeForPlacement(&snapshot.Roster, room) {
		return nil, false
	}
	members := placementMembers(&snapshot.Roster, room)
	group, placed := a.workspace.Placements.group(room)
	if !placed {
		unread := a.unreadIdentities()
		slices.SortStableFunc(members, func(x, y string) int { return boolRank(unread[y]) - boolRank(unread[x]) })
	}
	return group.admitted(members), true
}

// beginMembershipMove lifts the selected agent to choose another squad
// (begin_move without display order); ↑↓ step through the groups.
func (a *boardApp) beginMembershipMove() {
	selected := a.workspace.Selected
	if a.moving != nil {
		return
	}
	if selected == nil || selected.Kind != TargetMember {
		a.say("Select an agent to move.")
		return
	}
	var room *string
	if selected.HasRoom {
		room = ptr(selected.Room)
	}
	rows := a.rows()
	name := ""
	for _, row := range rows {
		if row.Target == *selected {
			name = row.Title
		}
	}
	if name == "" {
		a.say("Select a visible agent to move.")
		return
	}
	if len(movingTargets(rows)) < 2 {
		a.say("There is no other squad to move it to.")
		return
	}
	a.moving = &boardMoving{member: selected.Identity, name: name, source: room, target: room}
}

// stepMembershipMove moves a lifted membership's target by one group, and
// stays at the first and the last.
func (a *boardApp) stepMembershipMove(by int) {
	if a.moving == nil {
		return
	}
	if target, ok := a.nextGroup(by); ok {
		a.moving.target = target
	}
}

// nextGroup is the group one step from the lifted row's, none past an end.
func (a *boardApp) nextGroup(by int) (*string, bool) {
	groups := movingTargets(a.rows())
	at := slices.IndexFunc(groups, func(group *string) bool { return sameRoom(group, a.moving.target) })
	if at < 0 || at+by < 0 || at+by >= len(groups) {
		return nil, false
	}
	return groups[at+by], true
}

// beginMove lifts the selected agent for a display placement.
func (a *boardApp) beginMove() bool {
	selected := a.workspace.Selected
	if a.moving != nil || selected == nil || selected.Kind != TargetMember {
		return false
	}
	var room *string
	if selected.HasRoom {
		room = ptr(selected.Room)
	}
	name := ""
	for _, row := range a.rows() {
		if row.Target == *selected {
			name = row.Title
		}
	}
	initial, ok := a.admittedMemberOrder(room)
	if name == "" || !ok {
		return false
	}
	a.moving = &boardMoving{member: selected.Identity, name: name, source: room, target: room,
		order: &movingOrder{source: initial, initial: initial, draft: append(MemberOrder(nil), initial...)}}
	return true
}

// shiftMove moves the lifted member, crossing to the next group at an edge.
func (a *boardApp) shiftMove(direction placementShift) {
	m := a.moving
	if !m.order.draft.atGroupEdge(m.member, direction) {
		m.order.draft.shift(m.member, direction)
		return
	}
	step := -1
	if direction == shiftLater {
		step = 1
	}
	if target, ok := a.nextGroup(step); ok {
		a.landInGroup(target, direction)
	}
}

func (a *boardApp) landInGroup(room *string, direction placementShift) bool {
	m := a.moving
	if m.order != nil {
		initial, ok := a.admittedMemberOrder(room)
		if !ok {
			a.say("Refresh the destination squad before moving.")
			return false
		}
		m.order.initial = initial
		m.order.draft = append(MemberOrder(nil), initial...)
		m.order.draft.land(m.member, direction)
	}
	m.target = room
	return true
}

// A mouse press on a group or a destination chosen with Tab offers
// the same review as an arrow-key drop. Never commit on the first press.
func (a *boardApp) reviewMoveTo(m *boardMoving, target OpsTarget) {
	if a.moving != m || m.applying || m.awaitingRoster || a.workspace.Selected == nil ||
		*a.workspace.Selected != memberTarget(m.source, m.member) || a.tab != TabAgents {
		return
	}
	if target == groupTarget(m.source) {
		a.say("Already in this group. Use ↑↓ to reorder or Esc to cancel.")
		return
	}
	for _, room := range movingTargets(a.rows()) {
		if groupTarget(room) != target {
			continue
		}
		if sameRoom(room, m.target) || a.landInGroup(room, shiftEarlier) {
			a.applyMove()
		}
		return
	}
	a.say("The destination changed. Choose a squad again.")
}

func (a *boardApp) moveDestinations() {
	m := a.moving
	menu := &boardMenu{title: "Move  /  " + singleLine(m.name)}
	// Leaving the squad comes last, apart from the squads to join.
	groups := movingTargets(a.rows())
	slices.SortStableFunc(groups, func(x, y *string) int { return boolRank(x == nil) - boolRank(y == nil) })
	for _, room := range groups {
		if sameRoom(room, m.source) {
			continue
		}
		target := groupTarget(room)
		label := "Leave current squad"
		if room != nil {
			sq := a.rosterSquad(*room)
			if sq == nil || sq.Observation != ObservationComplete {
				continue
			}
			label = singleLine(sq.Name)
			if slices.Contains(sq.Members, m.member) {
				label += "   · already linked"
			} else if m.source != nil {
				label += "   · join or move"
			}
		} else if m.source != nil {
			if sq := a.rosterSquad(*m.source); sq != nil {
				label = "Leave " + singleLine(sq.Name) + " only"
			}
		}
		if sameRoom(m.target, room) {
			menu.selected = len(menu.entries)
		}
		menu.entries = append(menu.entries, boardMenuEntry{kind: choiceAction, label: label, separator: room == nil, discover: func(app *boardApp) { app.reviewMoveTo(m, target) }})
	}
	if len(menu.entries) == 0 {
		a.say("No other squad is available.")
		return
	}
	a.menu = menu
}

// Only a painted group header is a mouse destination. Other visible
// buttons and member rows must not act underneath a lifted member.
func (a *boardApp) moveDestinationAt(at tui.Position) *boardHit {
	m := a.moving
	if m == nil || m.applying || m.awaitingRoster {
		return nil
	}
	for i := range a.hits {
		h := &a.hits[i]
		if h.kind == hitRow && (h.target.Kind == TargetSquad || h.target.Kind == TargetPool) && h.target != groupTarget(m.source) && h.area.Contains(at) {
			return h
		}
	}
	return nil
}

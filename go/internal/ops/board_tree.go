package ops

import (
	"maps"
	"slices"
	"sort"
	"strings"
)

// The Agents tree projection (board/workspace/mod.rs): the Common pool, the
// shown squads with their members, then the Hidden group. Member placements
// (indents) join when placement.rs is ported.

// MemberActivity is a member row's STATE cell inputs (board/activity.rs Member).
type MemberActivity struct {
	Activity ObservedActivity
	Waiting  bool
	IdleOver bool
	Task     *string
}

type OpsTreeRow struct {
	Target      OpsTarget
	Title       string
	Depth       int
	Lead        bool
	State       *string
	Presence    *bool
	Usage       *uint64
	Activity    *MemberActivity
	Count       *int
	Observation OpsObservation
}

// SelectionState is where the selected target stands in the shown tree.
type SelectionState int

const (
	SelectionNone SelectionState = iota
	SelectionVisible
	SelectionHidden
	SelectionMissing
	SelectionUnknown
)

// boardOrder is the session's squad order over the saved preference.
type boardOrder struct {
	agents   OpsSort
	reversed bool
}

func matchesQuery(text, query string) bool {
	return strings.Contains(strings.ToLower(sanitize(text)), strings.ToLower(query))
}

func (v OpsVisibility) shows(room string, preferences OpsPreferences) bool {
	if len(v.Scope) == 0 {
		return v.RevealHidden || !preferences.Hidden[room]
	}
	return containsString(v.Scope, room)
}

func (w *OpsWorkspace) selectionState(roster *OpsRoster, rows []OpsTreeRow) SelectionState {
	if w.Selected == nil {
		return SelectionNone
	}
	for _, row := range rows {
		if row.Target == *w.Selected {
			return SelectionVisible
		}
	}
	switch {
	case roster.contains(*w.Selected):
		return SelectionHidden
	case roster.complete():
		return SelectionMissing
	}
	return SelectionUnknown
}

func (r *OpsRoster) squadMembers(squad *OpsSquad) []*OpsMember {
	var members []*OpsMember
	for _, id := range squad.Members {
		if member := r.Members[id]; member != nil {
			members = append(members, member)
		}
	}
	return members
}

// attention ranks a squad: 2 waiting, 1 blocked, else 0.
func (r *OpsRoster) attention(squad *OpsSquad) int {
	result := 0
	for _, id := range squad.Members {
		state, ok := squad.MemberStates[id]
		if !ok {
			continue
		}
		if state.Waiting {
			return 2
		}
		if state.State != nil && *state.State == "blocked" {
			result = 1
		}
	}
	return result
}

func sortTreeMembers(members []*OpsMember, lead *string) {
	isLead := func(member *OpsMember) bool { return lead != nil && *lead == member.ID }
	sort.SliceStable(members, func(i, j int) bool {
		a, b := members[i], members[j]
		if isLead(a) != isLead(b) {
			return isLead(a)
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
}

func treeMemberRow(member *OpsMember, room *string, lead bool, observation OpsObservation, scope *OpsMembershipState) OpsTreeRow {
	waiting, task := member.Waiting, member.State
	if scope != nil {
		waiting, task = scope.Waiting, scope.State
	}
	state := task
	if waiting {
		state = ptr("waiting")
	}
	return OpsTreeRow{
		Target:   memberTarget(room, member.ID),
		Title:    member.Name,
		Depth:    1,
		Lead:     lead,
		State:    state,
		Presence: member.Presence,
		Usage:    member.Usage,
		Activity: &MemberActivity{
			Activity: member.Activity,
			Waiting:  waiting,
			IdleOver: scope != nil && scope.IdleOver,
			Task:     task,
		},
		Observation: observation,
	}
}

// projectMembers orders a group's member rows by its placement (or the
// lifted draft), nests them, hides folded subtrees and filters by the
// query, keeping each match's ancestors.
func (w *OpsWorkspace) projectMembers(room *string, rows []OpsTreeRow, query string, expand bool, draft *placementDraft) []OpsTreeRow {
	group, drafted := draft.forRoom(room)
	if !drafted {
		var ok bool
		if group, ok = w.Placements.group(room); !ok {
			var shown []OpsTreeRow
			for _, row := range rows {
				if matchesQuery(row.Title, query) {
					shown = append(shown, row)
				}
			}
			return shown
		}
	}
	ids := make([]string, len(rows))
	byID := map[string]int{}
	for index, row := range rows {
		ids[index] = row.Target.Identity
		byID[row.Target.Identity] = index
	}
	order := group.walk(ids)
	keep := make([]bool, len(order))
	for index := range keep {
		keep[index] = query == ""
	}
	if query != "" {
		var parents []int
		for at, placed := range order {
			parents = parents[:min(placed.depth, len(parents))]
			if matchesQuery(rows[byID[placed.id]].Title, query) {
				keep[at] = true
				for index := len(parents) - 1; index >= 0 && !keep[parents[index]]; index-- {
					keep[parents[index]] = true
				}
			}
			parents = append(parents, at)
		}
	}
	var visible []OpsTreeRow
	folded := -1
	for at, placed := range order {
		if folded >= 0 && placed.depth > folded {
			continue
		}
		folded = -1
		row := rows[byID[placed.id]]
		if !expand && !drafted && w.FoldedMembers[row.Target] {
			folded = placed.depth
		}
		if keep[at] {
			row.Depth += placed.depth
			visible = append(visible, row)
		}
	}
	return visible
}

// memberHasChildren reports a placed member with a member under it.
func (w *OpsWorkspace) memberHasChildren(target OpsTarget, roster *OpsRoster) bool {
	if target.Kind != TargetMember {
		return false
	}
	var room *string
	if target.HasRoom {
		room = &target.Room
	}
	group, ok := w.Placements.group(room)
	return ok && group.hasVisibleChild(target.Identity, func(child string) bool {
		return roster.contains(memberTarget(room, child))
	})
}

// treeProjection holds the ordered tree before unread sorting and terminal
// insertion. The roster owner advances generation when row content changes.
// Fold and visibility maps are edited in place, so keep independent snapshots.
type treeProjection struct {
	squadCounts      map[string]int
	unread           map[string]bool
	prioritized      []OpsTreeRow
	valid            bool
	generation       uint64
	query            string
	order            boardOrder
	pool, reveal     bool
	scope            []string
	expanded, hidden map[string]bool
	folded           map[OpsTarget]bool
	placements       Placements
	rows             []OpsTreeRow
}

func samePlacement(a, b MemberOrder) bool {
	return slices.EqualFunc(a, b, func(x, y placementEntry) bool {
		return x.member == y.member && sameParent(x.parent, y.parent)
	})
}

func (p *treeProjection) project(w *OpsWorkspace, roster *OpsRoster, preferences OpsPreferences, generation uint64, draft *placementDraft) []OpsTreeRow {
	// Lifted rows change on every move and must never enter the saved order.
	if draft != nil {
		return w.projectRows(roster, preferences, w.Query, false, draft)
	}
	order := w.treeOrder(preferences)
	if p.valid && p.generation == generation && p.query == w.Query && p.order == order &&
		p.pool == w.PoolExpanded && p.reveal == w.Visibility.RevealHidden && slices.Equal(p.scope, w.Visibility.Scope) &&
		maps.Equal(p.expanded, w.Expanded) && maps.Equal(p.hidden, preferences.Hidden) &&
		maps.Equal(p.folded, w.FoldedMembers) && maps.EqualFunc(p.placements, w.Placements, samePlacement) {
		return p.rows
	}
	*p = treeProjection{
		valid: true, generation: generation, query: w.Query, order: order, pool: w.PoolExpanded, reveal: w.Visibility.RevealHidden,
		scope: slices.Clone(w.Visibility.Scope), expanded: maps.Clone(w.Expanded), hidden: maps.Clone(preferences.Hidden),
		folded: maps.Clone(w.FoldedMembers), placements: maps.Clone(w.Placements),
		rows: w.projectRows(roster, preferences, w.Query, false, nil),
	}
	p.squadCounts = make(map[string]int, len(roster.Members))
	for _, squad := range roster.Squads {
		for _, id := range squad.Members {
			p.squadCounts[id]++
		}
	}
	for key, entries := range p.placements {
		p.placements[key] = slices.Clone(entries)
	}
	return p.rows
}

func (w *OpsWorkspace) treeOrder(preferences OpsPreferences) boardOrder {
	if w.order != nil {
		return *w.order
	}
	return boardOrder{preferences.Sort, preferences.Reversed}
}

func (w *OpsWorkspace) rows(roster *OpsRoster, preferences OpsPreferences) []OpsTreeRow {
	return w.projectRows(roster, preferences, w.Query, false, nil)
}

func (w *OpsWorkspace) projectRows(roster *OpsRoster, preferences OpsPreferences, query string, expand bool, draft *placementDraft) []OpsTreeRow {
	query = strings.ToLower(query)
	matches := func(name string) bool { return matchesQuery(name, query) }
	pool := roster.pool()
	showPool := len(w.Visibility.Scope) == 0 && (query == "" || matches("Common pool") || func() bool {
		for _, member := range pool {
			if matches(member.Name) {
				return true
			}
		}
		return false
	}())
	var rows []OpsTreeRow
	complete := roster.complete()
	if showPool {
		row := OpsTreeRow{Target: poolTarget(), Title: "Common pool", Observation: roster.Observation}
		if complete {
			row.Count, row.Observation = ptr(len(pool)), ObservationComplete
		} else if roster.Observation == ObservationComplete {
			row.Observation = ObservationPartial
		}
		rows = append(rows, row)
		_, poolDraft := draft.forRoom(nil)
		if expand || poolDraft || w.PoolExpanded || query != "" {
			members := append([]*OpsMember(nil), pool...)
			sortTreeMembers(members, nil)
			var memberRows []OpsTreeRow
			for _, member := range members {
				memberRows = append(memberRows, treeMemberRow(member, nil, false, roster.Observation, nil))
			}
			filter := query
			if poolDraft || matches("Common pool") {
				filter = ""
			}
			rows = append(rows, w.projectMembers(nil, memberRows, filter, expand || query != "", draft)...)
		}
	}
	grouped := len(w.Visibility.Scope) == 0
	var squads, hidden []*OpsSquad
	for index := range roster.Squads {
		squad := &roster.Squads[index]
		switch {
		case grouped && preferences.Hidden[squad.RoomID]:
			hidden = append(hidden, squad)
		case grouped || w.Visibility.shows(squad.RoomID, preferences):
			squads = append(squads, squad)
		}
	}
	order := w.treeOrder(preferences)
	less := func(a, b *OpsSquad) bool {
		compare := 0
		switch order.agents {
		case SortName:
			compare = strings.Compare(a.Name, b.Name)
		case SortAttention:
			compare = roster.attention(b) - roster.attention(a)
		case SortMembers:
			compare = len(a.Members) - len(b.Members)
		}
		if order.reversed {
			compare = -compare
		}
		if compare != 0 {
			return compare < 0
		}
		return a.RoomID < b.RoomID
	}
	sort.SliceStable(squads, func(i, j int) bool { return less(squads[i], squads[j]) })
	sort.SliceStable(hidden, func(i, j int) bool { return less(hidden[i], hidden[j]) })
	squadRows := func(squad *OpsSquad, depth int) []OpsTreeRow {
		var members []*OpsMember
		seen := map[string]bool{}
		for _, member := range roster.squadMembers(squad) {
			if !seen[member.ID] {
				seen[member.ID] = true
				members = append(members, member)
			}
		}
		squadMatches := matches(squad.Name)
		anyMatch := squadMatches
		for _, member := range members {
			anyMatch = anyMatch || matches(member.Name)
		}
		if !anyMatch {
			return nil
		}
		var state *string
		switch roster.attention(squad) {
		case 2:
			state = ptr("waiting")
		case 1:
			state = ptr("blocked")
		default:
			var best *OpsMembershipState
			for _, id := range sortedKeys(squad.MemberStates) {
				member := squad.MemberStates[id]
				if member.State == nil {
					continue
				}
				if best == nil || rankLess(member.Rank, best.Rank) {
					copied := member
					best = &copied
				}
			}
			if best != nil {
				state = best.State
			}
		}
		row := OpsTreeRow{Target: squadTarget(squad.RoomID), Title: squad.Name, Depth: depth, State: state, Observation: squad.Observation}
		if squad.Observation == ObservationComplete {
			unique := map[string]bool{}
			for _, id := range squad.Members {
				unique[id] = true
			}
			row.Count = ptr(len(unique))
		}
		rows := []OpsTreeRow{row}
		_, squadDraft := draft.forRoom(&squad.RoomID)
		if expand || squadDraft || w.Expanded[squad.RoomID] || query != "" {
			sortTreeMembers(members, squad.Lead)
			var memberRows []OpsTreeRow
			for _, member := range members {
				membership, ok := squad.MemberStates[member.ID]
				if !ok {
					membership = OpsMembershipState{}
				}
				lead := squad.Lead != nil && *squad.Lead == member.ID
				memberRow := treeMemberRow(member, &squad.RoomID, lead, squad.Observation, &membership)
				memberRow.Depth = depth + 1
				memberRows = append(memberRows, memberRow)
			}
			filter := query
			if squadDraft || squadMatches {
				filter = ""
			}
			rows = append(rows, w.projectMembers(&squad.RoomID, memberRows, filter, expand || query != "", draft)...)
		}
		return rows
	}
	for _, squad := range squads {
		rows = append(rows, squadRows(squad, 0)...)
	}
	if len(hidden) > 0 {
		narrowed := query != ""
		var children []OpsTreeRow
		if expand || w.Visibility.RevealHidden || narrowed {
			for _, squad := range hidden {
				children = append(children, squadRows(squad, 1)...)
			}
		}
		if len(children) > 0 || !narrowed {
			rows = append(rows, OpsTreeRow{Target: OpsTarget{Kind: TargetHidden}, Title: "Hidden", Count: ptr(len(hidden)), Observation: roster.Observation})
			rows = append(rows, children...)
		}
	}
	return rows
}

// rankLess is Option<Rank> order: None first.
func rankLess(a, b *Rank) bool {
	if a == nil || b == nil {
		return a == nil && b != nil
	}
	return a.Less(*b)
}

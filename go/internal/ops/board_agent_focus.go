package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// Resolve an exact membership from the current scope. Expand only its
// ancestors; jumping to Talk must never rearrange another squad, silently
// clear the user's scope or run a plain host program.
func (a *boardApp) focusRows(query string) []OpsTreeRow {
	s := a.snapshot()
	if s == nil {
		return nil
	}
	rows := a.workspace.projectRows(&s.Roster, s.Preferences, query, true, nil)
	shown := rows[:0]
	for _, row := range rows {
		if row.Target.HasRoom && !a.workspace.Visibility.shows(row.Target.Room, s.Preferences) {
			continue
		}
		shown = append(shown, row)
	}
	return shown
}

func (a *boardApp) focusAgent(target OpsTarget, name string, talk bool) bool {
	s := a.snapshot()
	if s == nil || target.Kind != TargetMember || a.loading || a.input != nil || a.isFramed() || !s.Roster.contains(target) {
		return false
	}
	member := s.Roster.Members[target.Identity]
	data := s.Rows[target]
	if member == nil || singleLine(member.Name) != name || data == nil || !Equal(data.Get("id"), target.Identity) || !Equal(data.Get("name"), member.Name) {
		return false
	}
	if _, plain := Str(data.Get("plainProgram")); talk && plain {
		return false
	}
	query := a.workspace.Query
	rows := a.focusRows(query)
	index := func() int {
		for i := range rows {
			if rows[i].Target == target {
				return i
			}
		}
		return -1
	}
	i := index()
	if i < 0 && talk && query != "" {
		query = ""
		rows = a.focusRows(query)
		i = index()
	}
	if i < 0 {
		return false
	}
	a.flow.open = false
	a.flow.echo = nil
	a.flow.heat.hovered = flowRoute{}
	a.selectTab(TabAgents)
	a.workspace.Query = query
	depth := rows[i].Depth
	for j := i - 1; j >= 0 && depth > 0; j-- {
		row := rows[j]
		if row.Target.Kind != TargetMember {
			break
		}
		if row.Depth < depth {
			delete(a.workspace.FoldedMembers, row.Target)
			depth = row.Depth
		}
	}
	a.revealWorkspaceTarget(target)
	a.focus = 0
	a.lastClick = nil
	a.pointerCue = tui.Rect{}
	if talk && a.messageTarget() != nil {
		if a.conversation.screenMode {
			a.toggleScreen()
		}
		a.composeMessage()
	}
	return true
}

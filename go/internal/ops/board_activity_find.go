package ops

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Filtered choices use the same rows, keyboard selection and painted hits
// as Actions. The query belongs to this menu, never to the Agents filter.
type menuFind struct {
	source []boardMenuEntry
	editor tui.Editor
	back   *boardMenu
	search map[string]string
	match  func(text, query string) bool
}

func (m *boardMenu) allowFilter(back *boardMenu) {
	m.find = &menuFind{source: m.entries, back: back, match: matchesQuery}
	m.filterRows()
}

func (m *boardMenu) filterRows() {
	f := m.find
	var prior string
	if m.selected >= 0 && m.selected < len(m.entries) {
		prior = m.entries[m.selected].id
	}
	rows := []boardMenuEntry{}
	q := strings.TrimSpace(f.editor.String())
	m.selected = 0
	exact := false
	for _, row := range f.source {
		text := row.label
		if extra := f.search[row.id]; extra != "" {
			text = extra
		}
		if q != "" && !f.match(text, q) {
			continue
		}
		if row.id != "" && row.id == prior && !exact {
			m.selected = len(rows)
		}
		// A whole name typed out is that agent, not the first that contains it.
		if name, _, _ := strings.Cut(row.label, pickNote); q != "" && name == q {
			m.selected, exact = len(rows), true
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		rows = append(rows, boardMenuEntry{kind: choiceInfo, label: "No match. Backspace to edit."})
	}
	m.entries, m.surface, m.hovered = rows, nil, tui.Rect{}
}

func (a *boardApp) menuFindKey(key tui.KeyEvent) bool {
	m := a.menu
	if m.find == nil || dialogTab(key) {
		return false
	}
	if (key.Code.Kind == tui.KeyHome || key.Code.Kind == tui.KeyEnd) && m.find.editor.String() == "" {
		return false
	}
	switch key.Code.Kind {
	case tui.KeyUp, tui.KeyDown, tui.KeyEnter, tui.KeyPageUp, tui.KeyPageDown:
		return false
	case tui.KeyEsc:
		a.menu = m.find.back
	default:
		f := m.find
		before := f.editor.String()
		f.editor.Key(key, 0xffff, 128)
		if before != f.editor.String() {
			m.filterRows()
		}
	}
	return true
}

// Drill into exceptions without betting on a useful starting cell in a
// large grid. The direction is explicit: the opposite route is independent.
func (a *boardApp) routeRestrictions() {
	s := a.orch.snapshot()
	if a.tab != TabActivity || !a.digestPanels().SideShown() || s == nil || a.orch.failure != nil || a.orch.unavailable || s.sending.routes == nil {
		a.say("No current route report. Refresh before inspecting restrictions.")
		return
	}
	scope := a.senderScope()
	if scope == nil {
		return
	}
	view := scope.scope
	group := a.scopedMembers(s, scope)
	names := make(map[string]string, len(group))
	for _, m := range group {
		names[m.identityID] = singleLine(m.name)
	}
	var pairs []orchPair
	known := 0
	for pair, r := range s.sending.routes {
		if pair.from == pair.to || names[pair.from] == "" || names[pair.to] == "" {
			continue
		}
		known++
		if r.verdict == verdictBlocked || r.verdict == verdictNeedsPerson {
			pairs = append(pairs, pair)
		}
	}
	partial := known < len(group)*(len(group)-1)
	if len(pairs) == 0 {
		if partial {
			a.say("Partial report. No known restrictions in this view.")
		} else {
			a.say("No blocked or approval-only routes in this view.")
		}
		return
	}
	slices.SortFunc(pairs, func(x, y orchPair) int {
		return cmp.Or(cmp.Compare(s.sending.routes[x].verdict, s.sending.routes[y].verdict),
			cmp.Compare(names[x.from], names[y.from]), cmp.Compare(names[x.to], names[y.to]), cmp.Compare(x.from, y.from), cmp.Compare(x.to, y.to))
	})
	title := "Restricted routes"
	if partial {
		title += " · partial"
	}
	menu := &boardMenu{title: title + "  /  " + singleLine(scope.title)}
	search := make(map[string]string, len(pairs))
	for _, pair := range pairs {
		from, to := names[pair.from], names[pair.to]
		mark, _ := routeVerdict(s, pair.from, pair.to)
		reviewed := s.sending.routes[pair].verdict
		id := pair.from + "/" + pair.to
		label := deckCell(mark, 11) + deckCell(from, 17) + " → " + to
		search[id] = mark + " " + from + " " + to + " " + s.document.sourceLabel(s.sending.routes[pair].policy)
		if a.orch.section == sectionMatrix && a.orch.selected != nil && *a.orch.selected == pair.from && a.orch.target != nil && *a.orch.target == pair.to {
			menu.selected = len(menu.entries)
		}
		menu.entries = append(menu.entries, boardMenuEntry{id: id, label: label, kind: choiceAction, discover: func(app *boardApp) {
			if !app.restrictionCurrent(view, pair, from, to, reviewed) {
				app.say("Routes changed. Reopen the restrictions list.")
				return
			}
			app.focusActivity(sectionMatrix)
			app.orch.matrix.scope = &view
			app.showOrderedRoute(pair.from, pair.to, from, to)
		}})
	}
	menu.allowFilter(nil)
	menu.find.search = search
	a.menu = menu
}

func (a *boardApp) restrictionCurrent(scope orchMatrixScope, pair orchPair, from, to string, verdict orchVerdict) bool {
	s := a.orch.snapshot()
	if a.tab != TabActivity || !a.digestPanels().SideShown() || s == nil || a.orch.failure != nil || a.orch.unavailable {
		return false
	}
	choice := a.senderScope()
	if choice == nil || choice.scope != scope {
		return false
	}
	r, ok := s.sending.routes[pair]
	if !ok || r.verdict != verdict {
		return false
	}
	x, y := false, false
	for _, m := range a.scopedMembers(s, choice) {
		x = x || m.identityID == pair.from && singleLine(m.name) == from
		y = y || m.identityID == pair.to && singleLine(m.name) == to
	}
	return x && y
}

func (a *boardApp) routeFinder(sender string, back *boardMenu) {
	state := &a.orch
	snap := state.snapshot()
	if a.tab != TabActivity || state.section != sectionMatrix || snap == nil || state.failure != nil || state.unavailable || snap.sending.routes == nil {
		a.say("Routes unavailable. Refresh before choosing a pair.")
		return
	}
	// Search across squads, within the admitted workspace. The existing
	// scope only changes when both endpoints have been confirmed.
	members := a.scopedMembers(snap, a.allRouteScope())
	if len(members) < 2 {
		a.say("This view needs two agents to look up a route.")
		return
	}
	find := func(id string) int {
		return slices.IndexFunc(members, func(m *orchMember) bool { return m.identityID == id })
	}
	from, to := a.matrixSelected()
	current := ""
	title := "Find route   1/2   From"
	if from != nil {
		current = from.identityID
	}
	var label string
	if sender != "" {
		i := find(sender)
		if i < 0 {
			a.say("The sender is no longer visible.")
			return
		}
		label = singleLine(members[i].name)
		title = "Find route   2/2   " + strings.TrimSpace(deckCell(label, 24)) + " →"
		current = ""
		if to != nil {
			current = to.identityID
		}
	}
	menu := &boardMenu{title: title}
	for _, m := range members {
		id := m.identityID
		if sender == id {
			continue
		}
		name := singleLine(m.name)
		info := sendingWord(m.effective.sending.value)
		if sender != "" {
			mark, _ := routeVerdict(snap, sender, id)
			mode, _, _ := orchReceivingOf(m, a.digestOff())
			info = mark
			if r := snap.sending.route(sender, id); r != nil && r.verdict == verdictAllowed {
				info += " · " + mode
			}
		}
		if id == current {
			menu.selected = len(menu.entries)
		}
		entry := boardMenuEntry{id: id, kind: choiceAction, label: deckCell(name, 24) + "  " + info, discover: func(app *boardApp) {
			if sender == "" {
				app.routeFinder(id, menu)
				return
			}
			app.showOrderedRoute(sender, id, label, name)
		}}
		menu.entries = append(menu.entries, entry)
	}
	menu.allowFilter(back)
	a.menu = menu
}

// A roster refresh between the two choices can move either identity. Look
// both up again in the visible roster before changing selection.
func (a *boardApp) showOrderedRoute(from, to, source, target string) {
	s := &a.orch
	snap := s.snapshot()
	if a.tab != TabActivity || s.section != sectionMatrix || snap == nil || s.failure != nil || s.unavailable || snap.sending.routes == nil || from == to {
		return
	}
	resolve := func(group []*orchMember) (int, int) {
		x, y := -1, -1
		for i, m := range group {
			if m.identityID == from && singleLine(m.name) == source {
				x = i
			}
			if m.identityID == to && singleLine(m.name) == target {
				y = i
			}
		}
		return x, y
	}
	x, y := resolve(a.matrixMembers(snap))
	if x < 0 || y < 0 {
		x, y = resolve(a.scopedMembers(snap, a.allRouteScope()))
		if x < 0 || y < 0 {
			a.say("The agents changed. Choose the route again.")
			return
		}
		s.matrix.scope = &orchMatrixScope{all: true}
	}
	s.matrix.heat = false
	a.matrixSelect(x, y, matrixHeaderNone)
}

func routeVerdict(snap *orchSnapshot, from, to string) (string, clistyle.Role) {
	if r := snap.sending.route(from, to); r != nil {
		switch r.verdict {
		case verdictBlocked:
			return "× blocked", clistyle.RoleBlocked
		case verdictNeedsPerson:
			return "? ask", clistyle.RoleWaiting
		case verdictAllowed:
			if r.grantUntilMS != nil {
				return "✓ grant", clistyle.RoleAccent
			}
			return "✓ allow", clistyle.RoleWorking
		}
	}
	return "—", clistyle.RoleDim
}

func (a *boardApp) paintFindField(b *tui.Buffer, menu *boardMenu) {
	surface := menu.surface
	frame := surface.state.frame
	if menu.find == nil || frame == nil || frame.List == nil {
		return
	}
	box := frame.Query
	if box.IsEmpty() {
		return
	}
	box.Height = 1
	editor := &menu.find.editor
	n := len(menu.entries)
	if n == 1 && menu.entries[0].kind == choiceInfo {
		n = 0
	}
	count := fmt.Sprintf(" %d/%d ", n, len(menu.find.source))
	if box.Width > uint16(len(count)+12) {
		right := tui.NewRect(box.Right()-uint16(len(count)), box.Y, uint16(len(count)), 1)
		tui.PaintLeft(b, right, tui.StyledLine(count, a.role(clistyle.RoleMuted)))
		box.Width -= right.Width
	}
	paintSearchField(b, box, editor.String(), editor, "Find", a.look, nil)
}

// Inspect includes matches that are offscreen on the compact rule card.
func (a *boardApp) inspectReach() {
	s, p := a.orch.snapshot(), a.orch.selectedPlan()
	if !a.orch.onPage(deckRules) || s == nil || p == nil || a.orch.failure != nil || a.orch.unavailable {
		a.say("Select a current rule first.")
		return
	}
	menu := &boardMenu{title: "Rule reach  /  " + singleLine(p.name)}
	for _, rec := range a.ruleReach(s, p) {
		mode, _, _ := orchReceivingOf(rec.m, a.digestOff())
		id, name := rec.m.identityID, rec.m.name
		fields := rec.fields
		if fields == "" {
			fields = "no fields in effect"
		}
		label := singleLine(name) + "   " + mode + "  /  " + fields
		menu.entries = append(menu.entries, boardMenuEntry{label: label, id: id, kind: choiceAction, discover: func(app *boardApp) {
			if snap, plan := app.orch.snapshot(), app.orch.selectedPlan(); snap != nil && plan != nil && p.id == plan.id && app.orch.onPage(deckRules) {
				for _, m := range snap.document.members {
					if m.identityID == id && name == m.name && slices.Contains(m.activePlans, plan.id) {
						app.orchControl(orchControl{kind: controlRecipient, command: id})
						return
					}
				}
			}
			app.say("Rule coverage changed. Inspect again.")
		}})
	}
	if len(menu.entries) == 0 {
		a.say("No active matches. Preview another hour with Alt+← or Alt+→.")
		return
	}
	menu.allowFilter(nil)
	a.menu = menu
}

func (a *boardApp) newJobPicker() {
	s := a.orch.snapshot()
	if !a.orch.onPage(deckJobs) || !a.orch.followNow || a.orch.unavailable || a.orch.failure != nil || s == nil || s.jobs.listed == nil || s.jobs.failed != "" {
		a.say("Return to live Jobs before creating a timer.")
		return
	}
	menu := &boardMenu{title: "New job  /  Choose recipient"}
	rows := a.rows()
	for _, i := range a.activityVisibleRows() {
		row := rows[i]
		if row.Target.Kind != TargetMember || !hasMember(s, &row.Target.Identity) {
			continue
		}
		menu.entries = append(menu.entries, boardMenuEntry{label: singleLine(row.Title), id: row.Target.Identity, kind: choiceAction, discover: func(app *boardApp) {
			snap := app.orch.snapshot()
			if snap == nil || !app.orch.onPage(deckJobs) || !app.orch.followNow || app.orch.failure != nil || app.orch.unavailable || !app.selectRecipient(row.Target) {
				app.say("Recipient changed. Pick again.")
				return
			}
			app.activityJobAction('n')
		}})
	}
	if len(menu.entries) == 0 {
		a.say("No visible job recipient.")
		return
	}
	menu.allowFilter(nil)
	a.menu = menu
}

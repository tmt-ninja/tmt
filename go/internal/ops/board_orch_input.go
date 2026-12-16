package ops

import (
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Activity tab's controls (orchestration/input.rs, route_matrix.rs
// keys): moves through agents, matrix cells, rules and jobs, the deck
// pages, sections and time. Reads are asked by demand, never from input.

// orchKey is matrix_key: Esc on a selected rule or the matrix hands the
// card back to the agent; / picks the matrix's squad.
func (a *boardApp) orchKey(key tui.KeyEvent) bool {
	if a.tab != TabActivity || key.Modifiers != 0 {
		return false
	}
	state := &a.orch
	if key.Code.Kind == tui.KeyEsc && state.onPage(deckRules) && state.selectedPlan() != nil {
		a.orchControl(orchControl{kind: controlSelectSection, section: sectionAgents})
		return true
	}
	if state.section != sectionMatrix {
		return false
	}
	switch {
	case key.Code == tui.CharKey('/'):
		a.matrixScopeMenu()
	case key.Code.Kind == tui.KeyEsc:
		a.orchControl(orchControl{kind: controlSelectSection, section: sectionAgents})
	default:
		return false
	}
	return true
}

// orchBound is a bound action on the Activity tab; false keeps its usual
// meaning.
func (a *boardApp) orchBound(name string, previous bool) bool {
	if a.tab != TabActivity {
		return false
	}
	state := &a.orch
	focus := state.section
	rules, jobs := state.onPage(deckRules), state.onPage(deckJobs)
	moves := name == "Previous" || name == "Next" || name == "First" || name == "Last"
	step := func(at, last int) int {
		switch name {
		case "Previous":
			return max(at-1, 0)
		case "Next":
			return min(at+1, last)
		case "First":
			return 0
		}
		return last
	}
	switch {
	case focus == sectionChart && (name == "Expand" || name == "Fold"):
		d := &a.activityData
		if d.selected < 0 {
			d.selected = a.activityBars() - 1
		}
		if name == "Expand" {
			d.selected = min(a.activityBars()-1, d.selected+1)
		} else {
			d.selected = max(0, d.selected-1)
		}
	case name == "SavingsUnit":
		a.activityData.cost = !a.activityData.cost
	case name == "UsageControls":
		a.openDigestWindow()
	case name == "DeckPrevious" || name == "DeckNext":
		state.turnDeck(name == "DeckNext")
	case name == "OwnerView":
		a.ownerToggle()
	case state.onPage(deckOwner) && a.ownerBound(name):
	case name == "DismissSuggestion":
	case focus == sectionMatrix && (moves || name == "Fold" || name == "Expand"):
		a.matrixMove(name)
	case moves && focus == sectionAgents:
		rows := a.activityVisibleRows()
		at := max(slices.Index(rows, a.selectedIndex()), 0)
		if len(rows) > 0 {
			a.workspaceSelect(rows[step(at, len(rows)-1)])
		}
	case name == "OrchestrationDay":
		state.rangeDays(1)
	case name == "OrchestrationWeek":
		state.rangeDays(7)
	case name == "OrchestrationMonth":
		state.rangeDays(30)
	case name == "OrchestrationPlans":
		state.section, state.deck = sectionDeck, deckRules
	case name == "OrchestrationNow":
		state.now(uint64(time.Now().UnixMilli()))
	case name == "OrchestrationEarlier" || name == "OrchestrationLater":
		state.step(name == "OrchestrationLater")
	case name == "OrchestrationSection":
		a.orchSection(previous)
	case name == "Why" && focus != sectionChart && focus != sectionAgents && !jobs:
		a.openOrchWhy()
	case name == "Why":
		a.workspaceAction("WorkspaceSnapshots")
	case name == "AllowOnce" && focus == sectionMatrix:
		a.matrixAllow()
	case name == "ReleaseHeld" && focus == sectionMatrix && (state.failure != nil || state.unavailable || state.snapshot() == nil || state.snapshot().sending.routes == nil):
		// A failed route read: r reads again.
		state.requested = nil
		a.refreshWanted, a.work.explicit = true, true
	case name == "AllowOnce" || name == "FocusHour" || name == "EndFocus" || name == "ReleaseHeld" && focus == sectionMatrix || name == "PlanToggle" && rules:
		a.orchRequest(name)
	case jobs && name == "PlanOnly":
		a.openActivityJob()
	case jobs && (name == "JobPause" || name == "PlanToggle"):
		a.activityJobAction('p')
	case jobs && (name == "JobRun" || name == "ReleaseHeld"):
		a.activityJobAction('x')
	case jobs && name == "JobNew":
		a.activityJobAction('n')
	case jobs && name == "OrchestrationEdit":
		a.activityJobAction('E')
	case name == "PlanOnly" && rules && state.onEnded:
		state.endedOpen = !state.endedOpen
	case (name == "PlanOnly" || name == "OrchestrationEdit") && focus == sectionMatrix:
		a.matrixEdit()
	case (name == "PlanOnly" || name == "OrchestrationEdit") && rules:
		a.activityPlanOpen(false)
	case name == "JobNew" && rules:
		a.activityPlanOpen(true)
	case (name == "Fold" || name == "Expand") && focus != sectionChart:
		state.step(name == "Expand")
	case moves && jobs:
		snapshot := state.snapshot()
		if snapshot == nil || snapshot.jobs.listed == nil {
			return true
		}
		rows := snapshot.jobs.listed.rows
		at := max(slices.IndexFunc(rows, func(job cronJobRow) bool { return state.job != nil && job.jobID == *state.job }), 0)
		a.orchControl(orchControl{kind: controlJob, index: step(at, len(rows)-1)})
	case moves && rules:
		rows := state.ruleRows()
		at := 0
		if selected := state.selectedRuleRow(); selected != nil {
			at = max(slices.Index(rows, *selected), 0)
		}
		if len(rows) == 0 {
			return true
		}
		row := rows[step(at, len(rows)-1)]
		if row.isEnded {
			a.orchControl(orchControl{kind: controlEndedRow})
		} else {
			a.orchControl(orchControl{kind: controlPlan, index: row.plan})
		}
	case moves:
	default:
		return false
	}
	return true
}

// Keep the selection even when its last day was idle.
func (a *boardApp) activityVisibleRows() []int {
	all := a.rows()
	if len(all) == 0 {
		return nil
	}
	p := &a.activityData.projection
	if a.tab == TabActivity && p.visible != nil {
		return p.visible
	}
	var rows []int
	for i, row := range all {
		if row.Target.Kind == TargetMember && (a.workspace.Selected == nil || row.Target != *a.workspace.Selected) && a.activityData.window == a.digestWindow && !a.activityData.failed {
			id := row.Target.Identity
			if a.activityData.unavailable[id] {
				continue
			}
			points := a.activityData.rows[id]
			n := 1
			if !a.digestMatches() {
				n = a.activityBars()
			} else if a.digestWindow == DigestDay {
				n = 24
			}
			if len(points) >= n && !slices.ContainsFunc(points[len(points)-n:], func(p historySlice) bool { return !p.complete || p.inputTokens != 0 || p.outputTokens != 0 }) {
				continue
			}
		}
		rows = append(rows, i)
	}
	if a.tab == TabActivity {
		p.visible = rows
	}
	return rows
}

func (a *boardApp) orchSection(previous bool) {
	sections := a.activityFocusable()
	if len(sections) == 0 {
		return
	}
	at := max(slices.Index(sections, a.orch.section), 0)
	step := 1
	if previous {
		step = len(sections) - 1
	}
	a.orch.section = sections[(at+step)%len(sections)]
}

// turnDeck is [ or ]: the previous or next page, stopping at the ends.
func (s *orchState) turnDeck(later bool) bool {
	pages := s.deckPages()
	at := max(slices.Index(pages, s.deck), 0)
	next := max(at-1, 0)
	if later {
		next = min(at+1, len(pages)-1)
	}
	if next < 0 || next >= len(pages) {
		return false
	}
	moved := pages[next] != s.deck
	s.deck = pages[next]
	return moved
}

func (a *boardApp) orchMouse(event tui.MouseEvent) bool {
	if a.tab != TabActivity || !left(event, tui.MouseDown) {
		return false
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	for _, hit := range a.orch.hits {
		if hit.area.Contains(at) {
			a.orchControl(hit.control)
			return true
		}
	}
	return false
}

func (a *boardApp) orchControl(control orchControl) {
	if a.tab != TabActivity {
		return
	}
	state := &a.orch
	switch control.kind {
	case controlDigestWindow:
		a.openDigestWindow()
	case controlMatrixCell:
		a.matrixSelect(control.row, control.col, control.header)
	case controlSelectSection:
		state.section = control.section
	case controlEndedRow:
		state.section, state.deck, state.onEnded = sectionDeck, deckRules, true
	case controlJob:
		if snapshot := state.snapshot(); snapshot != nil && snapshot.jobs.listed != nil && control.index < len(snapshot.jobs.listed.rows) {
			job := snapshot.jobs.listed.rows[control.index].jobID
			state.section, state.deck, state.job = sectionDeck, deckJobs, &job
		}
	case controlOwnerChoose, controlOwnerCard, controlOwnerApply, controlOwnerDismiss:
		a.ownerControl(control)
	case controlPlan:
		state.onEnded = false
		state.section, state.deck = sectionDeck, deckRules
		state.planSelection = nil
		if snapshot := state.snapshot(); snapshot != nil && control.index < len(snapshot.document.plans) {
			state.planSelection = orchOptText(Path(snapshot.document.plans[control.index], "id"))
		}
	}
}

// matrixMove walks the matrix: past the first column the sender header,
// above the first row the recipient header.
func (a *boardApp) matrixMove(name string) {
	snapshot := a.orch.snapshot()
	from, to := a.matrixSelected()
	if snapshot == nil || from == nil {
		return
	}
	visible := a.matrixMembers(snapshot)
	last := max(len(visible)-1, 0)
	index := func(id string) int {
		return max(slices.IndexFunc(visible, func(m *orchMember) bool { return m.identityID == id }), 0)
	}
	r, c, header := index(from.identityID), index(to.identityID), a.orch.matrix.header
	if a.orch.matrix.narrow {
		header = matrixHeaderNone
		switch name {
		case "Fold":
			r = max(r-1, 0)
		case "Expand":
			r = min(r+1, last)
		case "Previous":
			c = max(c-1, 0)
		case "Next":
			c = min(c+1, last)
		case "First":
			c = 0
		case "Last":
			c = last
		}
	} else {
		switch {
		case name == "Fold" && c == 0:
			header = matrixHeaderSender
		case name == "Fold":
			c--
		case name == "Expand" && header == matrixHeaderSender:
			c, header = 0, matrixHeaderNone
		case name == "Expand":
			c = min(c+1, last)
		case name == "Previous" && r == 0:
			header = matrixHeaderRecipient
		case name == "Previous":
			r--
		case name == "Next" && header == matrixHeaderRecipient:
			r, header = 0, matrixHeaderNone
		case name == "Next":
			r = min(r+1, last)
		case name == "First":
			r = 0
		case name == "Last":
			r = last
		}
	}
	a.matrixSelect(r, c, header)
}

func (a *boardApp) matrixSelect(row, column int, header orchHeader) {
	snapshot := a.orch.snapshot()
	if snapshot == nil {
		return
	}
	visible := a.matrixMembers(snapshot)
	if row >= len(visible) || column >= len(visible) {
		return
	}
	from, to := visible[row].identityID, visible[column].identityID
	a.orch.section = sectionMatrix
	a.orch.selected, a.orch.target = &from, &to
	a.orch.matrix.header = header
}

// matrixScopeMenu opens "Show routes for" over the squads and Leads.
func (a *boardApp) matrixScopeMenu() {
	options := a.matrixScopes()
	current := a.matrixScope()
	selected := 0
	var entries []boardMenuEntry
	for i, option := range options {
		if current != nil && option.scope == current.scope {
			selected = i
		}
		key := ""
		if i < 9 {
			key = string(rune('1' + i))
		}
		entries = append(entries, boardMenuEntry{key: key, label: option.title, kind: choiceAction, id: "matrix-scope:" + option.scope.room})
	}
	a.menu = &boardMenu{title: "Show routes for", entries: entries, selected: selected}
}

func (a *boardApp) matrixPick(scope orchMatrixScope) {
	if !slices.ContainsFunc(a.matrixScopes(), func(option orchScopeChoice) bool { return option.scope == scope }) {
		a.say("That route view is unavailable.")
		return
	}
	a.orch.matrix.scope = &scope
	a.orch.matrix.header = matrixHeaderNone
}

package ops

import (
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Activity composition (activity_tab.rs). Digest and Orchestration supply
// already-held data.

// activityLayout is every area the Activity tab draws at one size. Paint,
// hit testing and the focusable set all read this one value.
type activityLayout struct {
	rows paneBoundary
	// band is the summary band with the usage chart.
	band tui.Rect
	// budgets is the strip under the band.
	budgets tui.Rect
	agents  tui.Rect
	// divider is between the agents and the right column, in two columns.
	divider tui.Rect
	matrix  tui.Rect
	// context is the behaviour card, never focused.
	context tui.Rect
	// deck is one page at a time: Rules, Jobs or the Digest owner.
	deck tui.Rect
}

const (
	// activityTwoColumns: the two-column layout starts here.
	activityTwoColumns = 120
	// activityBandsInColumn: from here the bands move into a left column
	// of activityBandsColumn (#7253).
	activityBandsInColumn = 180
	activityBandsColumn   = 100
)

func activityContextRows(width uint16) uint16 {
	if width >= activityBandsInColumn {
		return 5
	}
	return 4
}

func takeTop(area *tui.Rect, height uint16) tui.Rect {
	height = min(height, area.Height)
	top := tui.NewRect(area.X, area.Y, area.Width, height)
	area.Y += height
	area.Height -= height
	return top
}

// activityLayoutFor is the areas of area with focus focused. The right
// column runs top to bottom: the matrix, the deck, and the behaviour card
// in the rest (#7253).
func (a *boardApp) activityLayoutFor(area tui.Rect, focus orchSection, matrixRows uint16) activityLayout {
	matrixHeight := matrixRows + 3
	leftWidth := func(width uint16) uint16 { return min(max(width*2/5, 48), width/2) }
	var layout activityLayout
	policy := a.digestPanels()
	var columns tui.Rect
	if !policy.Shown(DigestList) || !policy.SideShown() {
		bands := a.activityBands(area)
		layout.band, layout.budgets = bands[0], bands[1]
		if !policy.SideShown() {
			layout.agents = bands[2]
			return layout
		}
		columns = bands[2]
	} else if area.Width >= activityBandsInColumn {
		width := a.resize.size("digest-columns", area.Width-3, activityBandsColumn, 48, conversationMinColumn)
		bands := a.activityBands(tui.NewRect(area.X, area.Y, width, area.Height))
		layout.band, layout.budgets, layout.agents = bands[0], bands[1], bands[2]
		columns = area
	} else {
		bands := a.activityBands(area)
		layout.band, layout.budgets = bands[0], bands[1]
		body := bands[2]
		if body.Width < activityTwoColumns {
			return activityStacked(layout, body, focus)
		}
		layout.agents = tui.NewRect(body.X, body.Y, a.resize.size("digest-columns", body.Width-3, leftWidth(body.Width), 48, conversationMinColumn), body.Height)
		columns = body
	}
	right := columns
	if policy.Shown(DigestList) {
		layout.divider = tui.NewRect(columns.X+layout.agents.Width+1, columns.Y, 1, columns.Height)
		x := layout.divider.X + 2
		right = tui.NewRect(x, columns.Y, max(columns.X+columns.Width, x)-x, columns.Height)
	}
	context := activityContextRows(columns.Width)
	// The deck keeps its heading and three rows, five while focused; the
	// matrix scrolls and shrinks first.
	deck := uint16(4)
	if focus == sectionDeck {
		deck = 6
	}
	room := right.Height - min(right.Height, context+2+deck)
	// The title and column headings alone look empty on a short split
	// screen. Once routes arrive, leave room for at least one sender.
	minimum := uint16(2)
	if snapshot := a.orch.snapshot(); snapshot != nil && snapshot.sending.routes != nil {
		minimum++
		if a.digestOff() {
			minimum++
		}
		if a.orch.failure != nil || a.orch.unavailable {
			minimum++
		}
	}
	height := min(matrixHeight, max(room, minimum))
	if !layout.divider.IsEmpty() {
		total := satSub16(right.Height, context+2)
		height = a.resize.size("digest-rows", total, height, minimum, deck)
		if total >= height+deck {
			layout.rows = paneBoundary{"digest-rows", tui.NewRect(right.X, right.Y+height+1, right.Width, 1), height, total, minimum, total - deck}
			if _, adjusted := a.resize.ratio("digest-rows"); adjusted {
				deck = total - height
			}
		}
	}
	layout.matrix = takeTop(&right, height)
	takeTop(&right, 1)
	layout.deck = takeTop(&right, deck)
	takeTop(&right, 1)
	layout.context = right
	return layout
}

// activityStacked places Agents, the matrix and the deck under the bands
// (#7256): the focused area opens; closed neighbours share one heading row.
func activityStacked(layout activityLayout, body tui.Rect, focus orchSection) activityLayout {
	focused := focus
	if focus == sectionChart {
		focused = sectionAgents
	}
	context := uint16(0)
	switch {
	case body.Height >= 12:
		context = 4
	case body.Height >= 8:
		context = 3
	}
	order := []orchSection{sectionAgents, sectionMatrix, sectionDeck}
	at := max(slices.Index(order, focused), 0)
	before, after := order[:at], order[at+1:]
	gapBefore, gapAfter, headings := uint16(0), uint16(0), uint16(0)
	if len(before) > 0 {
		gapBefore, headings = 1, headings+1
	}
	if len(after) > 0 {
		headings++
		if context > 0 {
			gapAfter = 1
		}
	}
	open := body.Height - min(body.Height, headings+gapBefore+gapAfter+context)
	type placed struct {
		section orchSection
		rect    tui.Rect
	}
	var areas []placed
	closedRow := func(sections []orchSection) {
		if len(sections) == 0 {
			return
		}
		row := takeTop(&body, 1)
		width := row.Width / uint16(len(sections))
		for index, section := range sections {
			x := row.X + uint16(index)*width
			w := max(width, 1) - 1
			if index+1 == len(sections) {
				w = row.X + row.Width - x
			}
			areas = append(areas, placed{section, tui.NewRect(x, row.Y, w, 1)})
		}
	}
	closedRow(before)
	takeTop(&body, gapBefore)
	areas = append(areas, placed{focused, takeTop(&body, open)})
	closedRow(after)
	takeTop(&body, gapAfter)
	layout.context = takeTop(&body, context)
	for _, area := range areas {
		switch area.section {
		case sectionAgents:
			layout.agents = area.rect
		case sectionMatrix:
			layout.matrix = area.rect
		default:
			layout.deck = area.rect
		}
	}
	return layout
}

// activityLayout is what the coming frame draws, at the focused area.
func (a *boardApp) activityLayout(area tui.Rect) activityLayout {
	return a.activityLayoutFor(area, a.orch.section, a.matrixRows())
}

// activityDrawn is whether section is drawn with room when focused.
func (a *boardApp) activityDrawn(area tui.Rect, section orchSection) bool {
	layout := a.activityLayoutFor(area, section, a.matrixRows())
	switch section {
	case sectionChart:
		return activityCharted(layout.band)
	case sectionAgents:
		return layout.agents.Height >= 2
	case sectionMatrix:
		return layout.matrix.Height >= 2
	}
	return layout.deck.Height >= 2
}

// activityFocusable are the areas drawn at the coming frame's size, in Tab
// order; before the first frame, every one.
func (a *boardApp) activityFocusable() []orchSection {
	if a.screen.IsEmpty() {
		return slices.Clone(orchSectionOrder)
	}
	area := a.workspaceBody(a.screen)
	return slices.DeleteFunc(slices.Clone(orchSectionOrder), func(section orchSection) bool { return !a.activityDrawn(area, section) })
}

// keepActivityFocusDrawn moves focus off an area no longer drawn to the
// nearest drawn one, forward first.
func (a *boardApp) keepActivityFocusDrawn() {
	if a.tab != TabActivity {
		return
	}
	focusable := a.activityFocusable()
	if slices.Contains(focusable, a.orch.section) {
		return
	}
	at := max(slices.Index(orchSectionOrder, a.orch.section), 0)
	candidates := slices.Clone(orchSectionOrder[at:])
	for i := at - 1; i >= 0; i-- {
		candidates = append(candidates, orchSectionOrder[i])
	}
	for _, section := range candidates {
		if slices.Contains(focusable, section) {
			a.orch.section = section
			return
		}
	}
}

// activityDivider is the x of the column divider, when it meets the rule
// above the body.
func (a *boardApp) activityDivider(area tui.Rect) (uint16, bool) {
	divider := a.activityLayout(area).divider
	return divider.X, !divider.IsEmpty() && divider.Y == area.Y
}

func activitySectionShown(policy Panels, section orchSection) bool {
	switch section {
	case sectionChart:
		return policy.Shown(DigestChart)
	case sectionAgents:
		return policy.Shown(DigestList)
	default:
		return policy.SideShown()
	}
}

func (a *boardApp) renderActivity(buffer *tui.Buffer, area tui.Rect) {
	policy := a.digestPanels()
	if a.panels == nil && !activitySectionShown(policy, a.orch.section) {
		a.keepActivityFocusDrawn()
	}
	layout := a.activityLayout(area)
	if !layout.divider.IsEmpty() {
		a.resize.record(layout.rows)
		total := area.Width - 3
		a.resize.record(paneBoundary{"digest-columns", layout.divider, layout.agents.Width, total, 48, satSub16(total, conversationMinColumn)})
	}
	a.orch.invalidate()
	a.paintActivitySummary(buffer, layout)
	a.paintActivityAgents(buffer, layout.agents)
	style := a.role(clistyle.RoleDim)
	for y := layout.divider.Y; y < layout.divider.Y+layout.divider.Height; y++ {
		if cell := buffer.At(layout.divider.X, y); cell != nil {
			cell.SetSymbol("│")
			cell.SetStyle(style)
		}
	}
	a.paintRouteMatrix(buffer, layout.matrix, area.Width < 100)
	a.paintOrchContext(buffer, layout.context)
	a.paintOrchDeck(buffer, layout.deck)
	heading := func(area tui.Rect) tui.Rect { return tui.NewRect(area.X, area.Y, area.Width, min(area.Height, 1)) }
	band := layout.band
	band.Y++
	band.Height = max(band.Height, 1) - 1
	for _, hit := range []struct {
		area    tui.Rect
		section orchSection
	}{{band, sectionChart}, {heading(layout.agents), sectionAgents}, {heading(layout.matrix), sectionMatrix}, {heading(layout.deck), sectionDeck}} {
		if !hit.area.IsEmpty() && activitySectionShown(policy, hit.section) {
			a.orch.addHit(hit.area, orchControl{kind: controlSelectSection, section: hit.section})
		}
	}
}

// workspaceBody is the body rows of a screen-sized frame.
func (a *boardApp) workspaceBody(screen tui.Rect) tui.Rect {
	_, _, body, _ := workspaceBands(screen)
	if a.instruments(screen) {
		takeTop(&body, 5)
	}
	return body
}

// selectTab shows tab, keeping the selection of the one left; Activity
// first opens on all agents.
func (a *boardApp) selectTab(tab OpsTab) {
	if a.tab == tab {
		return
	}
	a.resize.clear()
	a.returnToActivity = false
	destination := a.tabAnchors[tab]
	a.tabAnchors[tab] = nil
	if tab == TabActivity && destination == nil {
		destination = &OpsTarget{Kind: TargetDigestAll}
	}
	a.tabAnchors[a.tab] = a.workspace.Selected
	a.workspace.Selected = destination
	a.tab = tab
}

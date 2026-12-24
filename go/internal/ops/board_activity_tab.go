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
	rows                                               paneBoundary
	nav, tools, related                                tui.Rect
	metrics, routes, timeline, patterns, pairs, impact tui.Rect
	balance, savings                                   tui.Rect
	// band is the policy clock, or the summary in Savings.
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

const activityTwoColumns = 110

func takeTop(area *tui.Rect, height uint16) tui.Rect {
	height = min(height, area.Height)
	top := tui.NewRect(area.X, area.Y, area.Width, height)
	area.Y += height
	area.Height -= height
	return top
}

// Routing owns the default canvas. Usage and its allowance strip are an
// explicit destination, so no chart squeezes the schedule out of a short window.
func (a *boardApp) activityLayoutFor(area tui.Rect, focus orchSection, matrixRows uint16) activityLayout {
	var l activityLayout
	policy := a.digestPanels()
	// The top tiles swap between delivery and spend. Keep the
	// entire keyboard and mouse rail at the same address.
	if !a.instruments(a.screen) && (a.instrumentSpace(a.screen) || a.screen.Height >= 36 && area.Width >= 88) && area.Height >= 10 {
		l.metrics = takeTop(&area, max(5, a.heroHeight(area)))
	}
	l.nav = takeTop(&area, 1)
	if focus == sectionChart && a.impactAvailable() && !a.orch.showUsage {
		if a.orch.trialMinutes == 0 && area.Width >= 56 {
			if l.metrics.Height > 5 {
				// The head already leads with the savings.
			} else if !l.metrics.IsEmpty() {
				l.savings, l.metrics = l.metrics, tui.Rect{}
			} else if area.Height >= 17 {
				// Put controls first when there is no dashboard above the tabs.
				l.band = takeTop(&area, 1)
				l.savings = takeTop(&area, 5)
			}
		}
		if l.band.IsEmpty() {
			l.band = takeTop(&area, min(uint16(3), max(1, area.Height/4)))
		}
		if area.Width >= 110 && area.Height >= 10 && policy.SideShown() {
			left := a.resize.size("digest-columns", area.Width-3, min(uint16(92), area.Width-53), 48, 50)
			l.agents = tui.NewRect(area.X, area.Y, left, area.Height)
			l.divider = tui.NewRect(l.agents.Right()+1, area.Y, 1, area.Height)
			aside := tui.NewRect(l.agents.Right()+3, area.Y, area.Width-left-3, area.Height)
			if aside.Height >= 19 {
				total := aside.Height - 1
				height := a.resize.size("digest-rows", total, 12, 6, 6)
				l.impact = takeTop(&aside, height)
				l.rows = paneBoundary{"digest-rows", takeTop(&aside, 1), height, total, 6, total - 6}
			} else {
				l.impact = takeTop(&aside, min(uint16(12), aside.Height))
			}
			if aside.Height >= 6 {
				if a.orch.trialMinutes == 0 {
					l.balance = aside
				} else {
					l.routes = aside
				}
			}
		} else {
			if area.Height >= 9 {
				h := min(uint16(6), area.Height/2)
				l.impact = tui.NewRect(area.X, area.Bottom()-h, area.Width, h)
				area.Height -= h
			}
			l.agents = area
		}
		return l
	}
	if focus == sectionChart && (policy.Shown(DigestChart) || policy.Shown(DigestSubscriptions)) {
		bands := a.activityBands(area)
		l.band, l.budgets = bands[0], bands[1]
		if policy.Shown(DigestList) {
			l.agents = bands[2]
			if policy.SideShown() && area.Width >= 136 && l.agents.Height >= 9 {
				l.agents.Width = a.resize.size("digest-columns", area.Width-3, min(uint16(90), area.Width-53), 48, 50)
				l.divider = tui.NewRect(l.agents.Right()+1, l.agents.Y, 1, l.agents.Height)
				aside := tui.NewRect(l.agents.Right()+3, l.agents.Y, area.Width-l.agents.Width-3, l.agents.Height)
				l.impact = takeTop(&aside, min(12, aside.Height))
				if aside.Height >= 6 {
					l.routes = aside
				}
			}
		}
		return l
	}
	if area.Height >= 10 {
		l.band = takeTop(&area, 2)
	}
	if area.Height >= 6 {
		l.tools = tui.NewRect(area.X, area.Bottom()-1, area.Width, 1)
		area.Height--
	}
	if !policy.SideShown() {
		l.agents = area
		return l
	}
	if focus == sectionDeck && policy.Shown(DigestList) {
		// The selected page owns the primary column. No roster under the
		// schedule, including when Digest's optional list is disabled.
		if area.Width >= activityTwoColumns {
			total := area.Width - 3
			left := a.resize.size("digest-columns", total, min(73, max(48, area.Width*2/5)), 48, 50)
			l.deck = tui.NewRect(area.X, area.Y, left, area.Height)
			l.divider = tui.NewRect(l.deck.Right()+1, area.Y, 1, area.Height)
			l.context = tui.NewRect(l.deck.Right()+3, area.Y, total-left, area.Height)
		} else {
			h := min(uint16(10), area.Height/2)
			l.deck = takeTop(&area, area.Height-h)
			l.context = area
		}
		return l
	}
	if !policy.Shown(DigestList) {
		// Both side surfaces remain reachable with the roster hidden.
		height := min(matrixRows+4, area.Height/2)
		if focus == sectionDeck {
			height = min(height, 5)
		}
		l.matrix = takeTop(&area, height)
		l.context = takeTop(&area, min(6, area.Height/2))
		l.deck = area
		return l
	}
	if focus == sectionMatrix {
		info := min(uint16(6), area.Height/3)
		if area.Height >= matrixRows+19 && area.Width >= 100 {
			l.matrix = takeTop(&area, matrixRows+5)
			left := area
			left.Width = area.Width/2 - 1
			l.context = takeTop(&left, min(uint16(8), left.Height/2))
			if left.Height >= 6 {
				l.timeline = left
			}
			l.routes = tui.NewRect(left.Right()+2, area.Y, area.Width-left.Width-2, area.Height)
		} else {
			l.matrix = takeTop(&area, area.Height-info)
			l.context = area
		}
		return l
	}
	// A narrow window shows a complete roster or schedule instead of
	// truncating every pane. The selected recipient stays in context.
	right := area
	if area.Width >= activityTwoColumns {
		total := area.Width - 3
		left := a.resize.size("digest-columns", total, min(73, max(48, area.Width*2/5)), 48, 50)
		l.agents = tui.NewRect(area.X, area.Y, left, area.Height)
		l.divider = tui.NewRect(l.agents.Right()+1, area.Y, 1, area.Height)
		right.X += left + 3
		right.Width = total - left
	} else if focus == sectionAgents {
		info := min(uint16(9), area.Height/3)
		l.agents = takeTop(&area, area.Height-info)
		l.context = area
		return l
	}
	// Keep the same edge as the selected rule changes. The divider
	// adjusts the schedule and the live explanation together.
	total := satSub16(right.Height, 1)
	info := min(uint16(10), total/2)
	if focus == sectionAgents && total < 36 {
		// A short window gives the rows to the heat map.
		info = min(info, 7)
	}
	if total >= 11 {
		info = a.resize.size("digest-rows", total, info, 4, 6)
		l.rows = paneBoundary{"digest-rows", tui.NewRect(right.X, right.Y+info, right.Width, 1), info, total, 4, total - 6}
	}
	l.context = takeTop(&right, info)
	takeTop(&right, 1)
	l.deck = right
	return l
}

// activityLayout is what the coming frame draws, at the focused area.
func (a *boardApp) activityLayout(area tui.Rect) activityLayout {
	l := a.activityLayoutFor(area, a.orch.section, a.matrixRows())
	if a.orch.section == sectionMatrix || a.orch.section == sectionChart || !a.digestPanels().SideShown() {
		return l
	}
	if a.orch.section == sectionDeck {
		if a.digestPanels().Shown(DigestList) {
			a.splitSchedule(&l)
		}
		return l
	}
	if !l.agents.IsEmpty() && l.agents.Height >= 12 {
		roster := min(len(a.activityVisibleRows())+4, int(l.agents.Height))
		if roster+7 <= int(l.agents.Height) {
			l.routes = l.agents
			l.agents = takeTop(&l.routes, uint16(roster))
		}
	}
	snap := a.orch.snapshot()
	if snap == nil || l.deck.Width < 42 {
		return l
	}
	deck := &l.deck
	// Keep populated pages usable before spending space on the shortcuts.
	floor := 6
	switch a.orch.deck {
	case deckRules:
		floor = max(8, 1+4*len(a.orch.ruleRows()))
		if a.orch.section == sectionAgents {
			// Three rows a rule, so that the heat map under them stays large.
			floor = max(8, min(floor, 2+3*len(a.orch.ruleRows())))
		}
		if a.orch.section != sectionAgents && int(deck.Height) >= 1+6*len(a.orch.ruleRows()) {
			floor = max(8, 1+6*len(a.orch.ruleRows()))
		}
	case deckJobs:
		if snap.jobs.listed != nil {
			floor = max(5, 3+len(snap.jobs.listed.rows))
		}
	case deckOwner:
		if snap.owner != nil && snap.owner.Owner != nil {
			return l
		}
	}
	shortcuts := floor + 7
	if a.orch.section == sectionAgents {
		// The heat map comes before the shortcuts, which Rules has too.
		shortcuts += 9
	}
	if int(deck.Height) >= shortcuts && a.liveRules() && a.digestPanels().Shown(DigestList) {
		n := uint16(7)
		if deck.Width < 82 {
			n = 6
		}
		l.patterns = tui.NewRect(deck.X, deck.Bottom()-n, deck.Width, n)
		deck.Height -= n
	}
	if int(deck.Height) >= floor+6 {
		rest := *deck
		*deck = takeTop(&rest, uint16(floor))
		l.timeline = rest
	}
	return l
}

// activityDrawn is whether section is drawn with room when focused.
func (a *boardApp) activityDrawn(area tui.Rect, section orchSection) bool {
	layout := a.activityLayoutFor(area, section, a.matrixRows())
	switch section {
	case sectionChart:
		return !layout.band.IsEmpty() && activitySectionShown(a.digestPanels(), sectionChart)
	case sectionAgents:
		return layout.agents.Height >= 2
	case sectionMatrix:
		return layout.matrix.Height >= 2
	}
	return layout.deck.Height >= 2
}

// A page has a fixed shortcut even when another panel is hidden.
// The same order drives pointer targets, the tab ring and direct keys.
type activityPage struct {
	section orchSection
	title   string
	key     string
}

func (p activityPage) current(s *orchState) bool {
	return s.section == p.section && (s.section != sectionDeck || p.title == s.deck.title())
}

func (a *boardApp) activityFocusable() []activityPage {
	area := a.workspaceBody(a.screen)
	var pages []activityPage
	add := func(section orchSection, title, key string) {
		if activitySectionShown(a.digestPanels(), section) && (a.screen.IsEmpty() || a.activityDrawn(area, section)) {
			pages = append(pages, activityPage{section, title, key})
		}
	}
	add(sectionAgents, "People", "P")
	add(sectionMatrix, "Routes", "M")
	for _, d := range orchDeckOrder {
		add(sectionDeck, d.title(), [...]string{deckRules: "R", deckJobs: "J", deckOwner: "O"}[d])
	}
	add(sectionChart, "Savings", "S")
	return pages
}

// keepActivityFocusDrawn moves focus off an area no longer drawn to the
// nearest drawn one, forward first.
func (a *boardApp) keepActivityFocusDrawn() {
	if a.tab != TabActivity {
		return
	}
	focusable := make([]orchSection, 0, 6)
	for _, p := range a.activityFocusable() {
		focusable = append(focusable, p.section)
	}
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
		return policy.Shown(DigestChart) || policy.Shown(DigestSubscriptions)
	case sectionAgents:
		return policy.Shown(DigestList)
	default:
		return policy.SideShown()
	}
}

func (a *boardApp) renderActivity(buffer *tui.Buffer, area tui.Rect) {
	policy := a.digestPanels()
	if !activitySectionShown(policy, a.orch.section) {
		a.keepActivityFocusDrawn()
	}
	layout := a.activityLayout(area)
	if !layout.rows.hit.IsEmpty() {
		a.resize.record(layout.rows)
		tui.PaintLeft(buffer, layout.rows.hit, tui.StyledLine(plainRule("", int(layout.rows.hit.Width)), a.role(clistyle.RoleDim)))
	}
	if !layout.divider.IsEmpty() {
		total := area.Width - 3
		a.resize.record(paneBoundary{"digest-columns", layout.divider, layout.divider.X - area.X - 1, total, 48, satSub16(total, 50)})
	}
	a.orch.invalidate()
	a.orch.painted = a.dispatchSelection()
	a.paintDispatchNav(buffer, layout.nav)
	a.pulse.activity.divider = layout.divider
	if policy.Shown(DigestList) {
		a.rows()
	}
	if snap := a.orch.snapshot(); snap != nil && a.orch.followNow && !a.orch.matrix.heat && a.orch.section != sectionDeck {
		if layout.timeline.Height >= 11 {
			layout.pairs = layout.timeline
			layout.timeline = takeTop(&layout.pairs, min(10, layout.timeline.Height-5))
		} else if layout.routes.Height >= 14 && a.orch.section != sectionMatrix {
			layout.pairs = layout.routes
			layout.routes = takeTop(&layout.pairs, layout.routes.Height-min(8, layout.routes.Height/2))
		}
	}
	if a.orch.section == sectionAgents && a.orch.followNow {
		// People leads with the traffic: the heat map beside the roster and
		// the busiest pairs under it. Who may send what is on Routes, the
		// day's shifts on Rules.
		if layout.timeline.Height+layout.pairs.Height >= 6 && layout.deck.Width >= 56 {
			if layout.pairs.Y != layout.timeline.Bottom() {
				layout.pairs = layout.timeline
			} else {
				layout.pairs.Y, layout.pairs.Height = layout.timeline.Y, layout.timeline.Height+layout.pairs.Height
			}
			layout.timeline = tui.Rect{}
			a.paintHotPairs(buffer, layout.routes, false)
			layout.routes = tui.Rect{}
		}
	}
	a.paintSenderList(buffer, layout.routes)
	if layout.pairs.Height >= 6 && layout.pairs.Width >= 56 {
		a.paintTalkHeat(buffer, layout.pairs)
	} else {
		a.paintHotPairs(buffer, layout.pairs, false)
	}
	if a.orch.onPage(deckJobs) {
		a.paintJobHistory(buffer, layout.timeline)
	} else {
		a.paintShiftPreview(buffer, layout.timeline)
	}
	a.paintPatterns(buffer, layout.patterns)
	if layout.metrics.Height > 5 {
		a.paintActivityHero(buffer, layout.metrics)
	} else {
		a.paintRoutingMetrics(buffer, layout.metrics)
	}
	if a.showImpact() {
		a.paintSettlements(buffer, layout)
	} else if a.orch.section == sectionChart {
		a.paintActivitySummary(buffer, layout)
		a.paintActivityAgents(buffer, layout.agents)
		a.paintImpact(buffer, layout.impact)
	} else {
		a.paintPolicyClock(buffer, layout.band)
		if layout.metrics.IsEmpty() && layout.band.Height >= 2 {
			a.paintRoutingMetrics(buffer, matrixRow(layout.band, 1))
		}
		a.paintRecipients(buffer, layout.agents)
		a.paintDispatchTools(buffer, layout.tools)
	}
	style := a.role(clistyle.RoleDim)
	for y := layout.divider.Y; y < layout.divider.Y+layout.divider.Height; y++ {
		if cell := buffer.At(layout.divider.X, y); cell != nil {
			cell.SetSymbol("│")
			cell.SetStyle(style)
		}
	}
	if !layout.matrix.IsEmpty() {
		if a.orch.matrix.heat && a.orch.section == sectionMatrix {
			// Keep the selected direction in sight below the ranking. Leave
			// room for at least a header, a column key and four matrix rows.
			region := layout.matrix
			a.orch.matrix.narrow = area.Width < 100
			if region.Height >= 11 {
				_, pairs, index := a.hotPairs()
				if index >= 0 {
					h := min(max(4, len(pairs)+2), int(region.Height)*2/5)
					a.paintHotPairs(buffer, takeTop(&region, uint16(h)), true)
					a.paintRouteMatrix(buffer, region, area.Width < 100)
				} else {
					a.paintHotPairs(buffer, region, true)
				}
			} else {
				a.paintHotPairs(buffer, region, true)
			}
		} else {
			a.paintRouteMatrix(buffer, layout.matrix, area.Width < 100)
		}
	}
	a.paintOrchContext(buffer, layout.context)
	a.paintOrchDeck(buffer, layout.deck)
	a.paintScheduleDetail(buffer, layout.related)
	heading := func(area tui.Rect) tui.Rect { return tui.NewRect(area.X, area.Y, area.Width, min(area.Height, 1)) }
	band := layout.band
	if a.orch.section != sectionChart || a.showImpact() {
		band = tui.Rect{}
	}
	band.Y++
	band.Height = max(band.Height, 1) - 1
	for _, hit := range []struct {
		area    tui.Rect
		section orchSection
	}{{band, sectionChart}, {heading(layout.agents), sectionAgents}, {heading(layout.matrix), sectionMatrix}, {heading(layout.deck), sectionDeck}} {
		if !hit.area.IsEmpty() && activitySectionShown(policy, hit.section) && !(a.orch.section == sectionChart && hit.section == sectionAgents) {
			a.orch.addHit(hit.area, orchControl{kind: controlSelectSection, section: hit.section})
		}
	}
}

// workspaceBody is the body rows of a screen-sized frame.
func (a *boardApp) workspaceBody(screen tui.Rect) tui.Rect {
	_, tabs, body, _ := workspaceBands(screen)
	if a.showActivityTabs() && (body.Y == tabs.Bottom() || a.activityUsageOpen()) {
		takeTop(&body, 1)
	}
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

package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Agents body's geometry (board/conversation/layout.rs, app.rs
// agents_body, app/panels.rs usage_band). Retained pane ratios join with
// the pane-resize port; until then every split keeps its default.

const (
	listMinRows           = 3
	conversationMinRows   = 8
	listMinColumns        = 36
	conversationMinColumn = 36
	agentsListMinHeight   = 5 // overview::composition::minimum_height
)

type placement struct {
	list, conversation *tui.Rect
}

// columns is the list and conversation when side by side.
func (p placement) columns() (tui.Rect, tui.Rect, bool) {
	if p.list == nil || p.conversation == nil || p.list.X >= p.conversation.X {
		return tui.Rect{}, tui.Rect{}, false
	}
	return *p.list, *p.conversation, true
}

func agentsTree(area tui.Rect, layout OpsLayout, conversationFocused bool) placement {
	dualFits := area.Height >= listMinRows+conversationMinRows
	sideFits := area.Width >= 100 && dualFits
	stackFits := area.Width >= 80 && dualFits
	wantsSide := layout == LayoutSide || layout == LayoutAuto && area.Width >= 120
	switch {
	case sideFits && (wantsSide || !stackFits):
		left := max(uint16((uint32(area.Width)*47+50)/100), listMinColumns)
		list := tui.NewRect(area.X, area.Y, left, area.Height)
		conversation := tui.NewRect(area.X+left+1, area.Y, area.Width-left-1, area.Height)
		return placement{&list, &conversation}
	case stackFits:
		top := uint16(min(uint32(max(int((uint32(area.Height)+7)*42/100)-6, 0)), 10))
		top = min(max(top, listMinRows), area.Height-conversationMinRows)
		list := tui.NewRect(area.X, area.Y, area.Width, top)
		conversation := tui.NewRect(area.X, area.Y+top, area.Width, area.Height-top)
		return placement{&list, &conversation}
	}
	body := area
	if conversationFocused {
		return placement{conversation: &body}
	}
	return placement{list: &body}
}

func (a *boardApp) usagePanelHidden() bool {
	if a.tab == TabActivity {
		return !a.digestPanels().Shown(DigestChart)
	}
	return !a.overviewPanels().Shown(OverviewUsage)
}

// usageBand is the band at the top of area, yielding to panes that need
// below rows under it.
func (a *boardApp) usageBand(area tui.Rect, below uint16) tui.Rect {
	height := uint16(0)
	if !a.usagePanelHidden() && a.snapshot() != nil {
		height = a.overviewDemand(satSub16(area.Width, 2), area.Height, a.nowMS)
	}
	fits := func(band uint16) bool { return area.Height < below || area.Height-band >= below }
	switch {
	case fits(height):
	case fits(1):
		height = min(height, 1)
	default:
		height = 0
	}
	x := area.X
	if area.Width > 0 {
		x++
	}
	return tui.NewRect(x, area.Y, satSub16(area.Width, 2), height)
}

type agentsBody struct {
	placement     placement
	usage, column tui.Rect
}

func (a *boardApp) agentsBody(area tui.Rect) (agentsBody, bool) {
	snapshot := a.snapshot()
	if snapshot == nil {
		return agentsBody{}, false
	}
	focused := a.focused() == PaneReplies
	policy := a.overviewPanels()
	both := policy.Shown(OverviewMonitor) && policy.SideShown()
	columns := agentsTree(area, snapshot.Preferences.Layout, focused)
	if _, _, side := columns.columns(); both && side {
		column := *columns.list
		usage := a.usageBand(column, listMinRows)
		list := tui.NewRect(column.X, column.Y+usage.Height, column.Width, column.Height-usage.Height)
		columns.list = &list
		return agentsBody{columns, usage, column}, true
	}
	usage := a.usageBand(area, listMinRows+conversationMinRows)
	below := tui.NewRect(area.X, area.Y+usage.Height, area.Width, satSub16(area.Height, usage.Height))
	stacked := agentsTree(below, snapshot.Preferences.Layout, focused)
	whole := below
	switch {
	case stacked.list != nil && stacked.conversation != nil:
		whole = union(*stacked.list, *stacked.conversation)
	case stacked.list != nil:
		whole = *stacked.list
	case stacked.conversation != nil:
		whole = *stacked.conversation
	}
	switch {
	case !policy.Shown(OverviewMonitor):
		stacked = placement{conversation: &whole}
	case !both:
		stacked = placement{list: &whole}
	}
	return agentsBody{stacked, usage, area}, true
}

func union(a, b tui.Rect) tui.Rect {
	x, y := min(a.X, b.X), min(a.Y, b.Y)
	return tui.NewRect(x, y, max(a.Right(), b.Right())-x, max(a.Bottom(), b.Bottom())-y)
}

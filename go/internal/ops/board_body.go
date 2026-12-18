package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Agents body's geometry (board/conversation/layout.rs, app.rs
// agents_body, app/panels.rs usage_band). Only adjust a split after it fits.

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
	if height > 1 && a.overviewPanels().Shown(OverviewMonitor) {
		height = a.resize.size("agents-usage", area.Height, height, height, max(below, agentsListMinHeight))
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
		column.Width = a.resize.size("agents-columns", area.Width-1, column.Width, listMinColumns, conversationMinColumn)
		columns.conversation.X = column.Right() + 1
		columns.conversation.Width = area.Right() - columns.conversation.X
		usage := a.usageBand(column, listMinRows)
		list := tui.NewRect(column.X, column.Y+usage.Height, column.Width, column.Height-usage.Height)
		columns.list = &list
		return agentsBody{columns, usage, column}, true
	}
	// In a short stack, yield the tall history chart before squeezing
	// the roster down to a single row. Keep the compact usage controls.
	minimum := uint16(listMinRows + conversationMinRows)
	if both && columns.list != nil && columns.conversation != nil && a.tab == TabAgents {
		minimum = min(area.Height, 18)
	}
	usage := a.usageBand(area, minimum)
	below := tui.NewRect(area.X, area.Y+usage.Height, area.Width, satSub16(area.Height, usage.Height))
	stacked := agentsTree(below, snapshot.Preferences.Layout, focused)
	if both && stacked.list != nil && stacked.conversation != nil {
		if a.tab == TabAgents && below.Height < 26 {
			stacked.list.Height = min(9, below.Height-conversationMinRows)
			if focused && a.kept.focused && a.rightTab == RightTalk {
				// Leave a few rows of chat below a compact saved-text preview.
				stacked.list.Height = min(stacked.list.Height, max(agentsListMinHeight, satSub16(below.Height, 14)))
			}
		}
		stacked.list.Height = a.resize.size("agents-rows", below.Height, stacked.list.Height, listMinRows, conversationMinRows)
		stacked.conversation.Y = stacked.list.Bottom()
		stacked.conversation.Height = below.Bottom() - stacked.conversation.Y
	}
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

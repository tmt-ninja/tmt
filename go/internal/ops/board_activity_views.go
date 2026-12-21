package ops

import (
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func (a *boardApp) showActivityTabs() bool {
	return a.liveBoard() && a.tab == TabActivity && !a.flow.open
}

func (a *boardApp) activityViewOpen() bool {
	return a.reminders != nil || a.rankings != nil
}

func (a *boardApp) closeActivityView() {
	a.rankings, a.reminders = nil, nil
}

func (a *boardApp) openActivityOverview() {
	a.closeActivityView()
	a.flow.open = false
	a.flow.echo = nil
	a.selectTab(TabActivity)
}

func (a *boardApp) openRankings() {
	if a.rankings != nil {
		return
	}
	a.openActivityOverview()
	a.rankings = &tui.ScrollState{}
}

func (a *boardApp) liveKey(key string) *string {
	if a.bindings()[key] != nil {
		return nil
	}
	return &key
}

func (a *boardApp) paintActivityTabs(b *tui.Buffer, row tui.Rect) {
	selected := 0
	if a.rankings != nil {
		selected = 1
	} else if a.reminders != nil {
		selected = 2
	}
	labels := []string{"Overview", "Rankings", "Reminders"}
	keys := []*string{nil, a.liveKey("4"), a.liveKey("5")}
	line, hits := tabStripLine(labels, keys, selected, row, a.look, true)
	if line.Width() > int(row.Width) {
		labels[0] = "Main"
		line, hits = tabStripLine(labels, nil, selected, row, a.look, true)
	}
	if line.Width() > int(row.Width) {
		line, hits = tabStripLine([]string{"Main", "Rank", "Rules"}, nil, selected, row, a.look, true)
	}
	tui.PaintLeft(b, row, line)
	for _, hit := range hits {
		a.activityHits = append(a.activityHits, tabHit{area: hit[1].(tui.Rect), tab: hit[0].(int)})
	}
}

func (a *boardApp) paintRankings(b *tui.Buffer, body, footer tui.Rect, u liveUsage) {
	area := body
	title := fmt.Sprintf(" %s · %d/%d reporting", a.liveWindowLabel(), len(u.rows), u.expected)
	if u.partial {
		title += " · partial"
	}
	tui.PaintLeft(b, takeTop(&area, 1), tui.StyledLine(title, a.role(clistyle.RoleMuted)))
	lines := []tui.Line{}
	group := func(label string, count int) {
		lines = append(lines, tui.StyledLine(" "+label+" · tokens", a.role(clistyle.RoleAccent)))
		if count == 0 {
			empty := "No observed consumption"
			if len(u.rows) == 0 {
				empty = "Waiting for token data"
			}
			lines = append(lines, tui.StyledLine(" "+empty, a.role(clistyle.RoleMuted)))
		}
	}
	add := func(index int, name string, tokens uint64) {
		value := liveCompact(tokens)
		if len(u.rows) == 0 {
			value = "—"
		}
		label := fmt.Sprintf(" %d. %s", index+1, singleLine(name))
		lines = append(lines, tui.StyledLine(fit(label, max(0, int(area.Width)-9))+clistyle.Fit(value, 8, clistyle.AlignRight, clistyle.TruncateEnd), a.role(clistyle.RoleText)))
	}
	group("Providers", len(u.providers))
	for i, p := range u.providers {
		add(i, p.label(), p.tokens)
	}
	group("Agents", len(u.leaders))
	for i, id := range u.leaders {
		add(i, a.snapshot().Roster.Members[id].Name, u.rows[id].tokens)
	}
	a.rankings.Update(area, len(lines), nil)
	for _, line := range lines[a.rankings.Offset():] {
		if area.IsEmpty() {
			break
		}
		tui.PaintLeft(b, takeTop(&area, 1), line)
	}
	if a.modalOpen() {
		a.renderBoardOverlays(b, body)
		return
	}
	if a.notice != nil {
		footer = a.notice.paint(b, footer, a.look)
	}
	hints := []keyHint{}
	if pos, ok := a.rankings.OverflowPosition(); ok {
		hints = append(hints, keyHint{"↑↓", pos})
	}
	if a.liveKey("W") != nil {
		hints = append(hints, keyHint{"W", "window"})
	}
	tui.PaintLeft(b, footer, paintHints(fitHints(hints, []keyHint{{"?", "help"}, {"Esc", "back"}}, int(footer.Width)), a.look, clistyle.RoleAccent))
}

func (a *boardApp) activityViewKey(k tui.KeyEvent) {
	// Respect the keycaps painted by the shell without dispatching actions
	// belonging to a hidden agent or Activity row.
	if name, ok := eventName(k); ok {
		action := a.bindings()[name]
		if action != nil && !action.Retired {
			switch {
			case uiIs(action, "Agents", "Activity"):
				a.closeActivityView()
				a.workspaceAction(action.UI.action)
				return
			case uiIs(action, "WorkspaceSnapshots", "OpenWeb"):
				if a.stripEnabled() {
					a.workspaceAction(action.UI.action)
				}
				return
			}
		}
		if name == "i" && a.driverKeys != nil && (action == nil || action.Retired) {
			a.showDriverKeys()
			return
		}
	}
	if k.Modifiers == tui.KeyModControl && k.Code == tui.CharKey('p') {
		a.openGoTo()
		return
	}
	if k.Modifiers.Intersects(tui.KeyModControl | tui.KeyModAlt) {
		return
	}
	if k.Code.Kind == tui.KeyChar {
		switch k.Code.Char {
		case '3':
			if a.bindings()["3"] == nil {
				a.closeActivityView()
				a.flow.open = true
			}
			return
		case 'q':
			a.quit = true
			return
		case '?':
			a.openHelp(false)
			return
		}
	}
	if a.rankings != nil {
		if k.Code.Kind == tui.KeyEsc {
			a.closeActivityView()
		} else if k.Code == tui.CharKey('W') && a.bindings()["W"] == nil {
			a.chooseLiveWindow(a.liveWindowChoice().Next())
		} else {
			a.rankings.Input(tui.Event{Kind: tui.EventKey, Key: k})
		}
		return
	}
	a.reminderKey(k)
}

func (a *boardApp) activityShellMouse(m tui.MouseEvent, at tui.Position) bool {
	if m.Kind != tui.MouseMoved && !left(m, tui.MouseDown) {
		return false
	}
	hit := func(area tui.Rect, click func()) bool {
		if !area.Contains(at) {
			return false
		}
		if m.Kind == tui.MouseMoved {
			a.pointerCue = area
		} else {
			click()
		}
		return true
	}
	if hit(a.goToHit, a.openGoTo) {
		return true
	}
	for _, tab := range a.tabHits {
		if hit(tab.area, func() {
			a.closeActivityView()
			if tab.tab == 2 {
				a.flow.open = true
			} else {
				a.selectTab(OpsTab(tab.tab))
			}
		}) {
			return true
		}
	}
	if !a.stripEnabled() {
		return false
	}
	return hit(a.snapshotHit, a.openRecovery) ||
		a.webArea != nil && hit(*a.webArea, func() { a.workspaceAction("OpenWeb") }) ||
		a.driverChipArea != nil && a.driverKeys != nil && hit(*a.driverChipArea, a.showDriverKeys)
}

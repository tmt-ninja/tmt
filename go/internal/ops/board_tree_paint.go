package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Agents list (board/workspace/render.rs tree), the column divider
// (board/divider.rs) and the focused rule (board/pane_chrome.rs). Moving,
// terminal rows, provider forms, live token cells, activity cells and the
// HELD count join with their owners; until then those cells keep their
// empty values.

func paintDivider(buffer *tui.Buffer, area tui.Rect, look Look) {
	if area.Width == 0 {
		return
	}
	for y := area.Y; y < area.Bottom(); y++ {
		tui.PaintLeft(buffer, tui.NewRect(area.X, y, 1, 1), tui.StyledLine("│", look.role(clistyle.RoleDim)))
	}
}

func joinDivider(buffer *tui.Buffer, x, y uint16, look Look) {
	area := buffer.Area
	if !area.Contains(tui.Position{X: x, Y: y}) {
		return
	}
	rule := func(x uint16) bool { symbol := buffer.At(x, y).Symbol; return symbol == "─" || symbol == "━" }
	left := x > area.X && rule(x-1)
	right := x+1 < area.Right() && rule(x+1)
	glyph := ""
	switch {
	case left && right:
		glyph = "┼"
	case left:
		glyph = "┤"
	case right:
		glyph = "├"
	default:
		return
	}
	tui.PaintLeft(buffer, tui.NewRect(x, y, 1, 1), tui.StyledLine(glyph, look.role(clistyle.RoleDim)))
}

func (a *boardApp) markFocusedRule(buffer *tui.Buffer, list, detail *tui.Rect) {
	var rect *tui.Rect
	switch focused := a.focused(); {
	case focused == PaneRows && list != nil:
		rect = list
	case focused == PaneReplies && detail != nil:
		rect = detail
	default:
		return
	}
	area := rect.Intersect(buffer.Area)
	if area.IsEmpty() || buffer.At(area.X, area.Y).Symbol != "─" {
		return
	}
	marker := "━"
	if a.asciiGlyphs {
		marker = ">"
	}
	for x := area.X; x < area.Right(); x++ {
		cell := buffer.At(x, area.Y)
		switch {
		case x == area.X:
			cell.SetSymbol(marker)
			cell.SetStyle(a.role(clistyle.RoleText).WithModifier(tui.ModifierBold))
		case cell.Symbol == "─":
			cell.SetSymbol("━")
			cell.SetStyle(a.role(clistyle.RoleText))
		}
	}
}

// continues is whether a row at depth or deeper follows before the tree
// steps out of it.
func continues(rows []OpsTreeRow, from, depth int) bool {
	for _, row := range rows[min(from, len(rows)):] {
		if row.Depth < depth {
			return false
		}
		if row.Depth == depth {
			return true
		}
	}
	return false
}

// searchCounts counts identities, not memberships or collapsed rows.
func (w *OpsWorkspace) searchCounts(roster *OpsRoster, preferences OpsPreferences) (int, int) {
	query := strings.ToLower(w.Query)
	unrestricted := len(w.Visibility.Scope) == 0 && (w.Visibility.RevealHidden || func() bool {
		for _, squad := range roster.Squads {
			if preferences.Hidden[squad.RoomID] {
				return false
			}
		}
		return true
	}())
	if query == "" && roster.complete() && unrestricted {
		return len(roster.Members), len(roster.Members)
	}
	total, matched := map[string]bool{}, map[string]bool{}
	admit := func(member *OpsMember, group bool) {
		total[member.ID] = true
		if query != "" && (group || strings.Contains(strings.ToLower(member.Name), query)) {
			matched[member.ID] = true
		}
	}
	if len(w.Visibility.Scope) == 0 {
		group := strings.Contains("common pool", query)
		for _, member := range roster.pool() {
			admit(member, group)
		}
	}
	for index := range roster.Squads {
		squad := &roster.Squads[index]
		if len(w.Visibility.Scope) != 0 && !w.Visibility.shows(squad.RoomID, preferences) {
			continue
		}
		group := strings.Contains(strings.ToLower(squad.Name), query)
		for _, member := range roster.squadMembers(squad) {
			admit(member, group)
		}
	}
	if query == "" {
		return len(total), len(total)
	}
	return len(matched), len(total)
}

func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

// memberOpenHint is `z open` beside the selected live member.
func (a *boardApp) memberOpenHint(target OpsTarget) *tui.Line {
	if !a.stripEnabled() || a.talkRunReader() || a.workspace.Selected == nil || *a.workspace.Selected != target || target.Kind != TargetMember {
		return nil
	}
	snapshot := a.snapshot()
	if snapshot == nil || !snapshot.Roster.contains(target) || snapshot.Rows[target] == nil {
		return nil
	}
	row := snapshot.Rows[target]
	if presence, _ := Str(row.Get("presence")); presence != "active" {
		return nil
	}
	host, _ := Str(Path(row, "pane", "location", "host"))
	if a.driver != "hosted" && host != builtInHost {
		if id, _ := Str(row.Get("id")); host != a.driver || id == "" {
			return nil
		}
	}
	keys := a.contextKeys(&target, ScopeMember, host)
	bindings := Bindings{}
	for event, action := range keys.Bindings {
		if action.Verb != "jump" || len(action.Args) == 0 {
			bindings[event] = action
		}
	}
	key := a.configuredKey(bindings, a.bindingSources(ScopeMember), func(action *Action) bool { return action.Verb == "jump" }, hostActionKey)
	if key == "" {
		return nil
	}
	line := tui.LineFromSpans(a.controlSpan(keyLabel(key), ""), tui.StyledSpan("open", a.role(clistyle.RoleMuted)))
	return &line
}

func (a *boardApp) paintTree(buffer *tui.Buffer, area tui.Rect, split bool) {
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	look := a.look
	ruleHeight, headerHeight := uint16(0), uint16(0)
	if area.Height >= 4 {
		ruleHeight = 1
	}
	if area.Height >= 3 {
		headerHeight = 1
	}
	slotArea := area
	slotArea.Y += ruleHeight
	if split {
		slotArea.Width = satSub16(slotArea.Width, 1)
	}
	slots := a.columns.layout(slotArea, snapshot.LabelsPresent)
	squadCount := func(target OpsTarget) int {
		if target.Kind != TargetMember {
			return 0
		}
		if a.moving.draft() == nil && a.tree.valid {
			return a.tree.squadCounts[target.Identity]
		}
		return len(squadsOf(&snapshot.Roster, target.Identity))
	}
	bound := a.work.bindings(&snapshot.Roster)
	workHint := func(target OpsTarget) *tui.Line {
		entry, ok := bound[target.Identity]
		if target.Kind != TargetMember || !ok {
			return nil
		}
		// The native chip is a Line styled muted whose spans tree_row copies
		// without the line style, so it draws in the terminal's default.
		line := tui.LineFromSpans(tui.RawSpan(entry.binding.chip(entry.count)))
		return &line
	}
	var totals tui.Line
	switch {
	case a.moving != nil:
		// Tree placement keys are in the main footer; only the membership
		// action chooses a squad.
		hint := " · ↑↓ choose a squad"
		if a.moving.order != nil {
			hint = ""
		}
		totals = tui.StyledLine("Moving "+a.moving.name+hint, look.role(clistyle.RoleText))
	case a.workspace.Query == "":
		squads := 0
		for _, squad := range snapshot.Roster.Squads {
			if a.workspace.Visibility.shows(squad.RoomID, snapshot.Preferences) {
				squads++
			}
		}
		_, agents := a.workspace.searchCounts(&snapshot.Roster, snapshot.Preferences)
		totals = tui.StyledLine(strconv.Itoa(squads)+" "+plural(squads, "squad", "squads")+" · "+strconv.Itoa(agents)+" "+plural(agents, "agent", "agents"), look.role(clistyle.RoleMuted))
	case a.searching:
		matched, total := a.workspace.searchCounts(&snapshot.Roster, snapshot.Preferences)
		totals = tui.StyledLine(strconv.Itoa(matched)+" of "+strconv.Itoa(total)+" agents", look.role(clistyle.RoleMuted))
	}
	// When Search shares the Usage row, leave the old section rule empty
	// so the controls and column labels have a full row between them.
	if a.searchHit.IsEmpty() {
		a.paintControlsRule(buffer, tui.Rect{X: area.X, Y: area.Y, Width: area.Width, Height: ruleHeight})
	}
	a.paintAgentsHeader(buffer, tui.Rect{X: area.X, Y: area.Y + ruleHeight, Width: area.Width, Height: headerHeight}, slots)
	body := tui.NewRect(area.X, area.Y+ruleHeight+headerHeight, area.Width, satSub16(area.Height, ruleHeight+headerHeight))
	rows := a.rows()
	// Only a lifted agent adds a line; otherwise every row is its own line.
	placement := a.savedMovingPlacement(rows)
	if placement == nil {
		placement = a.movingPlacement(rows)
	}
	landing, landed := -1, false
	if placement != nil {
		landing, landed = a.existingLanding(rows)
	}
	lines := len(rows)
	if placement != nil && placement.after != nil {
		lines++
	}
	if placement != nil {
		lifted := placement.source
		if landed {
			lifted = landing
		}
		if placement.after != nil {
			lifted = *placement.after + 1
		}
		a.revealTableRange(PaneRows, lifted, lifted+1, body)
	} else if a.follow && a.workspace.Selected != nil {
		for index, row := range rows {
			if row.Target == *a.workspace.Selected {
				a.revealTableRange(PaneRows, index, index+1, body)
				break
			}
		}
	}
	stale := a.activityStale()
	a.showTable(buffer, PaneRows, body, lines, func(viewport tui.Rect, offset int) {
		for line := offset; line < lines && line-offset < int(viewport.Height); line++ {
			y := viewport.Y + uint16(line-offset)
			stripe := tui.NewRect(viewport.X, y, viewport.Width, 1)
			a.rowsEnd = max(a.rowsEnd, y+1)
			at := line
			if placement != nil && placement.after != nil {
				switch after := *placement.after; {
				case line == after+1:
					a.paintLifted(buffer, stripe, rows, placement.depth)
					continue
				case line > after+1:
					at = line - 1
				}
			}
			row := &rows[at]
			if landed && at == landing {
				a.paintLifted(buffer, stripe, rows, row.Depth)
				continue
			}
			if placement != nil && placement.source == at {
				if placement.after != nil || landed {
					a.paintPlaceholder(buffer, stripe, row.Depth)
				} else {
					a.paintLifted(buffer, stripe, rows, row.Depth)
				}
				continue
			}
			selected := a.workspace.Selected != nil && row.Target == *a.workspace.Selected
			if row.Target.Kind == TargetHidden {
				paintTreeLine(buffer, stripe, a.workspace.Visibility.RevealHidden, a.hiddenGroup(snapshot, row), selected, look)
				a.addHit(stripe, hitRow, at)
				continue
			}
			if row.Target.Kind == TargetLocalTerminals || row.Target.Kind == TargetSavedTerminal {
				a.paintSavedRow(buffer, stripe, slots, rows, at, selected)
				a.addHit(stripe, hitRow, at)
				continue
			}
			if row.Target.Kind == TargetTerminal {
				if terminal := a.terminals.row(row.Target.Identity, row.Target.Terminal); terminal != nil {
					if selected {
						a.ink = append(a.ink, stripe)
					}
					paintTerminalRow(buffer, stripe, slots, row, terminal.ended, nil, !continues(rows, at+1, row.Depth),
						continues(rows, at+1, max(row.Depth-1, 0)), selected, look)
				}
				a.addHit(stripe, hitRow, at)
				continue
			}
			stateSlot, _ := slotOf(slots, FieldState)
			stateWidth := int(stateSlot.Width)
			var state tui.Line
			var primaryWidth *int
			var attention []bool
			if row.Activity != nil {
				label := row.Activity.label(stale, a.nowMS)
				if a.tab == TabAgents {
					label.task = nil
				}
				if label.state == "working" && label.at != nil {
					age := turnAge(a.nowMS, *label.at)
					label.age = &age
					a.clock.since(a.nowMS, *label.at, 1000)
				} else if label.at != nil {
					a.clock.age(a.nowMS, *label.at)
				}
				primary, task, todo := a.activityProjection(row, label, stateWidth)
				width := 0
				spans := primary
				for _, span := range primary {
					width += span.Width()
				}
				if task != nil {
					spans = append(spans, *task)
				}
				if todo != nil {
					spans = append(spans, *todo)
				}
				for _, span := range spans {
					attention = append(attention, span.Style == look.role(clistyle.RoleUnread) || span.Style == look.role(clistyle.RoleWaiting) || span.Style == look.role(clistyle.RoleBlocked))
				}
				state, primaryWidth = tui.LineFromSpans(spans...), &width
			} else {
				var squad *OpsSquad
				if row.Target.Kind == TargetSquad {
					for index := range snapshot.Roster.Squads {
						if snapshot.Roster.Squads[index].RoomID == row.Target.Room {
							squad = &snapshot.Roster.Squads[index]
						}
					}
				}
				group := a.group(squad)
				if len(group.strip) == 0 && snapshot.Roster.Observation != ObservationComplete {
					state = tui.StyledLine("—", look.role(clistyle.RoleMuted))
				} else {
					animate := squad != nil && !snapshot.Preferences.MotionOff && group.working
					if animate {
						a.clock.changesEvery(a.nowMS, 0, 600)
					}
					state, _ = a.teamStrip(group, stateWidth, look, a.glyphs(), animate && a.nowMS/600%2 == 0)
				}
				width := state.Width()
				primaryWidth = &width
				if todo := a.todoSpan(row, width, stateWidth); todo != nil {
					// The squad's count opens its room Checklist.
					if row.Target.Kind == TargetSquad {
						a.roomCountHits = append(a.roomCountHits, roomCountHit{tui.NewRect(stateSlot.X+uint16(width)+3, stripe.Y, uint16(todo.Width()-3), 1), row.Target.Room})
					}
					state.Spans = append(state.Spans, *todo)
				}
			}
			if row.Target.Kind == TargetMember {
				// An open provider form stands in for the member's state.
				if forms := snapshot.memberForms(row.Target.Identity); len(forms) > 0 {
					marker, role := "◆ form", clistyle.RoleWaiting
					switch {
					case snapshot.FormsStale:
						marker, role = "◆ stale form", clistyle.RoleMuted
					case len(forms) > 1:
						marker = "◆ " + itoa(len(forms)) + " forms"
					}
					summary := ""
					if len(forms) == 1 || snapshot.FormsStale {
						summary = " " + singleLine(forms[0].summary())
					}
					summaryRole := clistyle.RoleText
					if snapshot.FormsStale {
						summaryRole = clistyle.RoleMuted
					}
					width := clistyle.DisplayWidth(marker)
					state = tui.LineFromSpans(tui.StyledSpan(marker, look.role(role)), tui.StyledSpan(summary, look.role(summaryRole)))
					primaryWidth, attention = &width, []bool{true, snapshot.FormsStale}
				}
			}
			expanded := at+1 < len(rows) && rows[at+1].Depth > row.Depth
			switch row.Target.Kind {
			case TargetSquad:
				expanded = expanded || a.workspace.Expanded[row.Target.Room]
			case TargetPool:
				expanded = expanded || a.workspace.PoolExpanded
			}
			inConversation := selected && row.Target.Kind == TargetMember && a.focused() == PaneReplies
			session := ""
			var label *BoardLabel
			if row.Target.Kind == TargetMember {
				session = safe(a.memberSessionEvidence(row.Target.Identity).compact())
				if id, ok := snapshot.Preferences.Labels.Members[row.Target.Identity]; ok {
					for index := range snapshot.Preferences.Labels.Definitions {
						if snapshot.Preferences.Labels.Definitions[index].ID == id {
							label = &snapshot.Preferences.Labels.Definitions[index]
						}
					}
				}
			}
			a.tinted = a.tinted || inConversation
			tokens := "—"
			tokenWidth := uint16(0)
			if slot, ok := slotOf(slots, FieldTokens); ok {
				tokenWidth = slot.Width
			}
			reduced := snapshot.Preferences.MotionOff
			switch row.Target.Kind {
			case TargetMember:
				tokens = a.memberTokens(row.Target.Identity, tokenWidth, reduced)
			case TargetSquad:
				for i := range snapshot.Roster.Squads {
					if snapshot.Roster.Squads[i].RoomID == row.Target.Room {
						if text, ok := a.squadTokens(&snapshot.Roster.Squads[i], tokenWidth, reduced); ok {
							tokens = text
						}
					}
				}
			}
			burning := false
			if tokens != "—" {
				switch row.Target.Kind {
				case TargetMember:
					burning = a.burning(row.Target.Identity)
				case TargetSquad:
					for _, squad := range snapshot.Roster.Squads {
						if squad.RoomID == row.Target.Room {
							for _, id := range squad.Members {
								burning = burning || a.burning(id)
							}
						}
					}
				}
			}
			painted := paintTreeRow(buffer, stripe, slots, &treeRowPaint{
				source: row, label: label, expanded: expanded, last: !continues(rows, at+1, row.Depth),
				// A member's terminals and standalone saved children join with S6.
				folds: row.Target.Kind == TargetMember && (expanded || a.workspace.FoldedMembers[row.Target] && (a.workspace.memberHasChildren(row.Target, &snapshot.Roster) || a.hasSavedChildren(row.Target, rows))), state: state, statePrimaryWidth: primaryWidth,
				stateAttention: attention, tokens: tokens, tokensBold: burning, session: sanitize(session), selected: selected, unread: a.unreadTarget(row.Target).total > 0,
				inConversation: inConversation, openHint: a.memberOpenHint(row.Target), workHint: workHint(row.Target), squads: squadCount(row.Target), query: a.workspace.Query,
			}, look)
			if row.Target.Kind == TargetMember {
				waiting := row.Activity != nil && row.Activity.Waiting
				blocked := row.State != nil && *row.State == "blocked"
				stage := a.rowFlashStage(targetKey(row.Target), waiting, blocked, a.unreadTarget(row.Target).total, !snapshot.Preferences.MotionOff, a.nowMS)
				if stage > 0 && look.Depth != clistyle.NoColor {
					role := clistyle.RoleTrack
					if stage == 2 {
						role = clistyle.RoleSelection
					}
					if fill := tui.ScreenFill(look.Theme, role, look.Depth, tui.FillSolid); fill.HasBg {
						for x := stripe.X; x < stripe.Right(); x++ {
							// Keep the state mark's original style while tinting the row.
							if painted.state != nil && x == painted.state.X {
								continue
							}
							buffer.At(x, stripe.Y).Bg = fill.Bg
						}
					}
				}
			}
			if slot, ok := slotOf(slots, FieldActivity); ok && (row.Target.Kind == TargetMember || row.Target.Kind == TargetSquad) {
				var values []*float64
				if row.Target.Kind == TargetMember {
					values = a.memberActivityCells(row.Target.Identity)
				} else {
					values = a.squadActivityCells(row.Target.Room)
				}
				cell := tui.NewRect(slot.X, stripe.Y, slot.Width, 1).Intersect(stripe)
				if paintActivityCells(buffer, cell, values, selected, look) && selected {
					a.ink = append(a.ink, cell)
				}
				if row.Target.Kind == TargetMember {
					a.memberBar(buffer, cell, row.Target.Identity, selected)
				} else if a.liveBoard() {
					for _, squad := range snapshot.Roster.Squads {
						if squad.RoomID == row.Target.Room {
							a.addSweep(buffer, cell, a.activityAt(squad.Members...))
							break
						}
					}
				}
			}
			for _, rect := range []*tui.Rect{painted.state, painted.task} {
				if rect != nil {
					a.ink = append(a.ink, *rect)
				}
			}
			if painted.state != nil {
				a.pushUnreadRowHit(*painted.state, row.Target)
			}
			a.paintHeldCell(buffer, stripe, slots, row)
			a.hits = append(a.hits, boardHit{area: stripe, kind: hitRow, row: at, target: row.Target})
		}
		if len(rows) == 0 && offset == 0 {
			message, action := "No agents in this view", (*[2]string)(nil)
			if a.workspace.Query != "" {
				message, action = "No matching agents.", &[2]string{"Esc", "clear filter"}
			}
			paintEmptyState(buffer, viewport, message, action, look)
		}
	})
	if body.Height >= 2 {
		paintTotals(buffer, tui.NewRect(body.X, body.Bottom()-1, body.Width, 1), totals)
	}
}

func paintTotals(buffer *tui.Buffer, line tui.Rect, totals tui.Line) {
	if totals.Width() == 0 || int(line.Width) < totals.Width()+40 {
		return
	}
	tui.PaintRight(buffer, tui.NewRect(line.X, line.Y, satSub16(line.Width, 1), 1), totals)
}

func (a *boardApp) hiddenGroup(snapshot *OpsWorkspaceSnapshot, row *OpsTreeRow) []tui.Span {
	squads := 0
	if row.Count != nil {
		squads = *row.Count
	}
	spans := []tui.Span{tui.StyledSpan("Hidden", a.role(clistyle.RoleText)), tui.StyledSpan(" · "+strconv.Itoa(squads)+" squad"+plural(squads, "", "s"), a.role(clistyle.RoleMuted))}
	counts := snapshot.HiddenAttention
	if !a.workspace.Visibility.RevealHidden && counts.Blocked > 0 {
		mark, atLeast := "✕", ""
		if a.asciiGlyphs {
			mark = "x"
		}
		if !counts.Complete || a.err != nil {
			atLeast = "≥"
		}
		spans = append(spans, tui.StyledSpan(" · ", a.role(clistyle.RoleMuted)), tui.StyledSpan(mark+" "+atLeast+strconv.Itoa(counts.Blocked)+" blocked", a.role(clistyle.RoleBlocked)))
	}
	return spans
}

// renderWorkspace paints the Agents body: the Usage band, the list and
// its divider; the conversation pane joins with agents_focus.
func (a *boardApp) renderWorkspace(buffer *tui.Buffer, area tui.Rect, layout agentsBody) {
	if layout.placement.conversation == nil {
		if composer := a.composerProjection(); composer != nil {
			// Without a conversation pane the composer takes the body's last rows.
			height := min(composerRows(composer.text, satSub16(area.Width, composerGutter*2), composerPadded(a.screen.Height)), area.Height)
			band := tui.NewRect(area.X+min(area.Width, composerGutter), area.Bottom()-height, satSub16(area.Width, composerGutter*2), height)
			a.inputBand = &band
			area.Height -= height
			layout, _ = a.agentsBody(area)
		}
	}
	if layout.placement.list != nil && layout.usage.Height == 1 && layout.usage.Width >= 45 && a.instruments(a.screen) {
		a.paintListToolbar(buffer, layout.usage)
	} else {
		a.renderUsagePanel(buffer, layout.usage, a.nowMS)
	}
	if layout.usage.Height > 1 && a.overviewPanels().Shown(OverviewMonitor) {
		// The Agents/Usage resize boundary's minimum: native records it after
		// the band paints, so its Auto interval is the frame's last word.
		minimum := a.overviewDemand(satSub16(layout.column.Width, 1), layout.column.Height, a.nowMS)
		if list := layout.placement.list; list != nil {
			after := uint16(agentsListMinHeight)
			if detail := layout.placement.conversation; detail != nil && detail.X == list.X {
				after = listMinRows + conversationMinRows
			}
			a.resize.record(paneBoundary{"agents-usage", tui.NewRect(list.X, list.Y, list.Width, 1), layout.usage.Height, layout.column.Height, minimum, satSub16(layout.column.Height, after)})
		}
	}
	place := layout.placement
	list, detail, split := place.columns()
	if split {
		divider := tui.NewRect(list.Right(), detail.Y, 1, detail.Height)
		paintDivider(buffer, divider, a.look)
		total := list.Width + detail.Width
		a.resize.record(paneBoundary{"agents-columns", divider, list.Width, total, listMinColumns, satSub16(total, conversationMinColumn)})
	} else if place.list != nil && place.conversation != nil {
		detail := *place.conversation
		total := place.list.Height + detail.Height
		a.resize.record(paneBoundary{"agents-rows", tui.NewRect(detail.X, detail.Y, detail.Width, 1), place.list.Height, total, listMinRows, satSub16(total, conversationMinRows)})
	}
	if place.list != nil {
		a.paintTree(buffer, *place.list, split)
	}
	a.conversation.pane = place.conversation
	if place.conversation != nil {
		if a.tab == TabAgents && a.rightTab == RightMeasure {
			a.renderMeasure(buffer, *place.conversation)
		} else {
			a.renderFocus(buffer, *place.conversation)
		}
	}
	if place.list != nil && place.conversation != nil && place.list.Y < place.conversation.Y && !place.conversation.IsEmpty() {
		// The stacked split keeps a separator stroke at the strip's right end.
		detail := *place.conversation
		start := -1
		for x, taken := int(detail.Right())-1, 0; x >= int(detail.X) && taken < 8; x, taken = x-1, taken+1 {
			if buffer.At(uint16(x), detail.Y).Symbol != " " {
				break
			}
			start = x
		}
		if start >= 0 {
			width := detail.Right() - uint16(start)
			tui.PaintLeft(buffer, tui.NewRect(uint16(start), detail.Y, width, 1), tui.StyledLine(strings.Repeat("─", int(width)), a.role(clistyle.RoleDim)))
		}
	}
	if split {
		for _, y := range []uint16{detail.Y, list.Y} {
			joinDivider(buffer, list.Right(), y, a.look)
		}
	}
	a.markFocusedRule(buffer, place.list, place.conversation)
}

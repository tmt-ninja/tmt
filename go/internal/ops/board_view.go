package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Board frame geometry and the first paint (board/view.rs, tab_strip.rs).

// OpsTab is a workspace tab.
type OpsTab int

const (
	TabAgents OpsTab = iota
	TabActivity
)

var allOpsTabs = []OpsTab{TabAgents, TabActivity}

func (t OpsTab) label() string { return [...]string{"Agents", "Activity"}[t] }

// workspaceBands is the shell's rows: header, (no boundary), tab strip, a
// gap on tall frames, body and footer.
func workspaceBands(area tui.Rect) (header, tabs, body, footer tui.Rect) {
	gap := uint16(0)
	if area.Height >= 24 {
		gap = 1
	}
	row := func(y, height uint16) tui.Rect { return tui.NewRect(area.X, y, area.Width, height) }
	fixed := 3 + gap
	if area.Height < fixed+1 {
		// The body keeps at least one row; the gap and then the footer yield.
		header = row(area.Y, min(area.Height, 1))
		tabs = row(area.Y+header.Height, min(satSub16(area.Height, 1), 1))
		used := header.Height + tabs.Height
		body = row(area.Y+used, min(satSub16(area.Height, used), 1))
		used += body.Height
		footer = row(area.Y+used, min(satSub16(area.Height, used), 1))
		return
	}
	header = row(area.Y, 1)
	tabs = row(area.Y+1, 1)
	body = row(area.Y+2+gap, area.Height-fixed)
	footer = row(area.Bottom()-1, 1)
	return
}

// tabStripLine is a fitted strip of destinations and their hit rectangles.
func tabStripLine(labels []string, keys []*string, selected int, area tui.Rect, look Look, compact bool) (tui.Line, [][2]any) {
	padding := 1
	if compact {
		padding = 0
	}
	var spans []tui.Span
	if !compact {
		spans = append(spans, tui.RawSpan(" "))
	}
	var hits [][2]any
	x := min(satAdd16(area.X, uint16(padding)), area.Right())
	for index, label := range labels {
		var key *string
		if index < len(keys) {
			key = keys[index]
		}
		var line tui.Line
		switch {
		case label != "":
			line = keycapLabel(key, label, selected == index, look)
		case key != nil:
			line = tui.LineFromSpans(keycapSpan(*key, selected == index, look))
		default:
			continue
		}
		width := line.Width() + 2*padding
		painted := uint16(min(width, int(satSub16(area.Right(), x))))
		if painted > 0 && int(painted) == width && area.Height > 0 {
			hits = append(hits, [2]any{index, tui.NewRect(x, area.Y, painted, 1)})
		}
		x = satAdd16(x, painted+1)
		style := look.role(clistyle.RoleMuted)
		if selected == index {
			style = look.role(clistyle.RoleText).Patch(look.selection()).WithModifier(tui.ModifierBold)
		}
		if !compact {
			spans = append(spans, tui.StyledSpan(" ", style))
		}
		for _, span := range line.Spans {
			spans = append(spans, tui.StyledSpan(span.Content, style.Patch(span.Style)))
		}
		if !compact {
			spans = append(spans, tui.StyledSpan(" ", style))
		}
		if !compact || index+1 < len(labels) {
			spans = append(spans, tui.RawSpan(" "))
		}
	}
	return tui.LineFromSpans(spans...), hits
}

// paintOpening is the first admitted paint, before settings and the
// snapshot are read.
func paintOpening(buffer *tui.Buffer, look Look, tab *OpsTab) {
	area := buffer.Area
	if area.IsEmpty() {
		return
	}
	header, tabs, body, footer := workspaceBands(area)
	if area.Height > 1 {
		paintTopBar(buffer, header, topBarCaption{}, nil, nil, look, nil)
	}
	if area.Height > 2 {
		labels := []string{TabAgents.label(), TabActivity.label()}
		selected := len(labels)
		if tab != nil {
			selected = int(*tab)
		}
		// This display-only strip has no key caps or registered hits.
		line, _ := tabStripLine(labels, nil, selected, tabs, look, false)
		tui.PaintLeft(buffer, tabs, line)
	}
	statusY := body.Y
	if area.Height < 4 {
		statusY = area.Bottom() - 1
	}
	tui.PaintLeft(buffer, tui.NewRect(area.X, statusY, area.Width, 1), tui.StyledLine(" ⠋ Loading squads…", look.role(clistyle.RoleMuted)))
	if area.Height >= 4 {
		tui.PaintLeft(buffer, footer, tui.StyledLine(plainRule("", int(footer.Width)), look.role(clistyle.RoleDim)))
	}
}

// renderFrame paints a loaded workspace frame (board/view.rs render_frame):
// shell, tabs, body and footer, then the selection ink pass.
func (a *boardApp) renderFrame(buffer *tui.Buffer) {
	a.flow.sky = tui.Rect{}
	if !a.flow.open || a.flow.view != flowGlobe || a.modalOpen() || buffer.Area != a.screen {
		a.flow.lamp = tui.Rect{}
	}
	if buffer.Area != a.screen {
		a.pointerCue = tui.Rect{}
	}
	a.agentPulse = [4]agentJump{}
	a.agentDock = a.agentDock[:0]
	a.goToHit = tui.Rect{}
	defer func() {
		if !a.isFramed() && !a.conversation.screenMode && !a.typingSelectedTerminal() {
			a.look.fillCanvas(buffer)
		}
		if r := a.pointerCue.Intersect(buffer.Area); !r.IsEmpty() {
			style := tui.NewStyle().WithModifier(tui.ModifierUnderlined | tui.ModifierBold)
			if !a.modalOpen() && r.Width >= 24 && r.Height == 1 && a.look.Depth == clistyle.TrueColor {
				a.look.tintRow(buffer, r, a.look.wash(clistyle.RoleAccent, 14))
				style = tui.NewStyle().WithModifier(tui.ModifierBold)
			}
			// Activity cards already paint a hover wash. Underlining the
			// entire hit rectangle would draw rules through every row.
			if !a.modalOpen() && a.tab == TabActivity && !a.flow.open && r.Height > 1 {
				style = tui.NewStyle().WithModifier(tui.ModifierBold)
			}
			buffer.SetStyle(r, style)
		}
	}()
	// Before the first completed reload, the initial workspace can still be
	// assembled in place. Only a published roster is stable across frames.
	if a.rosterGen == 0 {
		a.tree.valid = false
		a.usageCache = usageProjection{}
	}
	if a.chart != nil {
		a.chart.controlHits = nil
	}
	a.pulse = boardPulse{numbers: a.pulse.numbers, rail: a.pulse.rail, outputs: a.pulse.outputs}
	if buffer.Area.Height < 24 || !a.motionEnabled() || satSub64(a.nowMS, a.pulse.rail.start) >= a.pulse.rail.duration {
		a.pulse.rail = pulseRail{}
	}
	if !a.instruments(buffer.Area) || !a.motionEnabled() {
		a.pulse.numbers = [3]pulseNumber{}
	}
	a.counters.tick(a.nowMS)
	a.webArea, a.driverChipArea, a.clockChipArea, a.snapshotHit = nil, nil, nil, tui.Rect{}
	a.clock.begin()
	a.inputCaret = nil
	a.composerActions = composerActionHits{}
	a.searchHit, a.searchClear = tui.Rect{}, tui.Rect{}
	a.composerUnreadHit = nil
	a.pulse.rail.area = tui.Rect{}
	a.activityHits = nil
	a.leaderboard.area = tui.Rect{}
	a.leaderboard.window = nil
	area := buffer.Area
	if area != a.screen || a.flow.open || !a.stripEnabled() {
		a.resize.clear()
	}
	a.resize.frame = a.resize.frame[:0]
	a.ink, a.tinted, a.inputBand, a.screen = nil, false, nil, area
	a.tabHits, a.hits, a.terminals.surface, a.roomCountHits = nil, nil, nil, nil
	a.workspaceActions = nil
	a.counters.begin()
	a.beginScrollFrame()
	// conversation/source.rs begin_frame: painted conversation geometry is per frame.
	a.conversation.responseArea, a.conversation.pane = nil, nil
	a.conversation.track = nil
	a.conversation.progressHit = nil
	a.conversation.usHits = nil
	a.glance.hits, a.glance.shown = a.glance.hits[:0], ""
	a.conversation.statusShown = false
	a.glance.stopHit, a.glance.leaveHit = tui.Rect{}, tui.Rect{}
	a.conversation.sendNowHit, a.conversation.jumpHit = nil, nil
	a.unread.painted = nil
	a.providerAnswer.actionHit = nil
	a.kept.invalidateHits()
	a.kept.keepHits = nil
	a.unreadHits, a.unreadCounted = nil, a.unreadPending()
	a.links.beginFrame()
	defer a.links.finishFrame()
	a.idleHoverArea, a.rowsEnd = nil, 0
	defer a.counters.finish(&a.clock)
	if a.isFramed() {
		a.renderMemberFrame(buffer)
		return
	}
	// Shell, toolbar, row and footer hints share one read-only binding set.
	// Never retain it across an input, a lane update or another paint.
	a.paintKeys = a.bindings()
	defer func() { a.paintKeys = nil }()
	header, tabs, _, footer := workspaceBands(buffer.Area)
	if !a.liveBoard() {
		a.closeActivityView()
		a.flow.open = false
	}
	if a.flow.open {
		a.paintFlowHeader(buffer, header)
	} else {
		a.paintShell(buffer, header)
	}
	a.paintTabs(buffer, tabs)
	body := a.workspaceBody(area)
	divider := satSub16(body.Y, 1)
	if a.showActivityTabs() {
		// Usage keeps the shared panel and its animated divider in the same
		// rows across tabs. Other Activity pages can use the header gap.
		a.paintActivityTabs(buffer, tui.NewRect(area.X, divider, area.Width, 1))
		if a.activityUsageOpen() {
			divider = satSub16(divider, 1)
		}
	}
	if a.reminders != nil {
		a.paintReminders(buffer, body, footer)
		return
	}
	var usage liveUsage
	full := a.instruments(area)
	if full || a.flow.open {
		usage = a.liveUsageAt(a.nowMS)
		a.clock.shown(usage.text(), func(at uint64) string { return a.liveUsageAt(at).text() })
	}
	if full {
		a.paintInstruments(buffer, tui.NewRect(area.X, tabs.Bottom(), area.Width, 5), usage)
	}
	if a.pulse.rail.duration > 0 && (!a.showActivityTabs() || a.activityUsageOpen()) {
		a.pulse.rail.area = tui.NewRect(area.X, divider, area.Width, 1)
	}
	if a.flow.open {
		if full {
			a.paintObserved(buffer, divider)
		} else if body.Height >= 6 {
			a.paintCompactUsage(buffer, takeTop(&body, 1), usage)
		}
		a.paintFlow(buffer, body, footer, usage)
		if a.modalOpen() {
			a.renderBoardOverlays(buffer, body)
		}
		a.paintDigestOver(buffer)
		return
	}
	if a.tab == TabActivity {
		a.renderActivity(buffer, body)
	} else if layout, ok := a.agentsBody(body); ok {
		a.renderWorkspace(buffer, body, layout)
		if list, _, split := layout.placement.columns(); split && body.Y > tabs.Bottom() {
			paintTopRule(buffer, tui.NewRect(area.X, body.Y-1, area.Width, 1), list.Right(), a.look)
		}
	}
	if full {
		a.paintObserved(buffer, divider)
	}
	if a.stripEnabled() {
		a.resize.finish(buffer, a.look)
	} else {
		a.resize.clear()
	}
	a.paintComposer(buffer, body)
	a.paintFooter(buffer, footer)
	if a.tab == TabAgents && (a.digest.held != nil || a.newMember != nil && a.newMember.shown || a.form != nil && a.form.shown || a.namePrompt != nil || a.confirm != nil || a.labelStudio != nil) {
		// Dim the board before painting the dialog. Buttons, previews and
		// the text cursor then retain their unmodified contrast.
		if a.look.Depth == clistyle.TrueColor {
			buffer.SetStyle(area, tui.NewStyle().WithModifier(tui.ModifierDim))
		}
		a.inputCaret = nil
	}
	a.renderBoardOverlays(buffer, body)
	a.paintMentions(buffer)
	a.paintSkills(buffer)
	if a.modalOpen() {
		a.look.selectedWords(buffer, nil, a.tinted)
	} else {
		a.look.selectedWords(buffer, a.ink, a.tinted)
	}
	// The hovered idle-alert cell reads as a control.
	if area := a.idleHoverArea; area != nil && !a.modalOpen() {
		for y := area.Y; y < area.Bottom(); y++ {
			for x := area.X; x < area.Right(); x++ {
				if cell := buffer.At(x, y); cell != nil {
					cell.SetStyle(a.look.role(clistyle.RoleAccent))
				}
			}
		}
	}
	a.paintCronOver(buffer)
	a.paintDigestOver(buffer)
	a.paintSelection(buffer)
	a.paintJumpOver(buffer)
	a.paintUnreadHover(buffer)
	if a.palette != nil {
		a.paintPalette(buffer, body)
	}
	if a.labelStudio != nil {
		a.paintLabelStudio(buffer, body)
	}
}

// A preview requested on Activity can arrive after the switch to Flow.
func (a *boardApp) renderBoardOverlays(buffer *tui.Buffer, body tui.Rect) {
	// Help is the lowest overlay: dialogs opened from it paint above.
	a.renderProviderAnswer(buffer, body)
	a.renderTerminalKeys(buffer, body)
	a.renderStandalone(buffer, body)
	a.renderHelp(buffer, body)
	a.renderRestartBatch(buffer, body)
	a.renderIdleEditor(buffer, body)
	a.renderNewMember(buffer, body)
	a.renderMemberSession(buffer, body)
	a.renderOfflineResume(buffer, body)
	if a.notesModal() {
		if a.tab == TabAgents {
			a.notesOverlay.renderDialog(a, buffer, body)
		} else {
			a.notesOverlay.render(a, buffer, a.look, body)
		}
	}
	a.renderRecovery(buffer, body)
	a.renderOrchWhy(buffer, body)
	if message := a.orch.jobText; message != nil {
		message.paint(buffer, body, a.look)
	}
	a.renderPlanForm(buffer, body)
	if a.roomChecklistShown() {
		a.roomChecklist.render(buffer, a.look, body)
	}
	a.renderChartControls(buffer)
	a.renderQuotaDetails(buffer, body)
	if a.unreadOverlay != nil {
		a.unreadOverlay.render(buffer, a, body)
	}
	a.renderPastePreview(buffer, body)
	a.renderConfirm(buffer, body)
	if a.namePrompt != nil {
		a.renderNamePrompt(buffer, body)
	}
	if a.menu == nil {
		a.renderSettings(buffer, body)
	}
	a.renderMenu(buffer, body)
	a.renderThemePicker(buffer, body)
	a.renderCoreSettings(buffer, body)
	if a.panels != nil {
		a.panels.render(buffer, a.look, body)
	}
	a.renderWorkspaceForm(buffer, body)
	if a.rowTool != nil {
		a.rowTool.paint(buffer, a.look, body)
	}
}

// paintTopRule is the dim rule under the tab strip with ┬ where the
// column divider starts.
func paintTopRule(buffer *tui.Buffer, area tui.Rect, divider uint16, look Look) {
	rule := []rune(strings.Repeat("─", int(area.Width)))
	if divider >= area.X && divider < area.Right() {
		rule[divider-area.X] = '┬'
	}
	tui.PaintLeft(buffer, area, tui.StyledLine(string(rule), look.role(clistyle.RoleDim)))
}

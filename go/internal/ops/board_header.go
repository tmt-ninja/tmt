package ops

import (
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The workspace shell's top row (board/view/header.rs paint_shell) and key
// caps (board/keycap.rs). Version, driver and limit observations join when
// their readers are ported.

// controlSpan is a key cap that greys out when its action cannot run.
func (a *boardApp) controlSpan(key, action string) tui.Span {
	cap := keycapSpan(key, false, a.look)
	if action == "" {
		return cap
	}
	bound := false
	for _, bound2 := range a.bindings() {
		bound = bound || uiIs(bound2, action)
	}
	if !a.stripEnabled() || !bound {
		cap.Style = tui.ScreenChip(a.look.Theme, tui.ChipKindSecondary, tui.ChipStateDisabled, a.look.Depth)
	}
	return cap
}

func (a *boardApp) paintShell(buffer *tui.Buffer, area tui.Rect) {
	var attention *topBarAttention
	if snapshot := a.snapshot(); snapshot != nil {
		counts := snapshot.ShellCounts
		complete := counts.Complete && snapshot.Roster.complete() && a.err == nil
		online := "?"
		switch {
		case complete:
			online = strconv.Itoa(counts.Online)
		case counts.Online > 0:
			online = "≥" + strconv.Itoa(counts.Online)
		}
		attention = &topBarAttention{online: online, ascii: a.asciiGlyphs}
	}
	observations := &topBarObservations{now: a.nowMS}
	if a.limitsEnabled() {
		observations.limits = a.limits
		limits, look := a.limits, a.look
		a.clock.mark(a.nowMS, func(now uint64) string {
			return lineText(tui.Line{Spans: limitsLine(limits, true, now, look)}) + "\n" + lineText(tui.Line{Spans: limitsLine(limits, false, now, look)})
		})
	}
	type control struct{ action, key, label string }
	var controls []control
	for _, entry := range [][3]string{{"WorkspaceSnapshots", "w", "Snapshots"}, {"OpenWeb", "g", "Web"}} {
		key := a.uiKey(entry[0], entry[1])
		var keyPtr *string
		if key != "" {
			keyPtr = &key
		}
		controls = append(controls, control{entry[0], key, lineText(keycapLabel(keyPtr, entry[2], false, a.look))})
	}
	var widths []uint16
	if a.snapshot() != nil {
		for _, control := range controls {
			widths = append(widths, uint16(clistyle.DisplayWidth(control.label)+2))
		}
	}
	caption := topBarCaption{layer: a.viewLayer}
	if a.versions != nil {
		version, ops := a.versions.named()
		compact := a.versions.compact()
		caption.version, caption.ops, caption.compact = &version, ops, &compact
	}
	caption.driver = a.driverChip()
	painted := paintTopBar(buffer, area, caption, attention, observations, a.look, widths)
	a.driverChipArea = painted.driver
	if painted.driver != nil && a.terminalKeysOpen() {
		buffer.SetStyle(*painted.driver, roleChip("", clistyle.RoleAccent, a.look).Style.WithModifier(tui.ModifierBold))
	}
	if a.reminders != nil {
		a.reminders.snapshots = tui.Rect{}
	}
	if painted.control == nil {
		return
	}
	controls = controls[:painted.controls]
	enabled := a.stripEnabled()
	buttons := make([]tui.Button, len(controls))
	for index, control := range controls {
		buttons[index] = tui.SecondaryButton(control.label).WithIdle(a.role(clistyle.RoleMuted)).WithEnabled(enabled)
	}
	row := tui.ButtonRow{Theme: a.look.Theme, Depth: a.look.Depth, Align: clistyle.AlignLeft, Active: !a.modalOpen() && !a.searching}
	for index, rect := range row.Paint(buffer, *painted.control, buttons) {
		if rect != nil && enabled && controls[index].action == "OpenWeb" {
			a.webArea = rect
		}
		if rect != nil && enabled && a.reminders != nil && controls[index].action == "WorkspaceSnapshots" {
			a.reminders.snapshots = *rect
		}
		if rect == nil || controls[index].key == "" {
			continue
		}
		tui.PaintLeft(buffer, tui.NewRect(rect.X+1, rect.Y, rect.Width-2, 1), tui.LineFromSpans(a.controlSpan(controls[index].key, controls[index].action)))
	}
}

// scopeLabels are the launch scope chip's wordings, longest first.
func (a *boardApp) scopeLabels() []string {
	scope := a.workspace.Visibility.Scope
	snapshot := a.snapshot()
	if len(scope) == 0 || snapshot == nil {
		return nil
	}
	name := "(unavailable)"
	for _, squad := range snapshot.Roster.Squads {
		if squad.RoomID == scope[0] {
			name = sanitize(squad.Name)
			break
		}
	}
	if len(scope) == 1 {
		return []string{"Scope: " + name, "Scope: 1 squad", "Scope 1"}
	}
	count := strconv.Itoa(len(scope))
	return []string{"Scope: " + name + " +" + strconv.Itoa(len(scope)-1), "Scope: " + count + " squads", "Scope " + count}
}

// tabLine is the workspace tab strip with its key caps.
func (a *boardApp) tabLine(area tui.Rect) (tui.Line, [][2]any) {
	keys := make([]*string, 0, 2)
	for _, entry := range [][2]string{{"Agents", "1"}, {"Activity", "2"}} {
		if key := a.uiKey(entry[0], entry[1]); key != "" {
			keys = append(keys, &key)
		} else {
			keys = append(keys, nil)
		}
	}
	labels := []string{TabAgents.label(), TabActivity.label()}
	selected := int(a.tab)
	if a.liveBoard() {
		labels = append(labels, "Flow", "Rankings", "Reminders")
		for _, shortcut := range []string{"3", "4", "5"} {
			var key *string
			if a.bindings()[shortcut] == nil {
				key = ptr(shortcut)
			}
			keys = append(keys, key)
		}
		if a.reminders != nil {
			selected = 4
		}
		if a.flow.open {
			selected = 2
		}
	}
	line, hits := tabStripLine(labels, keys, selected, area, a.look, false)
	scope := len(a.workspace.Visibility.Scope)
	if line.Width() > int(area.Width) || scope != 0 && line.Width()+clistyle.DisplayWidth(" Scope "+strconv.Itoa(scope)+" × ") > int(area.Width) {
		line, hits = tabStripLine(labels, keys, selected, area, a.look, true)
	}
	// Keep all four pages reachable. Drop unavailable Rankings first,
	// then reduce inactive tabs to keycaps only when they have one.
	if len(labels) == 5 && line.Width() > int(area.Width) && (selected == 4 || !a.instruments(a.screen)) {
		labels[3], keys[3] = "", nil
		line, hits = tabStripLine(labels, keys, selected, area, a.look, true)
		for _, i := range []int{2, 1, 0, 4} {
			if line.Width() <= int(area.Width) {
				break
			}
			if i == selected || keys[i] == nil {
				continue
			}
			labels[i] = ""
			line, hits = tabStripLine(labels, keys, selected, area, a.look, true)
		}
		if line.Width() > int(area.Width) {
			keys[selected] = nil
			line, hits = tabStripLine(labels, keys, selected, area, a.look, true)
		}
	}
	return line, hits
}

// paintTabs paints the strip and, after it, the scope chip that fits.
func (a *boardApp) paintTabs(buffer *tui.Buffer, area tui.Rect) {
	line, hits := a.tabLine(area)
	for _, hit := range hits {
		a.tabHits = append(a.tabHits, tabHit{area: hit[1].(tui.Rect), tab: hit[0].(int)})
	}
	used := uint16(line.Width())
	tui.PaintLeft(buffer, area, line)
	// Rankings toggles the visible leaderboard. Dim it when there is no panel.
	if a.reminders != nil || !a.instruments(a.screen) {
		for i, hit := range a.tabHits {
			if hit.tab == 3 {
				buffer.SetStyle(hit.area, tui.NewStyle().WithModifier(tui.ModifierDim))
				a.tabHits = append(a.tabHits[:i], a.tabHits[i+1:]...)
				break
			}
		}
	}
	if a.reminders != nil || a.flow.open {
		a.paintGoTo(buffer, area, used)
		return
	}
	for _, scope := range a.scopeLabels() {
		label := " " + scope + " "
		width := uint16(clistyle.DisplayWidth(label) + 2)
		if area.Width < satAdd16(used, width) {
			continue
		}
		tui.PaintLeft(buffer, tui.NewRect(area.Right()-width, area.Y, width, 1), tui.LineFromSpans(
			tui.StyledSpan(label, a.role(clistyle.RoleMuted)), tui.StyledSpan("× ", a.role(clistyle.RoleText))))
		area.Width -= width
		break
	}
	a.paintGoTo(buffer, area, used)
	// Keep color customization visible even when the roster is too
	// short for its action bar. The scope chip has priority.
	if area.Height == 0 || a.tab != TabAgents || a.workspace.Selected == nil || a.input != nil || a.searching || a.loading || int(area.Width) < int(used)+14 {
		return
	}
	if b := a.bindings()["p"]; b != nil && !b.Retired {
		return
	}
	line = tui.LineFromSpans(tui.StyledSpan(" p Palette ", a.role(clistyle.RoleReview).WithModifier(tui.ModifierBold)))
	if int(area.Width) >= int(used)+19 && a.look.Depth == clistyle.TrueColor {
		for _, r := range []clistyle.Role{clistyle.RoleAccent, clistyle.RoleWorking, clistyle.RoleWaiting, clistyle.RoleReview} {
			line.Spans = append(line.Spans, tui.StyledSpan("▰", a.role(r)))
		}
	}
	w := uint16(line.Width())
	chip := tui.NewRect(area.Right()-w-1, area.Y, w, 1)
	tui.PaintLeft(buffer, chip, line)
	buffer.SetStyle(chip, a.look.wash(clistyle.RoleReview, 14))
	if a.moving != nil || a.saved.moving != nil {
		buffer.SetStyle(chip, tui.NewStyle().WithModifier(tui.ModifierDim))
		return
	}
	a.agentDock = append(a.agentDock, agentControl{chip, *a.workspace.Selected, "Palette"})
}

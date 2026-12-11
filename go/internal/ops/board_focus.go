package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Agents conversation pane (board/agents_focus.rs) with its section
// rules (board/section_rule.rs) and Talk/Measure control
// (board/talk_measure.rs). Member headers, squad details, provider
// forms, checklist chips, the exchange view and the composer join with
// S5 Talk and S6 Checklist.

type rightTab int

const (
	RightTalk rightTab = iota
	RightMeasure
	RightChecklist
)

func sectionHeading(title string) string { return "── " + singleLine(title) + " " }

func sectionNeeded(title string, noteWidth int) int {
	width := clistyle.DisplayWidth(sectionHeading(title))
	if noteWidth > 0 {
		width += noteWidth + 5
	}
	return width
}

func sectionRuleLine(title string, note tui.Line, width int, focused bool, look Look) tui.Line {
	title = singleLine(title)
	heading := "── " + title + " "
	noteWidth := note.Width() + 4
	titleRole := clistyle.RoleMuted
	if focused {
		titleRole = clistyle.RoleText
	}
	if note.Width() == 0 || clistyle.DisplayWidth(heading)+noteWidth+1 > width {
		prefix := string([]rune("── ")[:min(width, 3)])
		shown := fit(title+" ", min(max(width-clistyle.DisplayWidth(prefix), 0), clistyle.DisplayWidth(title)+1))
		fill := max(width-(clistyle.DisplayWidth(prefix)+clistyle.DisplayWidth(shown)), 0)
		return tui.LineFromSpans(tui.StyledSpan(prefix, look.role(clistyle.RoleDim)), tui.StyledSpan(shown, look.role(titleRole)),
			tui.StyledSpan(strings.Repeat("─", fill), look.role(clistyle.RoleDim)))
	}
	spans := []tui.Span{tui.StyledSpan("── ", look.role(clistyle.RoleDim)), tui.StyledSpan(title+" ", look.role(titleRole)),
		tui.StyledSpan(strings.Repeat("─", width-clistyle.DisplayWidth(heading)-noteWidth), look.role(clistyle.RoleDim)), tui.RawSpan(" ")}
	spans = append(spans, note.Spans...)
	spans = append(spans, tui.StyledSpan(" ──", look.role(clistyle.RoleDim)))
	return tui.LineFromSpans(spans...)
}

func paintSectionRule(buffer *tui.Buffer, area tui.Rect, title string, note tui.Line, focused bool, look Look) {
	area.Height = min(area.Height, 1)
	tui.PaintLeft(buffer, area, sectionRuleLine(title, note, int(area.Width), focused, look))
}

// paintTalkMeasure paints the control at the start of rule and returns
// what is left of it for the title.
func (a *boardApp) paintTalkMeasure(buffer *tui.Buffer, rule tui.Rect, target *OpsTarget, keep int) tui.Rect {
	const lead, minTitle = 2, 14
	type control struct {
		id, label string
		tab       rightTab
		cap       *tui.Span
	}
	var controls []control
	width := 0
	for _, entry := range []struct {
		id, label, action, preferred string
		tab                          rightTab
	}{{"talk", "Talk", "PaneTalk", "T", RightTalk}, {"measure", "Measure", "PaneMeasure", "M", RightMeasure}} {
		var cap *tui.Span
		if key := a.uiKey(entry.action, entry.preferred); key != "" {
			span := a.controlSpan(key, entry.action)
			cap = &span
		}
		controls = append(controls, control{entry.id, entry.label, entry.tab, cap})
		if cap != nil {
			width += cap.Width()
		}
		width += clistyle.DisplayWidth(entry.label) + 3
	}
	if rule.Height == 0 || rule.Width <= lead {
		return rule
	}
	checklistTarget := target != nil && target.Kind == TargetMember && target.HasRoom
	if a.rightTab == RightChecklist && checklistTarget {
		// The active Checklist chip joins with S6; the rule keeps its title.
		return rule
	} else if int(rule.Width) < width+lead+minTitle {
		return rule
	}
	tui.PaintLeft(buffer, tui.NewRect(rule.X, rule.Y, lead, 1), tui.StyledLine("─ ", a.role(clistyle.RoleDim)))
	used := uint16(lead)
	enabled := a.stripEnabled()
	for _, control := range controls {
		if control.cap != nil {
			capWidth := uint16(control.cap.Width())
			tui.PaintLeft(buffer, tui.NewRect(rule.X+used, rule.Y, capWidth, 1), tui.LineFromSpans(*control.cap))
			used += capWidth
		}
		chipWidth := uint16(clistyle.DisplayWidth(control.label) + 3)
		a.paintChips(buffer, tui.NewRect(rule.X+used, rule.Y, chipWidth, 1), []chipGroup{{choices: []chipChoice{{
			id: control.id, actionable: true, text: " " + control.label + " ", gap: " ",
			selected: control.tab == a.rightTab, disabled: !enabled}}}}, a.role(clistyle.RoleMuted))
		used += chipWidth
	}
	// A member's checklist chip joins with S6.
	return tui.NewRect(rule.X+used, rule.Y, rule.Width-used, 1)
}

func selectionMessage(state SelectionState) string {
	switch state {
	case SelectionHidden:
		return "Selected target is hidden by the filter or collapse. Select a visible target explicitly."
	case SelectionMissing:
		return "Selected target no longer exists. Select a new target explicitly."
	case SelectionUnknown:
		return "Selected target could not be observed. Refresh before acting."
	}
	return "Select a squad or agent."
}

// renderFocus paints the conversation pane for the selection.
func (a *boardApp) renderFocus(buffer *tui.Buffer, area tui.Rect) {
	if area.IsEmpty() {
		return
	}
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	muted := func(text string) tui.Line { return tui.StyledLine(text, a.role(clistyle.RoleMuted)) }
	y := area.Y
	line := func(bounds tui.Rect, text tui.Line) {
		if y < bounds.Bottom() {
			tui.PaintLeft(buffer, tui.NewRect(bounds.X, y, bounds.Width, 1), text)
			y++
		}
	}
	rule := func(title string, note tui.Line) {
		if satSub16(area.Bottom(), y) < 2 {
			y = area.Bottom()
			return
		}
		at := tui.NewRect(area.X, y, area.Width, 1)
		if y == area.Y {
			at = a.paintTalkMeasure(buffer, at, nil, 0)
		}
		paintSectionRule(buffer, at, title, note, false, a.look)
		y++
	}
	if !a.selectionVisible() {
		rule("Selection", tui.Line{})
		line(area, muted(selectionMessage(a.selectionState())))
		return
	}
	selected := *a.workspace.Selected
	if selected.Kind == TargetSquad || selected.Kind == TargetMember {
		// Squad and member panes join with S5 Talk.
		return
	}
	title := "Selection unavailable"
	if raw := snapshot.Rows[selected]; raw != nil {
		if name, ok := Str(raw.Get("name")); ok {
			title = name
		}
	}
	// Line::styled styles the line, not its span: the note's span keeps no style.
	note := tui.Line{Spans: []tui.Span{tui.RawSpan("—")}, Style: a.role(clistyle.RoleMuted)}
	titleRule := a.paintTalkMeasure(buffer, tui.Rect{X: area.X, Y: area.Y, Width: area.Width, Height: min(area.Height, 1)}, &selected, sectionNeeded(title, note.Width()))
	paintSectionRule(buffer, titleRule, title, note, a.focused() == PaneReplies, a.look)
	contentY := min(area.Y+1, area.Bottom())
	metadata := tui.NewRect(area.X, contentY, area.Width, satSub16(satSub16(area.Bottom(), contentY), 2))
	y = metadata.Y
	if selected.Kind == TargetPool {
		line(metadata, muted(" Common pool · select a member to read its exchanges."))
		y = min(y+1, metadata.Bottom())
	}
	if area.Bottom() <= y {
		return
	}
	if y == area.Y+1 {
		y = min(y+1, area.Bottom())
	} else {
		rule("Conversation", tui.Line{})
	}
	line(area, muted(" No current recipient observed."))
}

package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The conversation and the member details opened from row actions.
type rightTab int

const (
	RightTalk rightTab = iota
	RightMeasure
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
	if a.showSavedSummary(buffer, area) {
		return
	}
	if _, row := a.selectedTerminal(); row != nil {
		a.renderTerminalPanel(buffer, area)
		return
	}
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	look := a.look
	w := &paneWriter{app: a, buffer: buffer, area: area, y: area.Y}
	retained := a.retainedSearchTarget()
	if retained == nil && !a.selectionVisible() {
		w.rule(area, "Selection", tui.Line{})
		w.line(area, neutralLine(selectionMessage(a.selectionState()), look))
		return
	}
	selected := *a.workspace.Selected
	raw := snapshot.Rows[selected]
	title := "Selection unavailable"
	if name, ok := Str(raw.Get("name")); raw != nil && ok {
		title = name
	}
	var squad *OpsSquad
	if selected.Kind == TargetSquad || selected.Kind == TargetMember && selected.HasRoom {
		for index := range snapshot.Roster.Squads {
			if snapshot.Roster.Squads[index].RoomID == selected.Room {
				squad = &snapshot.Roster.Squads[index]
			}
		}
	}
	recipient := a.messageTarget()
	if retained != nil {
		recipient = a.previewMember()
	}
	var row *Object
	if recipient != nil && snapshot.Roster.contains(*recipient) {
		row = snapshot.Rows[*recipient]
	}
	var note tui.Line
	switch {
	case selected.Kind == TargetSquad && squad == nil:
		note = neutralLine("unavailable", look)
	case selected.Kind == TargetSquad:
		unique := map[string]bool{}
		for _, id := range squad.Members {
			unique[id] = true
		}
		waiting := 0
		for _, state := range squad.MemberStates {
			if state.Waiting {
				waiting++
			}
		}
		partial := "~"
		if squad.Observation == ObservationComplete {
			partial = ""
		}
		spans := []tui.Span{tui.StyledSpan(partial+itoa(len(unique))+" "+plural(len(unique), "member", "members"), look.role(clistyle.RoleMuted))}
		if waiting > 0 {
			spans = append(spans, tui.RawSpan(" · "), stateMark(ptr("waiting"), look, a.glyphs()), tui.StyledSpan(" "+partial+itoa(waiting)+" waiting", look.role(clistyle.RoleMuted)))
		}
		note = tui.LineFromSpans(spans...)
	default:
		note = a.memberState(selected, max(int(area.Width)-8, 0))
		if snapshot.Roster.memberTargetRow(selected) == nil {
			note = neutralLine("—", look)
		}
	}
	var contentY uint16
	if selected.Kind == TargetMember && raw != nil {
		contentY = a.renderMemberHeader(buffer, area, title, raw, selected, squad)
	} else {
		titleRule := tui.NewRect(area.X, area.Y, area.Width, 1)
		paintSectionRule(buffer, titleRule, title, note, a.focused() == PaneReplies, look)
		contentY = min(area.Y+1, area.Bottom())
	}
	if a.rightTab == RightTalk && a.input == nil && selected.Kind == TargetMember && len(snapshot.memberForms(selected.Identity)) > 0 {
		// An open provider form takes the conversation's place.
		lines := a.formLines(snapshot, selected.Identity, raw, area.Width)
		a.conversation.active = nil
		label := a.providerAnswerHint()
		if label != "" && satSub16(area.Bottom(), contentY) < 2 {
			label = ""
		}
		if label != "" {
			hit := tui.NewRect(area.X+1, contentY, min(uint16(clistyle.DisplayWidth(label)), satSub16(area.Width, 1)), 1)
			if !hit.IsEmpty() {
				if !a.modalOpen() {
					a.providerAnswer.actionHit = &hit
				}
				tui.PaintLeft(buffer, hit, tui.StyledLine(label, look.role(clistyle.RoleLink)))
			}
			contentY++
		}
		a.showLines(buffer, PaneReplies, tui.NewRect(area.X, contentY, area.Width, satSub16(area.Bottom(), contentY)), lines)
		return
	}
	plain := row != nil && row.Get("plainProgram") != nil
	projection := a.composerProjection()
	admitted := retained == nil && !plain && projection != nil && (projection.key != nil) && a.composerStart() != ""
	reserved := uint16(2)
	padded := composerPadded(a.screen.Height)
	if admitted {
		reserved = composerRows(projection.text, satSub16(area.Width, composerGutter*2), padded) + 3
	}
	metadata := tui.NewRect(area.X, contentY, area.Width, satSub16(satSub16(area.Bottom(), contentY), reserved))
	w.y = metadata.Y
	switch selected.Kind {
	case TargetSquad:
		a.renderSquadPane(w, metadata, squad, row)
	case TargetPool:
		w.line(metadata, neutralLine(" Common pool · select a member to read its exchanges.", look))
		w.blank(metadata)
	}
	if area.Bottom() <= w.y {
		return
	}
	memberHeader := selected.Kind == TargetMember && raw != nil
	if !memberHeader && w.y == area.Y+1 {
		w.blank(area)
	} else if !memberHeader || a.conversation.screenMode {
		var spinner tui.Line
		title := "Conversation"
		if recipient != nil {
			if glyph := a.conversationSpinner(*recipient); glyph != nil {
				spinner = neutralLine(*glyph, look)
			}
			if a.conversation.screenMode && retained == nil {
				title = a.screenTitle(*recipient, int(area.Width))
			}
		}
		w.rule(area, title, spinner)
	}
	if recipient == nil {
		w.line(area, neutralLine(" No current recipient observed.", look))
		return
	}
	available := satSub16(area.Bottom(), w.y)
	input := uint16(0)
	if admitted {
		input = min(composerRows(projection.text, satSub16(area.Width, composerGutter*2), padded), available)
	}
	gap := uint16(0)
	if input > 0 && available > input {
		gap = 1
	}
	content := tui.NewRect(area.X, w.y, area.Width, satSub16(available, input+gap))
	if a.conversation.screenMode && retained == nil {
		// The live screen takes the exchanges' place; the composer below stays.
		a.renderScreen(buffer, content, *recipient)
		if admitted {
			band := tui.NewRect(area.X+min(area.Width, composerGutter), area.Bottom()-input, satSub16(area.Width, composerGutter*2), input)
			a.inputBand = &band
		}
		return
	}
	if selected.Kind == TargetMember {
		content = a.paintKeptReplies(buffer, content, selected.Identity, retained == nil)
	}
	// The working status line (#8040) is pinned to the transcript area's
	// last row, above the composer, whatever the reader has scrolled to.
	if status := a.workingStatusFor(*recipient); status != "" && content.Height >= 2 {
		content.Height--
		paintWorkingStatus(buffer, tui.NewRect(content.X, content.Bottom(), content.Width, 1), status, look)
	}
	height := min(a.exchangeHeight(area.Width, *recipient), content.Height)
	a.renderExchange(buffer, tui.NewRect(content.X, content.Y, content.Width, height), *recipient, retained == nil)
	if admitted {
		band := tui.NewRect(area.X+min(area.Width, composerGutter), area.Bottom()-input, satSub16(area.Width, composerGutter*2), input)
		a.inputBand = &band
	}
}

func itoa(value int) string { return strconv.Itoa(value) }

type workspaceHitKind uint8

const (
	hitMemberNotes workspaceHitKind = iota
	hitHostAction
	hitRoomChecklist
	hitUsageMember
)

// The owner is the selection that produced the control. A usage row also
// names a destination, which may disappear independently of its squad.
type workspaceActionHit struct {
	area        tui.Rect
	owner       OpsTarget
	kind        workspaceHitKind
	action      *Action
	destination OpsTarget
}

func (a *boardApp) workspaceActionMouse(event tui.MouseEvent) bool {
	if !left(event, tui.MouseDown) || a.modalOpen() {
		return false
	}
	for _, hit := range a.workspaceActions {
		if !hit.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			continue
		}
		if a.workspace.Selected == nil || *a.workspace.Selected != hit.owner || !a.selectionVisible() {
			a.say("The selected row changed. Select it again before using this control.")
			return true
		}
		switch hit.kind {
		case hitMemberNotes:
			a.openNotesFromInput()
		case hitHostAction:
			a.perform(hit.action)
		case hitRoomChecklist:
			a.openRoomChecklist(hit.owner.Room)
		case hitUsageMember:
			a.revealWorkspaceTarget(hit.destination)
		}
		return true
	}
	return false
}

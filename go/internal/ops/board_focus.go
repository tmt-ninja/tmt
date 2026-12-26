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
	a.conversation.resized(buffer.Area)
	w := &paneWriter{app: a, buffer: buffer, area: area, y: area.Y}
	retained := a.retainedSearchTarget()
	if retained == nil && !a.selectionVisible() {
		w.rule(area, "Selection", tui.Line{})
		w.line(area, neutralLine(selectionMessage(a.selectionState()), look))
		return
	}
	selected := *a.workspace.Selected
	if selected.Kind == TargetPool && retained == nil && a.tab == TabAgents {
		a.renderPool(w, area)
		return
	}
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
		// The squad masthead owns the title, counts and lead together.
	default:
		note = a.memberState(selected, max(int(area.Width)-8, 0))
		if snapshot.Roster.memberTargetRow(selected) == nil {
			note = neutralLine("—", look)
		}
	}
	var contentY uint16
	if selected.Kind == TargetMember && raw != nil {
		if a.onlyUs && a.rightTab == RightTalk && !a.conversation.screenMode && retained == nil && recipient != nil {
			a.exchangeHeight(area.Width, *recipient) // the header says how many messages this transcript leaves out
		}
		contentY = a.renderMemberHeader(buffer, area, title, raw, selected, squad)
		if conflict := a.conflictOf(selected.Identity); conflict != nil && contentY < area.Bottom() {
			tui.PaintLeft(buffer, tui.NewRect(area.X, contentY, area.Width, 1), a.conflictLine(conflict, int(area.Width)))
			contentY++
		}
	} else if selected.Kind == TargetSquad && squad != nil {
		contentY = area.Y
	} else {
		titleRule := tui.NewRect(area.X, area.Y, area.Width, 1)
		paintSectionRule(buffer, titleRule, title, note, a.focused() == PaneReplies, look)
		contentY = min(area.Y+1, area.Bottom())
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
		if selected.Kind == TargetSquad && recipient != nil && row != nil {
			if name, ok := Str(row.Get("name")); ok {
				title += "  ·  " + singleLine(name)
			}
		}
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
	// Reading replaces the transcript, but keeps the agent and bookmark
	// in view. Do not leave composer or history hits behind the page.
	if selected.Kind == TargetMember && a.kept.full && a.kept.owns(selected.Identity) && !a.conversation.screenMode && retained == nil {
		a.paintKeptReplies(buffer, tui.NewRect(area.X, w.y, area.Width, available), selected.Identity, true)
		if a.kept.full {
			return
		}
	}
	input := uint16(0)
	a.glance.tight = false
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
	// An open form docks above the composer; the chat that led to it stays.
	if selected.Kind == TargetMember && a.rightTab == RightTalk && retained == nil {
		if card := a.openForm(snapshot, selected.Identity); card != nil {
			// A form that does not fit takes the message field's padding, and
			// then the row between them.
			tighten := func(fits, fitsBare func(*formCard, tui.Rect) bool) {
				if input == 0 || a.glance.tight || fits(card, content) {
					return
				}
				a.glance.tight = true
				bare := min(composerRows(projection.text, satSub16(area.Width, composerGutter*2), false), input)
				content.Height += input - bare
				input = bare
				if !fitsBare(card, content) {
					content.Height += gap
				}
			}
			if card.ask != nil {
				tighten(a.askFits, a.askFits)
				a.fitAsk(card, content)
			}
			tighten(a.formFits, a.formFitsBare)
			content = a.paintFormCard(buffer, content, card)
		}
	}
	// The working status line (#8040) has the row between the transcript and
	// the composer, whatever the reader has scrolled to. It takes no row from
	// the text, so a turn that starts or ends does not move the chat.
	status := a.workingStatusFor(*recipient)
	if status != "" && content.Height >= 2 && content.Width >= 4 {
		a.conversation.statusShown = true
		if gap == 0 {
			content.Height-- // no composer, and so no row before it
		}
	}
	height := min(a.exchangeHeight(area.Width, *recipient), content.Height)
	a.renderExchange(buffer, tui.NewRect(content.X, content.Y, content.Width, height), *recipient, retained == nil)
	if retained == nil {
		a.fillChat(buffer, content, height)
	}
	between := tui.NewRect(content.X, content.Bottom(), content.Width, 1)
	if send := a.conversation.sendNowBetween; send != nil && gap > 0 {
		// A chat that fills its pane has no row of its own for Send now.
		chip := between
		chip.Width = min(between.Width/2, sendNowMaxWidth)
		chip.X = between.Right() - chip.Width
		between.Width -= chip.Width
		name, _ := Str(a.targetRow(*recipient).Get("name"))
		a.paintSendNowChip(buffer, chip, send, name)
	}
	if a.conversation.statusShown {
		a.paintWorkingStatus(buffer, between, status, *recipient)
	}
	if a.tab == TabAgents && (selected.Kind == TargetMember || selected.Kind == TargetSquad) && retained == nil && height <= 1 && a.conversationRefresh(*recipient) == refreshCurrent {
		if rendered := a.conversation.session(keyOf(a.viewerID(), recipient.Identity)).rendered; rendered != nil && rendered.emptyHistory {
			a.paintAgentIntro(buffer, content, *recipient)
		}
	}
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
	hitSquadTimers
	hitSquadIdle
	hitPoolEntry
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
		case hitSquadTimers:
			a.workspaceAction("Timers")
		case hitSquadIdle:
			a.openIdleAlert(&hit.owner.Room)
		case hitPoolEntry:
			for i, r := range a.rows() {
				if r.Target == hit.destination {
					a.workspaceSelect(i)
					a.focus = 0
					a.lastClick = nil
					return true
				}
			}
			a.say("This row is no longer visible.")
		case hitUsageMember:
			a.revealWorkspaceTarget(hit.destination)
		}
		return true
	}
	return false
}

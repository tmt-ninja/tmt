package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Close and delete (board/workspace/close_member): Core's verified stop and
// guarded remove, never host state. The requests join with the input
// port's action lane, which hands their outcomes here.

type closeStep int

const (
	closeStepStop closeStep = iota
	closeStepDelete
)

// closeOutcome is close_member::Outcome: removed, changed or refused.
type closeOutcome struct {
	kind       string // removed, changed, refused
	step       closeStep
	err        *SquadError
	paneReason *string
}

// closeDialog is the Close state on a RemoveMember draft.
type closeDialog struct {
	result *closeOutcome
	// closeAndDelete: the reviewed request stops the agent before deleting.
	closeAndDelete bool
	// squad is set when this dialog deletes a squad rather than one member.
	squad *frozenSquad
	// viewer is who opened the review; another viewer cannot submit it.
	viewer *string
	// painted are the actions the last paint drew, slot for slot with hits.
	painted []closeAct
	hits    tui.DialogHits
}

type closeAct int

const (
	actDelete closeAct = iota
	actDeleteAndPublish
	actDeleteIdentity
	actJump
	actCancel
	actClose
)

func (a closeAct) label() string {
	return [...]string{"Delete", "Delete and publish", "Delete identity", "Jump to pane", "Cancel", "Close"}[a]
}

func (a closeAct) hintLabel() string {
	return [...]string{"delete", "delete and publish", "delete identity", "jump to pane", "cancel", "close"}[a]
}

func closeActions(draft *workspaceDraft, jump, publish bool) []closeAct {
	if draft.stage == stagePending {
		return []closeAct{actClose}
	}
	switch result := draft.close.result; {
	case result != nil && result.kind == "refused" && jump:
		return []closeAct{actDeleteIdentity, actJump, actCancel}
	case result != nil && result.kind == "refused":
		return []closeAct{actDeleteIdentity, actCancel}
	case result != nil:
		return []closeAct{actClose}
	case publish:
		return []closeAct{actDeleteAndPublish, actDelete, actCancel}
	}
	return []closeAct{actDelete, actCancel}
}

func closeHint(act closeAct, choices int) string {
	if choices > 1 {
		return "⏎ " + act.hintLabel() + " · Tab / ←→ choose"
	}
	return "⏎ " + act.hintLabel()
}

type closeLine struct {
	text string
	role clistyle.Role
}

func closeText(draft *workspaceDraft, jump bool) []closeLine {
	var rows []closeLine
	push := func(text string, role clistyle.Role) { rows = append(rows, closeLine{text, role}) }
	if squad := draft.close.squad; squad != nil && draft.stage != stagePending {
		for _, line := range squad.review() {
			push(line, clistyle.RoleText)
		}
		return rows
	}
	name := ""
	if draft.member != nil {
		name = draft.member.Name
	}
	switch result := draft.close.result; {
	case draft.stage == stagePending:
		push("◌ Checking and applying the reviewed operation…", clistyle.RoleWaiting)
		push("Closing this dialog keeps the operation running. Nothing is retried.", clistyle.RoleMuted)
	case result != nil && result.kind == "changed":
		push("✕ "+name+" changed or was removed; reopen to retry.", clistyle.RoleBlocked)
		push("No same-name successor is selected and nothing is retried.", clistyle.RoleMuted)
		if result.paneReason != nil {
			push("Pane left open · "+*result.paneReason, clistyle.RoleMuted)
		}
	case result != nil:
		verb := "delete"
		if result.step == closeStepStop {
			verb = "stop"
		}
		push("✕ Could not "+verb+" "+name, clistyle.RoleBlocked)
		err := result.err
		signalled := err.Signalled
		switch {
		case result.step == closeStepStop && err.Code == "RESUME_UNAVAILABLE" && signalled != nil && !*signalled:
			push("No recorded agent session · nothing was signalled.", clistyle.RoleText)
			push("Delete may follow; Core checks it.", clistyle.RoleText)
		case err.Code == "AGENT_RUNNING":
			push("Core could not confirm it stopped.", clistyle.RoleText)
			if jump {
				push("Quit it in its pane, then choose Delete identity.", clistyle.RoleText)
			} else {
				push("Wait for it to stop, then choose Delete identity.", clistyle.RoleText)
			}
		case result.step == closeStepDelete:
			stopped := ""
			if result.paneReason != nil || draft.close.closeAndDelete {
				stopped = "Agent stopped. "
			}
			push(stopped+"Deletion was not confirmed: "+err.Message, clistyle.RoleBlocked)
			push("Delete asks Core to check again; nothing is retried automatically.", clistyle.RoleText)
		default:
			push(err.Message, clistyle.RoleBlocked)
			switch {
			case signalled != nil && *signalled && jump:
				push("A stop was requested. Quit it in its pane, or wait for the stop to finish.", clistyle.RoleMuted)
			case signalled != nil && *signalled:
				push("A stop was requested. Wait for it to finish before deleting.", clistyle.RoleMuted)
			case signalled != nil:
				push("Nothing was signalled.", clistyle.RoleMuted)
			default:
				push("Whether a stop was requested is unknown.", clistyle.RoleMuted)
			}
			if signalled == nil || !*signalled {
				push("Delete may follow; Core checks it.", clistyle.RoleText)
			}
		}
		if result.paneReason != nil {
			push("Pane left open · "+*result.paneReason, clistyle.RoleMuted)
		}
	default:
		push("✕  "+name+" stops and leaves the board.", clistyle.RoleBlocked)
		push("✓  Its conversation and notes are kept.", clistyle.RoleWorking)
	}
	return rows
}

// drawnFocus keeps an enabled focused button, else Cancel or Close.
func drawnFocus(focus tui.DialogState, acts []closeAct, buttons []tui.Button) tui.DialogState {
	if index, ok := focus.Button(buttons); ok && buttons[index].IsEnabled() {
		return focus
	}
	for index, act := range acts {
		if (act == actCancel || act == actClose) && buttons[index].IsEnabled() {
			return tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons, Index: index}}
		}
	}
	return tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons}}
}

func (a *boardApp) renderCloseMember(buffer *tui.Buffer, draft *workspaceDraft, body tui.Rect) {
	look := a.look
	compact := body.Height < 8 || body.Width < 34
	if compact {
		body = buffer.Area
	}
	// Jump to pane joins with Talk's agent references.
	pane := false
	title := ""
	if squad := draft.close.squad; squad != nil {
		title = "Delete squad " + squad.room.name
	} else {
		title = "Delete " + draft.member.Name
	}
	content := []closeLine{{"Enlarge to review · Esc close", clistyle.RoleMuted}}
	if !compact {
		content = closeText(draft, pane)
	}
	publish := false
	if squad := draft.close.squad; !compact && draft.stage == stageReview && squad != nil && squad.lead {
		var lines []string
		switch {
		case !squad.read:
			lines = []string{"Checking the leads update. Delete alone keeps Core's leads."}
		case squad.publicationErr != nil:
			lines = []string{"The leads update is unavailable. Delete keeps Core's leads."}
		default:
			lines = squad.publication.deletionLines()
			measurement := tui.Dialog{Title: title, Kind: tui.DialogConfirm, Placement: tui.PlacementCenter,
				Buttons: []tui.Button{tui.SecondaryButton("Cancel")}}.Areas(body, [2]uint16{90, 30}, false)
			count := 0
			for _, line := range content {
				count += len(noteWrap(line.text, int(measurement.Content.Width)))
			}
			for _, line := range lines {
				count += len(noteWrap(line, int(measurement.Content.Width)))
			}
			publish = count <= int(measurement.Content.Height)
			if !publish {
				lines = []string{"The leads update does not fit here. Delete keeps Core's leads."}
			}
		}
		for _, line := range lines {
			content = append(content, closeLine{line, clistyle.RoleMuted})
		}
	}
	acts := []closeAct{actCancel}
	if !compact {
		acts = closeActions(draft, pane, publish)
	}
	makeDialog := func(enabled bool) tui.Dialog {
		dialog := tui.Dialog{Title: title, Kind: tui.DialogConfirm, Placement: tui.PlacementCenter}
		for _, act := range acts {
			switch act {
			case actCancel, actClose:
				dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton(act.label()))
			case actJump:
				dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton(act.label()).WithEnabled(enabled && pane))
			default:
				dialog.Buttons = append(dialog.Buttons, tui.PrimaryButton(act.label()).WithDestructive(true).WithEnabled(enabled))
			}
		}
		return dialog
	}
	dialog := makeDialog(false)
	probe := dialog.Areas(body, [2]uint16{90, 30}, false)
	widest := ""
	if !compact {
		for _, act := range acts {
			if hint := closeHint(act, len(acts)); len([]rune(hint)) > len([]rune(widest)) {
				widest = hint
			}
		}
	}
	dialog.Hints = widest
	hintInContent := !compact && dialog.FooterWidth() > probe.Footer.Width
	if hintInContent {
		dialog.Hints = ""
	}
	width := max(clistyle.DisplayWidth(title)+2, int(dialog.FooterWidth()), clistyle.DisplayWidth(widest))
	for _, line := range content {
		width = max(width, clistyle.DisplayWidth(line.text))
	}
	width = min(width+4, 90)
	var lines []closeLine
	for _, line := range content {
		for _, wrapped := range noteWrap(safe(line.text), int(min(probe.Content.Width, uint16(max(width-4, 0))))) {
			lines = append(lines, closeLine{wrapped, line.role})
		}
	}
	rows := len(lines)
	if hintInContent {
		rows++
	}
	areas := dialog.Areas(body, [2]uint16{uint16(width), uint16(min(rows+4, 0xffff))}, false)
	readable := !compact && areas.Content.Width >= 20 && rows <= int(areas.Content.Height)
	dialog = makeDialog(readable)
	review := drawnFocus(draft.review, acts, dialog.Buttons)
	if index, ok := review.Button(dialog.Buttons); !compact && ok && dialog.Buttons[index].IsEnabled() {
		choices := 1
		if readable {
			choices = len(acts)
		}
		hint := closeHint(acts[index], choices)
		if hintInContent {
			lines = append(lines, closeLine{hint, clistyle.RoleMuted})
		} else {
			dialog.Hints = hint
		}
	}
	draft.scroll.Update(areas.Content, len(lines), nil)
	hits := dialog.Paint(areas, &review, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, draft.stage == stageReview)
	if index, ok := review.Button(dialog.Buttons); ok && index < len(acts) && dialog.Buttons[index].IsEnabled() {
		role := clistyle.RoleAccent
		if acts[index] == actDelete || acts[index] == actDeleteAndPublish || acts[index] == actDeleteIdentity {
			role = clistyle.RoleBlocked
		}
		a.focusButton(buffer, hits, index, role)
	}
	a.inputBand = &areas.Outer
	draft.close.painted, draft.close.hits = acts, hits
	for i := 0; i < int(areas.Content.Height) && draft.scroll.Offset()+i < len(lines); i++ {
		line := lines[draft.scroll.Offset()+i]
		tui.PaintLeft(buffer, tui.NewRect(areas.Content.X, areas.Content.Y+uint16(i), areas.Content.Width, 1), tui.StyledLine(line.text, look.role(line.role)))
	}
	if areas.Position.Height > 0 && draft.scroll.Limit() > 0 {
		tui.PaintLeft(buffer, areas.Position, tui.StyledLine("Read · "+draft.scroll.Position(), look.role(clistyle.RoleMuted)))
	}
	var controls [4]*tui.Rect
	for i, rect := range hits.Buttons {
		if i < 3 && dialog.Buttons[i].IsEnabled() {
			controls[i] = rect
		}
	}
	draft.controls = controls
}

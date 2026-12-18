package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The staged workspace form's dialog (board/workspace/render.rs dialog).

func wholeHints(hints [][2]string, width uint16) string {
	keys := make([]tui.KeyHint, len(hints))
	for i, hint := range hints {
		keys[i] = tui.KeyHint{Key: hint[0], Description: hint[1]}
	}
	return tui.Footer(keys, width, " · ")
}

// reviewHints: the action's key and verb, extra keys, then Esc. The action
// key is ⏎ while the cursor is on it, else ← then ⏎.
func (d *workspaceDraft) reviewHints(onApply bool) [][2]string {
	label := ""
	if d.operation != nil {
		label = d.operation.confirmLabel()
	}
	verb := map[string]string{"Rename": "rename", "Leave squad": "leave", "Create squad": "create", "Add member": "add", "Add": "add",
		"Set lead": "set lead", "Clear lead": "clear lead", "Move": "move", "Publish leads": "publish", "Preview again": "preview",
		"Close and delete": "delete"}[label]
	if verb == "" {
		verb = "apply"
	}
	key := "← ⏎"
	if onApply {
		key = "⏎"
	}
	hints := [][2]string{{key, verb}}
	if _, ok := d.reviewCommand(); ok {
		hints = append(hints, [2]string{"c", "copy"})
	}
	return append(hints, [2]string{"Esc", "cancel"})
}

func (a *boardApp) renderWorkspaceForm(buffer *tui.Buffer, body tui.Rect) {
	draft := a.form
	if draft == nil || !draft.shown {
		return
	}
	if draft.close != nil {
		a.renderCloseMember(buffer, draft, body)
		return
	}
	draft.invalidate()
	look := a.look
	short := body.Height < 8
	crud := draft.kind == kindRenameMember || draft.kind == kindRemoveMember || draft.offerDelete
	placement, bounds := tui.PlacementCenter, body
	if short {
		placement, bounds = tui.PlacementBody, buffer.Area
	}
	fields := draft.stage == stageFields
	publication := draft.operation != nil && (draft.operation.publish != nil || draft.operation.preview != nil)
	review := draft.stage == stageReview || draft.stage == stageResult && draft.operation != nil && draft.operation.preview != nil
	var text string
	switch draft.stage {
	case stageFields:
		if a.input != nil {
			text = a.input.prompt
			if draft.kind == kindRenameMember {
				text = "New agent name"
			}
		}
	case stageReview:
		text = draft.reviewText()
	case stagePending:
		if publication {
			text = "Pending: checking the frozen leads intent.\n" + draft.reviewText()
		} else {
			text = "Pending: checking and applying the frozen operation.\n" + draft.reviewText() + "\nNo automatic retry."
		}
	case stageResult:
		text = draft.result
	}
	var order []reviewButton
	switch {
	case review || fields:
		order = draft.buttons()
	default:
		order = []reviewButton{buttonCancel}
	}
	applyLabel := ""
	if draft.operation != nil {
		applyLabel = draft.operation.confirmLabel()
		if draft.offerDelete && draft.room != nil {
			applyLabel = "Leave " + draft.room.name
		}
	}
	if fields {
		applyLabel = "Review"
	}
	kind := tui.DialogConfirm
	if fields {
		kind = tui.DialogForm
	}
	dialog := tui.Dialog{Title: draft.title(), Kind: kind, Placement: placement}
	for _, slot := range order {
		switch slot {
		case buttonApply:
			dialog.Buttons = append(dialog.Buttons, tui.PrimaryButton(applyLabel).WithDestructive(draft.kind == kindRemove))
		case buttonDelete:
			dialog.Buttons = append(dialog.Buttons, tui.PrimaryButton(kindRemoveMember.label()).WithDestructive(true))
		case buttonCancel:
			label := "Close"
			if review || fields {
				label = "Cancel"
			}
			dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton(label))
		default:
			dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton("Discard"))
		}
	}
	// x's choice shortens its labels rather than lose a button on a narrow board.
	if review && draft.offerDelete {
		room := int(min(bounds.Width, 80)) - 4
		for _, short := range [][2]string{{"Leave squad", kindRemoveMember.label()}, {"Leave", "Delete"}} {
			if int(dialog.FooterWidth()) <= room {
				break
			}
			dialog.Buttons[0] = tui.PrimaryButton(short[0]).WithDestructive(true)
			dialog.Buttons[1] = tui.PrimaryButton(short[1]).WithDestructive(true)
		}
	}
	hints := [][2]string{{"Esc", "close"}, {"Read:", "arrows/PgUp/PgDn"}, {"no", "automatic retry"}}
	switch {
	case review:
		hints = draft.reviewHints(false)
	case fields:
		hints = [][2]string{{"Tab", "move"}, {"Esc", "cancel"}}
	}
	dialog.Hints = wholeHints(hints, 200)
	wide := max(clistyle.DisplayWidth(dialog.Title)+4, int(dialog.FooterWidth()))
	if fields {
		wide = max(wide, 40)
	}
	for _, line := range strings.Split(text, "\n") {
		wide = max(wide, clistyle.DisplayWidth(line))
	}
	width := uint16(min(wide+4, 80))
	modal := tui.Modal{Title: draft.title(), Placement: placement}
	// CRUD dialogs keep two cells of body margin on every edge.
	areasFor := func(height uint16) tui.ModalAreas {
		if crud && !short {
			w := min(width, bounds.Width-min(bounds.Width, 4))
			h := min(height, bounds.Height-min(bounds.Height, 4))
			return tui.Modal{Title: draft.title(), Placement: tui.PlacementBody}.Areas(
				tui.NewRect(bounds.X+(bounds.Width-w)/2, bounds.Y+(bounds.Height-h)/2, w, h), [2]uint16{w, h}, true, false)
		}
		return modal.Areas(bounds, [2]uint16{width, height}, true, false)
	}
	probe := areasFor(26)
	renameID := ""
	if draft.operation != nil && draft.operation.rename != nil {
		renameID = "ID " + draft.operation.rename.identityID
	}
	type painted struct {
		text string
		role clistyle.Role
	}
	var lines []painted
	for _, line := range strings.Split(text, "\n") {
		role := clistyle.RoleText
		if draft.offerDelete && strings.HasPrefix(line, "Stays in") {
			role = clistyle.RoleWorking
		}
		if draft.offerDelete && strings.HasPrefix(line, "Close and delete") {
			role = clistyle.RoleWaiting
		}
		if renameID != "" && line == renameID {
			role = clistyle.RoleMuted
		}
		for _, wrapped := range noteWrap(safe(line), int(probe.Content.Width)) {
			lines = append(lines, painted{wrapped, role})
		}
	}
	editorRows := 0
	if fields {
		editorRows = 1
		if a.input != nil {
			editorRows = min(max(len(*a.input.text.Layout(max(satSub16(probe.Content.Width, 2), 1)).Lines), 1), 6)
		}
	}
	demand := uint16(min(max(len(lines), 1)+editorRows+4, 26))
	areas := areasFor(demand)
	a.inputBand = &areas.Outer
	readable := areas.Content.Height > 1
	complete := readable && len(lines) <= int(areas.Content.Height)
	compact := publication && review && len(lines) > int(areas.Content.Height)
	if compact {
		dialog.Title, dialog.Buttons, dialog.Hints = "Enlarge to review · Esc close", []tui.Button{tui.SecondaryButton("Cancel")}, ""
	} else {
		for i, slot := range order {
			enabled := !review || readable
			if slot == buttonApply {
				enabled = applyLabel != "" && readable && (!(draft.kind == kindRenameMember || draft.kind == kindRemove) || complete)
			}
			dialog.Buttons[i] = dialog.Buttons[i].WithEnabled(enabled)
		}
		dialog.Hints = ""
	}
	var state tui.DialogState
	switch {
	case compact:
		state = tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons}}
	case review:
		state = draft.review
	default:
		focused := buttonCancel
		has := !fields
		if fields && draft.fieldsButton != nil {
			focused, has = *draft.fieldsButton, true
		}
		index := len(order)
		for i, slot := range order {
			if has && slot == focused {
				index = i
				break
			}
		}
		state = tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons, Index: index}}
	}
	hits := dialog.Paint(areas, &state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, draft.kind == kindRemove && !draft.offerDelete)
	if i := state.Focus.Index; i < len(dialog.Buttons) && dialog.Buttons[i].IsEnabled() {
		role := clistyle.RoleAccent
		if draft.offerDelete && order[i] == buttonDelete {
			role = clistyle.RoleBlocked
		}
		a.focusButton(buffer, hits, i, role)
	}
	if !compact {
		start := areas.Footer.X
		for _, area := range hits.Buttons {
			if area != nil {
				start = max(start, area.Right())
			}
		}
		start = min(start+2, areas.Footer.Right())
		available := areas.Footer.Right() - start
		footer := wholeHints(hints, available)
		if review && state.Focus.Kind == tui.FocusButtons && state.Focus.Index == 0 {
			footer = wholeHints(draft.reviewHints(true), available)
		}
		if review && draft.offerDelete && state.Focus.Kind == tui.FocusButtons && state.Focus.Index > 0 {
			word := map[reviewButton]string{buttonDelete: "delete", buttonCancel: "cancel"}[order[state.Focus.Index]]
			footer = wholeHints([][2]string{{"⏎", word}, {"Esc", "cancel"}}, available)
		}
		tui.PaintRight(buffer, tui.NewRect(start, areas.Footer.Y, available, areas.Footer.Height), tui.StyledLine(footer, look.role(clistyle.RoleDim)))
	}
	var controls [4]*tui.Rect
	if compact {
		controls[buttonCancel] = hits.Buttons[0]
	} else {
		for i, slot := range order {
			if i < len(hits.Buttons) && dialog.Buttons[i].IsEnabled() {
				controls[slot] = hits.Buttons[i]
			}
		}
	}
	draft.controls = controls
	if compact {
		return
	}
	if fields {
		promptHeight := min(len(lines), int(areas.Content.Height)-min(int(areas.Content.Height), 1))
		for index, line := range lines[:promptHeight] {
			tui.PaintLeft(buffer, tui.NewRect(areas.Content.X, areas.Content.Y+uint16(index), areas.Content.Width, 1), tui.StyledLine(line.text, look.role(line.role)))
		}
		input := tui.NewRect(areas.Content.X, areas.Content.Y+uint16(promptHeight), areas.Content.Width, areas.Content.Height-uint16(promptHeight))
		if input.Width >= 6 {
			style := look.role(clistyle.RoleMuted)
			if draft.fieldsButton == nil {
				style = look.role(clistyle.RoleAccent)
				buffer.SetStyle(input, look.selection())
			}
			tui.PaintLeft(buffer, input, tui.StyledLine("› ", style.WithModifier(tui.ModifierBold)))
			input.X += 2
			input.Width -= 2
		}
		draft.editorArea = input
		a.paintEditor(buffer, input)
		return
	}
	viewport := areas.Content
	draft.scroll.Update(viewport, len(lines), nil)
	for index := 0; index < int(viewport.Height) && draft.scroll.Offset()+index < len(lines); index++ {
		line := lines[draft.scroll.Offset()+index]
		tui.PaintLeft(buffer, tui.NewRect(viewport.X, viewport.Y+uint16(index), viewport.Width, 1), tui.StyledLine(line.text, look.role(line.role)))
	}
	if areas.Position.Height > 0 && draft.scroll.Limit() > 0 {
		tui.PaintLeft(buffer, areas.Position, tui.StyledLine("Read · "+draft.scroll.Position(), look.role(clistyle.RoleMuted)))
	}
}

// paintEditor draws the open editor's text in area (view/waiting.rs editor).
func (a *boardApp) paintEditor(buffer *tui.Buffer, area tui.Rect) {
	if a.input == nil || area.Width == 0 || area.Height == 0 {
		return
	}
	base := a.look.role(clistyle.RoleText)
	layout := a.input.text.Layout(area.Width)
	pos := layout.Paint(buffer, area, layout.Reveal(0, area.Height), a.input.text.Selection(), base, base.WithModifier(tui.ModifierReversed))
	if a.form != nil && a.form.shown && a.form.stage == stageFields && a.form.fieldsButton == nil {
		a.inputCaret = pos
	}
}

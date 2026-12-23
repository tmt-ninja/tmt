package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

// The workspace form's keys and its confirmed operation (workspace/
// manage.rs workspace_form_event and workspace_confirm; mod.rs execute
// Request::WorkspaceOperation).

const inputLimit = 4000

func (a *boardApp) workspaceDiscard() {
	if a.form != nil && a.form.stage != stagePending {
		a.form, a.input = nil, nil
	}
}

// workspaceFormKey is one key for the shown workspace form.
func (a *boardApp) workspaceFormKey(key tui.KeyEvent) {
	draft := a.form
	editing := draft.stage == stageFields
	if editing && (dialogTab(key) || draft.fieldsButton != nil && (key.Code.Kind == tui.KeyLeft || key.Code.Kind == tui.KeyRight)) {
		var stops []*reviewButton
		if dialogTab(key) {
			stops = append(stops, nil)
		}
		index := 0
		for _, slot := range reviewButtons(draft.reopened) {
			if draft.controls[slot] == nil {
				continue
			}
			if draft.fieldsButton != nil && slot == *draft.fieldsButton {
				index = len(stops)
			}
			stops = append(stops, &slot)
		}
		if len(stops) > 0 {
			draft.fieldsButton = stops[nextStop(index, len(stops), backTab(key) || key.Code.Kind == tui.KeyLeft)]
		}
		return
	}
	if key.Code.Kind == tui.KeyEsc {
		a.workspaceClose()
		a.input = nil
		return
	}
	switch {
	case !editing && key.Code == tui.CharKey('c') && !key.Modifiers.Intersects(tui.KeyModControl|tui.KeyModAlt) && draft.stage == stageReview:
		if command, ok := draft.reviewCommand(); ok {
			a.copyJob(command, copyDestination)
		}
	case editing && draft.fieldsButton != nil:
		switch key.Code.Kind {
		case tui.KeyUp:
			draft.fieldsButton = nil
		case tui.KeyEnter:
			if *draft.fieldsButton == buttonApply && a.input != nil {
				a.workspaceSubmitField(a.input.text.String())
			} else if *draft.fieldsButton == buttonDiscard {
				a.workspaceDiscard()
			} else {
				a.workspaceClose()
				a.input = nil
			}
		case tui.KeyChar, tui.KeyBackspace:
			// Typing on a button continues in the field that shows it.
			if !key.Modifiers.Intersects(tui.KeyModControl | tui.KeyModAlt) {
				draft.fieldsButton = nil
				a.workspaceFieldKey(key)
			}
		}
	case editing:
		a.workspaceFieldKey(key)
	case draft.stage == stageReview || draft.stage == stageResult && draft.operation != nil && draft.operation.preview != nil:
		order := draft.buttons()
		buttons := make([]tui.Button, len(order))
		for index, slot := range order {
			buttons[index] = tui.SecondaryButton("").WithEnabled(draft.controls[slot] != nil)
		}
		switch input := agentDialogKey(&draft.review, tui.DialogConfirm, key, nil, buttons, -1); input.Kind {
		case tui.DialogInputCancel:
			a.workspaceClose()
		case tui.DialogInputChoose:
			switch order[input.Index] {
			case buttonCancel:
				a.workspaceClose()
			case buttonDiscard:
				a.workspaceDiscard()
			case buttonDelete:
				a.workspaceDeleteInstead()
			case buttonApply:
				a.workspaceConfirm()
			}
		case tui.DialogInputMoved:
		default:
			draft.scroll.Input(tui.Event{Kind: tui.EventKey, Key: key})
		}
	case key.Code.Kind == tui.KeyEnter:
		// Pending and Result read with ↑↓ and the page keys; Enter chooses their one button.
		a.workspaceClose()
	default:
		draft.scroll.Input(tui.Event{Kind: tui.EventKey, Key: key})
	}
}

func (a *boardApp) workspaceFormMouse(event tui.MouseEvent) {
	d := a.form
	at := tui.Position{X: event.Column, Y: event.Row}
	if left(event, tui.MouseDown) {
		for slot, control := range d.controls {
			if control == nil || !control.Contains(at) {
				continue
			}
			switch reviewButton(slot) {
			case buttonCancel:
				a.workspaceClose()
				a.input = nil
			case buttonDiscard:
				a.workspaceDiscard()
			case buttonDelete:
				a.workspaceDeleteInstead()
			case buttonApply:
				if d.stage == stageFields && a.input != nil {
					a.workspaceSubmitField(a.input.text.String())
				} else {
					a.workspaceConfirm()
				}
			}
			return
		}
	}
	if d.stage != stageFields {
		d.scroll.Input(tui.Event{Kind: tui.EventMouse, Mouse: event})
		return
	}
	r := d.editorArea
	if a.input != nil && r.Contains(at) && (left(event, tui.MouseDown) || left(event, tui.MouseDrag)) {
		d.fieldsButton = nil
		text := &a.input.text
		skip := text.Layout(r.Width).Reveal(0, r.Height)
		text.Place(r.Width, skip+int(at.Y-r.Y), int(at.X-r.X), event.Kind == tui.MouseDrag || event.Modifiers.Intersects(tui.KeyModShift))
	}
}

// workspaceFieldKey edits the form's field; Enter submits it, and ↓ past
// its last line reaches the button row.
func (a *boardApp) workspaceFieldKey(key tui.KeyEvent) {
	input := a.input
	if input == nil {
		return
	}
	width := uint16(80)
	if !a.form.editorArea.IsEmpty() {
		width = a.form.editorArea.Width
	}
	switch {
	case key.Code.Kind == tui.KeyEnter:
		a.workspaceSubmitField(input.text.String())
	case key.Code.Kind == tui.KeyDown && key.Modifiers == tui.KeyModNone:
		layout := input.text.Layout(width)
		if layout.Cursor[0] >= len(*layout.Lines)-1 {
			cancel := buttonCancel
			a.form.fieldsButton = &cancel
			return
		}
		input.text.Key(key, width, inputLimit)
	default:
		input.text.Key(key, width, inputLimit)
	}
}

// workspaceConfirm applies the reviewed operation on the lane.
func (a *boardApp) workspaceConfirm() {
	draft := a.form
	if draft == nil || !(draft.stage == stageReview || draft.stage == stageResult && draft.operation != nil && draft.operation.preview != nil) {
		a.say("This operation is already pending or finished; close and refresh.")
		return
	}
	if draft.controls[buttonApply] == nil {
		a.say("The confirmation control is not visible; resize and read the operation before applying.")
		return
	}
	draft.stage = stagePending
	draft.invalidate()
	draft.scroll = tui.ScrollState{}
	change := *draft.operation
	a.submit("Applying workspace operation…", func(core *Core) func(a *boardApp) {
		switch {
		case change.rename != nil:
			request := *change.rename
			outcome, name, changed, err := renameIdentity(core, request)
			return func(a *boardApp) { a.finishedMemberRename(request, outcome, name, changed, err) }
		case change.publish != nil:
			outcome := publishReviewed(core, change.publish)
			return func(a *boardApp) { a.finishedWorkspace(outcome.Document, outcome.Complete, nil) }
		case change.preview != nil:
			outcome := refreshLeads(core, change.preview)
			return func(a *boardApp) { a.finishedWorkspace(outcome.Document, outcome.Complete, nil) }
		}
		op := change.membership
		config, err := LoadConfig(core)
		var outcome Outcome
		if err == nil {
			outcome, err = applyWorkspace(core, config, op, nil)
		}
		if err == nil && (op.kind == "lead" || op.kind == "create" && op.member != nil) {
			outcome = offerLeads(core, outcome)
		}
		return func(a *boardApp) {
			if err != nil {
				a.finishedWorkspace(nil, false, err)
				return
			}
			a.finishedWorkspace(outcome.Document, outcome.Complete, nil)
		}
	})
}

// renameIdentity is rename_member.rs Request::apply.
func renameIdentity(core *Core, request renameRequest) (outcome, name string, changed bool, err *SquadError) {
	invalid := newError("SQUAD_IDENTITY_RENAME_INVALID", "Core did not return a matching rename result; the outcome is unknown.")
	document, err := core.API("identity.rename", Obj("identityId", request.identityID, "expectedName", request.expectedName, "name", request.name))
	if err != nil {
		return "", "", false, err
	}
	if Path(document, "identityId") != request.identityID {
		return "", "", false, invalid
	}
	named, _ := Str(Path(document, "name"))
	switch outcome, _ = Str(Path(document, "outcome")); outcome {
	case "applied":
		changed, ok := Path(document, "changed").(bool)
		if named == "" || !ok {
			return "", "", false, invalid
		}
		return outcome, named, changed, nil
	case "conflict":
		if named == "" {
			return "", "", false, invalid
		}
		return outcome, named, false, nil
	case "not-found":
		return outcome, "", false, nil
	}
	return "", "", false, invalid
}

// publishReviewed is publish.rs apply: the reviewed leads replacement.
func publishReviewed(core *Core, preview *LeadsPreview) Outcome {
	applied, err := preview.apply(core)
	if err != nil {
		return Outcome{Obj("coreLeads", publicationFailure(err)), false}
	}
	return done(Obj("coreLeads", applied))
}

// refreshLeads is publish.rs refresh: prepare the reviewed intent again,
// never repeating the squad change or applying.
func refreshLeads(core *Core, preview *LeadsPreview) Outcome {
	mutation, _ := Path(preview.document, "preview", "mutation").(*Object)
	after, _ := Arr(Path(preview.document, "after"))
	fresh, err := prepareLeads(core, mutation, after)
	if err != nil {
		return Outcome{Obj("coreLeads", publicationFailure(err)), false}
	}
	return done(Obj("coreLeads", fresh.document))
}

// offerLeads is publish.rs offer: after a lead change, preview the Core leads.
func offerLeads(core *Core, outcome Outcome) Outcome {
	if !outcome.Complete {
		return outcome
	}
	mutation, after, err := leadIntent(core, "")
	var preview *LeadsPreview
	if err == nil {
		preview, err = prepareLeads(core, mutation, after)
	}
	if err != nil {
		outcome.Document.Set("coreLeads", publicationFailure(err))
		outcome.Complete = false
		return outcome
	}
	outcome.Document.Set("coreLeads", preview.document)
	return outcome
}

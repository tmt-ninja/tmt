package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Answering a provider form from Talk (provider_answer.rs): a user-owned
// draft of the selected member's question or plan approval, and its single
// forms.answer write.

const (
	formOtherLimit = 2048
	formAnswerKey  = "f"
)

type formOutcomeKind int

const (
	formSending formOutcomeKind = iota
	formDelivered
	formUncertain
	formRefused
)

type formOutcome struct {
	kind formOutcomeKind
	text string
	edit bool
}

func (o formOutcome) message() string {
	switch o.kind {
	case formSending:
		return "◌ Sending form answer…"
	case formDelivered:
		return "✓ Form answer delivered"
	case formUncertain:
		return "? Delivery unconfirmed · check the terminal"
	}
	return o.text
}

func (o formOutcome) blocksSend() bool { return !(o.kind == formRefused && o.edit) }

type formAnswer struct {
	choices []int
	other   tui.Editor
}

type formField struct {
	other            bool
	question, option int
}

type formDraft struct {
	form      providerForm
	questions []formAnswer
}

func newFormDraft(form providerForm) *formDraft {
	return &formDraft{form: form, questions: make([]formAnswer, len(form.questions))}
}

// answered: the draft holds a choice or words; nil holds nothing.
func (d *formDraft) answered() bool {
	return d != nil && slices.ContainsFunc(d.questions, func(answer formAnswer) bool {
		return len(answer.choices) > 0 || !answer.other.IsEmpty()
	})
}

func (d *formDraft) fields() []formField {
	var fields []formField
	for index, question := range d.form.questions {
		for option := range question.options {
			fields = append(fields, formField{question: index, option: option})
		}
		if question.freeText {
			fields = append(fields, formField{other: true, question: index})
		}
	}
	return fields
}

func formFieldKinds(fields []formField) []tui.FieldKind {
	kinds := make([]tui.FieldKind, len(fields))
	for index, field := range fields {
		kinds[index] = tui.FieldChoice
		if field.other {
			kinds[index] = tui.FieldText
		}
	}
	return kinds
}

func (d *formDraft) questionAnswer() (*Object, bool) {
	var choices, other []any
	for index, answer := range d.questions {
		question := d.form.questions[index]
		text := answer.other.String()
		supplied := text != ""
		count := len(answer.choices)
		if supplied {
			count++
		}
		if count == 0 || question.choice == "single" && count != 1 ||
			supplied && (!question.freeText || len(text) > formOtherLimit || strings.ContainsFunc(text, unicode.IsControl)) ||
			slices.ContainsFunc(answer.choices, func(choice int) bool { return choice >= len(question.options) }) {
			return nil, false
		}
		picked := make([]any, len(answer.choices))
		for at, choice := range answer.choices {
			picked[at] = Num(uint64(choice))
		}
		choices = append(choices, picked)
		if supplied {
			other = append(other, text)
		} else {
			other = append(other, nil)
		}
	}
	if len(choices) == 0 {
		return nil, false
	}
	return Obj("choices", choices, "other", other), true
}

func (d *formDraft) edit(field formField, key tui.KeyEvent) {
	answer := &d.questions[field.question]
	if field.other {
		if key.Code.Kind == tui.KeyChar && unicode.IsControl(key.Code.Char) {
			return
		}
		if answer.other.Key(key, 64, formOtherLimit) && !answer.other.IsEmpty() && d.form.questions[field.question].choice == "single" {
			answer.choices = nil
		}
		return
	}
	if at := slices.Index(answer.choices, field.option); at >= 0 {
		answer.choices = slices.Delete(answer.choices, at, at+1)
		return
	}
	if d.form.questions[field.question].choice == "single" {
		answer.choices, answer.other = nil, tui.NewEditor("")
	}
	answer.choices = append(answer.choices, field.option)
	slices.Sort(answer.choices)
}

func (d *formDraft) buttons(eligible bool) []tui.Button {
	if d.form.kind == "planApproval" {
		return []tui.Button{tui.SecondaryButton("Approve plan").WithEnabled(eligible), tui.SecondaryButton("Keep planning").WithEnabled(eligible), tui.PrimaryButton("Cancel")}
	}
	_, complete := d.questionAnswer()
	return []tui.Button{tui.SecondaryButton("Send answer").WithEnabled(eligible && complete), tui.PrimaryButton("Cancel")}
}

type formSurface struct {
	pick  bool
	forms []providerForm
	index int
	focus tui.DialogState
}

type formOutcomeHeld struct {
	identity string
	outcome  formOutcome
}

// providerAnswerState is provider_answer.rs State.
type providerAnswerState struct {
	actionHit *tui.Rect
	dialog    *formSurface
	draft     *formDraft
	outcomes  map[string]formOutcomeHeld
	hits      tui.DialogHits
	top       int
	limit     int
	reveal    bool
}

func (s *providerAnswerState) shown() bool { return s.dialog != nil }

func (s *providerAnswerState) close() {
	s.dialog, s.actionHit, s.hits = nil, nil, tui.DialogHits{}
}

func (s *providerAnswerState) ownsTyping() bool {
	if s.dialog == nil || s.dialog.pick || s.draft == nil || s.dialog.focus.Focus.Kind != tui.FocusField {
		return false
	}
	fields := s.draft.fields()
	index := s.dialog.focus.Focus.Index
	return index < len(fields) && fields[index].other
}

func (s *providerAnswerState) open(forms []providerForm) {
	s.top, s.limit, s.reveal, s.hits = 0, 0, true, tui.DialogHits{}
	if len(forms) == 1 {
		s.edit(forms[0])
		return
	}
	s.dialog = &formSurface{pick: true, forms: forms, focus: tui.NewDialogState(nil, nil)}
}

func (s *providerAnswerState) edit(form providerForm) {
	if s.draft == nil || !s.draft.form.equal(form) {
		s.draft = newFormDraft(form)
	}
	s.top, s.reveal, s.hits = 0, true, tui.DialogHits{}
	s.dialog = &formSurface{focus: tui.NewDialogState(formFieldKinds(s.draft.fields()), s.draft.buttons(true))}
}

func (s *providerAnswerState) completed(formID, identity string, outcome formOutcome) {
	if !(outcome.kind == formRefused && outcome.edit) && s.draft != nil && s.draft.form.formID == formID {
		s.draft = nil
	}
	if s.outcomes == nil {
		s.outcomes = map[string]formOutcomeHeld{}
	}
	s.outcomes[formID] = formOutcomeHeld{identity, outcome}
}

func (s *providerAnswerState) message(form providerForm) (string, bool) {
	held, ok := s.outcomes[form.formID]
	if !ok || held.identity != form.identityID {
		return "", false
	}
	return held.outcome.message(), true
}

func (s *providerAnswerState) reconcile(forms []providerForm) {
	for id, held := range s.outcomes {
		if held.outcome.kind != formSending && !slices.ContainsFunc(forms, func(form providerForm) bool { return form.formID == id }) {
			delete(s.outcomes, id)
		}
	}
	if s.draft != nil && !slices.ContainsFunc(forms, func(form providerForm) bool { return form.equal(s.draft.form) }) {
		s.draft = nil
		if s.dialog != nil && !s.dialog.pick {
			s.close()
		}
	}
}

func (s *providerAnswerState) terminalOnly(form providerForm) bool {
	held, ok := s.outcomes[form.formID]
	return ok && held.outcome.blocksSend()
}

func (s *providerAnswerState) eligible(form providerForm) bool {
	if form.tool != nil || !form.answerable || form.answerIn != "client" || form.truncated || s.terminalOnly(form) {
		return false
	}
	switch form.kind {
	case "question":
		if form.plan != nil || len(form.questions) == 0 {
			return false
		}
		for _, question := range form.questions {
			if question.text == "" || len(question.options) == 0 && !question.freeText {
				return false
			}
		}
		return true
	case "planApproval":
		return len(form.questions) == 0 && form.plan != nil && *form.plan != ""
	}
	return false
}

func (s *providerAnswerState) scroll(delta int) {
	s.reveal = false
	s.top = min(max(s.top+delta, 0), s.limit)
}

// applyProviderForms keeps the last forms when a read fails: a failed or
// unsupported read is not evidence that forms closed.
func (a *boardApp) applyProviderForms(view *boardView) {
	if view.home == nil {
		return
	}
	workspace := &view.home.workspace
	var previous []providerForm
	previousRead := false
	if a.view != nil && a.view.home != nil {
		previous, previousRead = a.view.home.workspace.Forms, a.view.home.workspace.FormsRead
	}
	workspace.FormsStale = !workspace.FormsRead
	if workspace.FormsStale {
		workspace.Forms, workspace.FormsRead = previous, previousRead
	} else {
		a.providerAnswer.reconcile(workspace.Forms)
	}
	// A newly observed form opens at its first line.
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetMember {
		ids := func(forms []providerForm) []string {
			var ids []string
			for _, form := range forms {
				if form.identityID == selected.Identity {
					ids = append(ids, form.formID)
				}
			}
			return ids
		}
		if next := ids(workspace.Forms); len(next) > 0 && !slices.Equal(next, ids(previous)) {
			a.scrolls[PaneReplies] = 0
		}
	}
}

func (a *boardApp) answerForms() []providerForm {
	snapshot := a.snapshot()
	selected := a.workspace.Selected
	if snapshot == nil || snapshot.FormsStale || selected == nil || selected.Kind != TargetMember {
		return nil
	}
	var forms []providerForm
	for _, form := range snapshot.Forms {
		if form.identityID == selected.Identity && a.providerAnswer.eligible(form) {
			forms = append(forms, form)
		}
	}
	return forms
}

func (a *boardApp) providerAnswerHint() string {
	if a.loading || a.tab != TabAgents || a.rightTab != RightTalk || a.input != nil || a.searching || len(a.answerForms()) == 0 {
		return ""
	}
	if a.bindings()[formAnswerKey] != nil {
		return "Answer form…"
	}
	return "f answer form…"
}

func (a *boardApp) openProviderAnswer() {
	if a.providerAnswerHint() != "" {
		a.providerAnswer.open(a.answerForms())
	}
}

func (a *boardApp) providerAnswerKey(key tui.KeyEvent) bool {
	if key.Kind != tui.KeyPress || key.Modifiers != 0 || key.Code != tui.CharKey('f') || a.focused() != PaneReplies ||
		a.bindings()[formAnswerKey] != nil || a.providerAnswerHint() == "" {
		return false
	}
	a.openProviderAnswer()
	return true
}

func (a *boardApp) providerAnswerMouse(event tui.MouseEvent) bool {
	hit := a.providerAnswer.actionHit
	if !left(event, tui.MouseDown) || hit == nil || !hit.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		return false
	}
	a.openProviderAnswer()
	return true
}

func (a *boardApp) draftIsCurrent() bool {
	draft := a.providerAnswer.draft
	return draft != nil && slices.ContainsFunc(a.answerForms(), func(form providerForm) bool { return form.equal(draft.form) })
}

// providerAnswerEvent is one event on the open dialog.
func (a *boardApp) providerAnswerEvent(event tui.Event) {
	eligible := a.draftIsCurrent()
	s := &a.providerAnswer
	surface := s.dialog
	if surface == nil {
		return
	}
	if !surface.pick {
		switch {
		case event.Kind == tui.EventMouse && event.Mouse.Kind == tui.MouseScrollUp:
			s.scroll(-3)
			return
		case event.Kind == tui.EventMouse && event.Mouse.Kind == tui.MouseScrollDown:
			s.scroll(3)
			return
		case event.Kind == tui.EventKey && event.Key.Code.Kind == tui.KeyPageUp:
			s.scroll(-6)
			return
		case event.Kind == tui.EventKey && event.Key.Code.Kind == tui.KeyPageDown:
			s.scroll(6)
			return
		}
	}
	if surface.pick {
		input := tui.DialogInput{Kind: tui.DialogInputIgnored}
		switch {
		case event.Kind == tui.EventKey:
			input = surface.focus.Key(tui.DialogList, event.Key, nil, nil)
		case event.Kind == tui.EventMouse && event.Mouse.Kind == tui.MouseScrollUp:
			surface.index = max(surface.index-1, 0)
			input.Kind = tui.DialogInputMoved
		case event.Kind == tui.EventMouse && event.Mouse.Kind == tui.MouseScrollDown:
			surface.index = min(surface.index+1, len(surface.forms)-1)
			input.Kind = tui.DialogInputMoved
		case event.Kind == tui.EventMouse && !s.hits.Outer.IsEmpty():
			input = surface.focus.Mouse(event.Mouse, s.hits, nil)
		}
		var pick *providerForm
		switch {
		case input.Kind == tui.DialogInputCancel:
			s.close()
			return
		case input.Kind == tui.DialogInputContent && input.Key.Code.Kind == tui.KeyUp:
			surface.index = max(surface.index-1, 0)
		case input.Kind == tui.DialogInputContent && input.Key.Code.Kind == tui.KeyDown:
			surface.index = min(surface.index+1, len(surface.forms)-1)
		case input.Kind == tui.DialogInputContent && input.Key.Code.Kind == tui.KeyEnter && input.Key.Kind == tui.KeyPress:
			if surface.index < len(surface.forms) {
				pick = &surface.forms[surface.index]
			}
		case input.Kind == tui.DialogInputMoved && event.Kind == tui.EventMouse && left(event.Mouse, tui.MouseDown):
			if surface.focus.Focus.Kind == tui.FocusField && surface.focus.Focus.Index < len(surface.forms) {
				pick = &surface.forms[surface.focus.Focus.Index]
			}
		}
		s.reveal = true
		if pick != nil {
			if slices.ContainsFunc(a.answerForms(), func(form providerForm) bool { return form.equal(*pick) }) {
				s.edit(*pick)
			} else {
				s.close()
				a.notice = &boardNotice{text: "Form changed · check its current status.", failed: true}
			}
		}
		return
	}
	draft := s.draft
	if draft == nil {
		return
	}
	fields := draft.fields()
	buttons := draft.buttons(eligible)
	kind := tui.DialogForm
	if draft.form.kind == "planApproval" {
		kind = tui.DialogConfirm
	}
	input := tui.DialogInput{Kind: tui.DialogInputIgnored}
	switch {
	case event.Kind == tui.EventKey && !(event.Key.Kind == tui.KeyRepeat && event.Key.Code.Kind == tui.KeyEnter):
		input = surface.focus.Key(kind, event.Key, formFieldKinds(fields), buttons)
	case event.Kind == tui.EventMouse && !s.hits.Outer.IsEmpty():
		input = surface.focus.Mouse(event.Mouse, s.hits, buttons)
	case event.Kind == tui.EventPaste && !strings.ContainsFunc(event.Paste, unicode.IsControl):
		if focus := surface.focus.Focus; focus.Kind == tui.FocusField && focus.Index < len(fields) && fields[focus.Index].other {
			question := fields[focus.Index].question
			if draft.questions[question].other.Insert(event.Paste, formOtherLimit) && draft.form.questions[question].choice == "single" {
				draft.questions[question].choices = nil
			}
		}
	}
	switch {
	case input.Kind == tui.DialogInputField:
		draft.edit(fields[input.Index], input.Key)
		s.reveal = true
	case input.Kind == tui.DialogInputMoved:
		s.reveal = true
	case input.Kind == tui.DialogInputCancel:
		s.close()
	case input.Kind == tui.DialogInputChoose && input.Index == len(buttons)-1:
		s.close()
	case input.Kind == tui.DialogInputChoose && eligible:
		var answer *Object
		ok := true
		if kind == tui.DialogConfirm {
			decision := "deny"
			if input.Index == 0 {
				decision = "allow"
			}
			answer = Obj("decision", decision)
		} else {
			answer, ok = draft.questionAnswer()
		}
		if !ok {
			return
		}
		formID, identity := draft.form.formID, draft.form.identityID
		if s.outcomes == nil {
			s.outcomes = map[string]formOutcomeHeld{}
		}
		s.outcomes[formID] = formOutcomeHeld{identity, formOutcome{kind: formSending}}
		s.close()
		a.submit("", func(core *Core) func(*boardApp) {
			outcome := sendFormAnswer(core, formID, answer)
			return func(a *boardApp) { a.providerAnswerCompleted(formID, identity, outcome) }
		})
	}
}

// sendFormAnswer is the single forms.answer write, apart from the API session.
func sendFormAnswer(core *Core, formID string, answer *Object) formOutcome {
	value, err := core.APIWithin("forms.answer", Obj("formId", formID, "answer", answer), 8*time.Second)
	switch {
	case err == nil && Equal(Path(value, "formId"), formID) && Path(value, "delivered") == true:
		return formOutcome{kind: formDelivered}
	case err == nil:
		return formOutcome{kind: formUncertain}
	case err.Code == "FORM_DELIVERY_UNCERTAIN" || err.Code == "SQUAD_CORE_UNAVAILABLE":
		return formOutcome{kind: formUncertain}
	}
	return formOutcome{kind: formRefused, text: "✕ " + singleLine(err.Message), edit: err.Code == "FORM_ANSWER_INVALID"}
}

func (a *boardApp) providerAnswerCompleted(formID, identity string, outcome formOutcome) {
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetMember && selected.Identity == identity {
		a.notice = &boardNotice{text: outcome.message(), failed: outcome.kind != formDelivered}
	}
	a.providerAnswer.completed(formID, identity, outcome)
}

type formLine struct {
	text  string
	field int // -1 for none
	role  clistyle.Role
}

func unionRect(a, b tui.Rect) tui.Rect {
	x, y := min(a.X, b.X), min(a.Y, b.Y)
	return tui.NewRect(x, y, max(a.Right(), b.Right())-x, max(a.Bottom(), b.Bottom())-y)
}

// renderProviderAnswer paints the open dialog over body.
func (a *boardApp) renderProviderAnswer(buffer *tui.Buffer, body tui.Rect) {
	s := &a.providerAnswer
	surface := s.dialog
	if surface == nil {
		return
	}
	draft := s.draft
	dialog := tui.Dialog{Placement: tui.PlacementCenter, Hints: "↑↓ fields · ←→ choose · Esc cancel"}
	selected := -1
	if surface.pick {
		dialog.Title, dialog.Kind, dialog.Hints = "Choose provider form", tui.DialogList, "↑↓ choose · ⏎ open · Esc cancel"
		selected = surface.index
	} else {
		if draft == nil {
			return
		}
		plan := draft.form.kind == "planApproval"
		member := "member"
		if snapshot := a.snapshot(); snapshot != nil {
			if held := snapshot.Roster.Members[draft.form.identityID]; held != nil {
				member = singleLine(held.Name)
			}
		}
		dialog.Title, dialog.Kind = "Answer questions · "+member, tui.DialogForm
		if plan {
			dialog.Title, dialog.Kind = "Review plan · "+member, tui.DialogConfirm
		}
		dialog.Buttons = draft.buttons(a.draftIsCurrent())
		if focus := surface.focus.Focus; focus.Kind == tui.FocusField {
			selected = focus.Index
		}
	}
	planNote := dialog.Kind == tui.DialogConfirm
	capacity := dialog.Areas(body, [2]uint16{76, 0xffff}, planNote)
	width := max(int(capacity.Content.Width), 1)
	var lines []formLine
	add := func(text string, field int, role clistyle.Role) {
		for _, line := range noteWrap(sanitize(text), width) {
			lines = append(lines, formLine{line, field, role})
		}
	}
	fieldCount := 0
	if surface.pick {
		for index, form := range surface.forms {
			label := "Question form"
			if form.kind == "planApproval" {
				label = "Plan approval"
			}
			add(label+" · "+singleLine(form.summary()), index, clistyle.RoleText)
		}
		fieldCount = len(surface.forms)
	} else {
		if !a.draftIsCurrent() {
			add("Form changed · check the terminal or wait for a fresh read.", -1, clistyle.RoleMuted)
		}
		if held, ok := s.outcomes[draft.form.formID]; ok {
			add(held.outcome.message(), -1, clistyle.RoleMuted)
		}
		if draft.form.plan != nil {
			add(*draft.form.plan, -1, clistyle.RoleText)
		}
		field := 0
		for index, question := range draft.form.questions {
			answer := draft.questions[index]
			if question.header != nil {
				add(*question.header, -1, clistyle.RoleMuted)
			}
			add(question.text, -1, clistyle.RoleText)
			for option, choice := range question.options {
				picked := slices.Contains(answer.choices, option)
				mark := map[[2]bool]string{{true, true}: "●", {true, false}: "○", {false, true}: "☑", {false, false}: "☐"}[[2]bool{question.choice == "single", picked}]
				add(mark+" "+choice.label, field, clistyle.RoleText)
				if choice.description != nil {
					add(*choice.description, field, clistyle.RoleMuted)
				}
				field++
			}
			if question.freeText {
				add("Other:", field, clistyle.RoleText)
				field++
			}
		}
		fieldCount = field
	}
	area := capacity
	bodyCapacity := int(capacity.Content.Height + capacity.Position.Height)
	if len(lines) <= bodyCapacity {
		chrome := int(capacity.Outer.Height) - bodyCapacity
		area = dialog.Areas(body, [2]uint16{76, uint16(chrome + len(lines))}, planNote)
		// The scroll-position row goes to the body when there is nothing to scroll.
		area.Content.Height += area.Position.Height
		area.Position = tui.Rect{}
	}
	height := int(area.Content.Height)
	look := a.look
	hits := dialog.Paint(area, &surface.focus, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	hits.Fields = make([]tui.Rect, fieldCount)
	if planNote {
		tui.PaintLeft(buffer, area.Status, tui.StyledLine("Approve plan uses manual edits.", look.role(clistyle.RoleDim)))
	}
	maxTop := max(len(lines)-height, 0)
	s.limit = maxTop
	top := min(s.top, maxTop)
	if s.reveal && selected >= 0 {
		if at := slices.IndexFunc(lines, func(line formLine) bool { return line.field == selected }); at >= 0 {
			if at < top {
				top = at
			}
			if at >= top+height {
				top = max(at-(height-1), 0)
			}
		}
	}
	s.reveal = false
	s.top = top
	if maxTop > 0 {
		position := fmt.Sprintf("%d–%d of %d · PgUp/PgDn", top+1, min(top+height, len(lines)), len(lines))
		tui.PaintRight(buffer, area.Position, tui.StyledLine(position, look.role(clistyle.RoleMuted)))
	}
	for row := 0; row < height && top+row < len(lines); row++ {
		line := lines[top+row]
		rect := tui.NewRect(area.Content.X, area.Content.Y+uint16(row), area.Content.Width, 1)
		style := look.role(line.role)
		if line.field >= 0 && line.field == selected {
			style = look.selection()
		}
		for x := rect.X; x < rect.Right(); x++ {
			buffer.At(x, rect.Y).SetStyle(style)
		}
		tui.PaintLeft(buffer, rect, tui.StyledLine(line.text, style))
		if line.field >= 0 && line.field < len(hits.Fields) {
			if hits.Fields[line.field].IsEmpty() {
				hits.Fields[line.field] = rect
			} else {
				hits.Fields[line.field] = unionRect(hits.Fields[line.field], rect)
			}
		}
	}
	if !surface.pick {
		for field, kind := range draft.fields() {
			if !kind.other || field >= len(hits.Fields) || hits.Fields[field].Width <= 7 {
				continue
			}
			hit := hits.Fields[field]
			rect := tui.NewRect(hit.X+7, hit.Y, hit.Width-7, 1)
			editor := &draft.questions[kind.question].other
			layout := editor.Layout(rect.Width)
			focused := field == selected
			style := look.role(clistyle.RoleText)
			offset := 0
			if focused {
				style, offset = look.selection(), layout.Reveal(0, 1)
			}
			layout.Paint(buffer, rect, offset, editor.Selection(), style, look.role(clistyle.RoleAccent))
		}
	}
	s.hits = hits
}

// formLines are the member pane's form summary in place of the chat.
func (a *boardApp) formLines(snapshot *OpsWorkspaceSnapshot, identity string, row *Object, width uint16) []tui.Line {
	var lines []tui.Line
	look := a.look
	push := func(text string) {
		for _, wrapped := range noteWrap(sanitize(text), max(int(width)-2, 1)) {
			lines = append(lines, neutralLine(" "+wrapped, look))
		}
	}
	for _, form := range snapshot.memberForms(identity) {
		title := map[string]string{"question": "◆ Question form", "permission": "◆ Permission form"}[form.kind]
		if title == "" {
			title = "◆ Plan approval"
		}
		if snapshot.FormsStale {
			title += " · stale"
		}
		push(title)
		if message, ok := a.providerAnswer.message(form); ok {
			push(message)
		}
		if snapshot.FormsStale {
			if form.truncated {
				push("Last observed · current status unavailable · truncated, read-only")
			} else {
				push("Last observed · current status unavailable")
			}
		}
		if form.truncated && !snapshot.FormsStale {
			push("Truncated · read-only")
		}
		jump := a.effectiveKey(a.bindings(), func(action *Action) bool { return action.Verb == "jump" }, hostActionKey)
		_, refused := hostFocusID(row, a.driver)
		terminal := row != nil && (Path(row, "pane", "location", "host") == builtInHost && Path(row, "presence") == "active" || refused == "")
		check := snapshot.FormsStale || a.providerAnswer.terminalOnly(form)
		eligible := a.providerAnswer.eligible(form)
		var hint string
		switch {
		case check && jump != "" && terminal:
			hint = keyLabel(jump) + " jump · check the terminal"
		case check:
			hint = "Check the terminal · jump unavailable."
		case jump != "" && terminal && eligible:
			hint = keyLabel(jump) + " jump · answer here or in the terminal"
		case eligible:
			hint = "Answer from Talk."
		case jump != "" && terminal:
			hint = keyLabel(jump) + " jump · answer in terminal"
		default:
			hint = "Answer in terminal · jump unavailable."
		}
		push(hint)
		for _, question := range form.questions {
			if question.header != nil {
				push(*question.header)
			}
			push(question.text)
			for _, option := range question.options {
				description := ""
				if option.description != nil {
					description = " · " + *option.description
				}
				push("  • " + option.label + description)
			}
			other := ""
			if question.freeText {
				other = " · Other text allowed"
			}
			push(question.choice + " choice" + other)
		}
		if form.tool != nil {
			push(form.tool.name + " · " + form.tool.summary)
		}
		if form.plan != nil {
			push(*form.plan)
		}
	}
	return lines
}

package ops

import (
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The rule editor (orchestration/plan_form.rs): it builds complete plan
// candidates; the Orchestration lane previews and applies them.

var planLabels = []string{"Name", "Targets", "Schedule", "Priority", "State", "Receiving", "Batch minutes", "Sending", "Routine", "Talk limit"}

var planFieldKinds = []tui.FieldKind{tui.FieldText, tui.FieldText, tui.FieldText, tui.FieldText, tui.FieldChoice, tui.FieldChoice,
	tui.FieldText, tui.FieldChoice, tui.FieldChoice, tui.FieldText}

const planMaxField = 1024

func planOptions(index int) []string {
	switch index {
	case 4:
		return []string{"inherit", "awake", "low", "focus", "sleep"}
	case 5:
		return []string{"inherit", "auto", "direct", "batch", "urgent", "hold"}
	case 7:
		return []string{"inherit", "anyone", "leads", "paused"}
	case 8:
		return []string{"inherit", "run", "hold"}
	}
	return nil
}

var planFormSeed atomic.Uint64

type orchPlanForm struct {
	original *Object
	newID    string
	values   []tui.Editor
	state    tui.DialogState
	hits     tui.DialogHits
	scroll   tui.ScrollState
	shown    bool
	waiting  bool
	names    map[string]string // displayed name -> identity in the draft's observation
	valuesAt [10]tui.Rect
	picks    [2]tui.Rect
	issue    string
	options  []planChip
	hours    *planHours
}

func newOrchPlanForm(original *Object) *orchPlanForm {
	form := &orchPlanForm{shown: true, state: tui.DialogState{Focus: tui.Focus{Kind: tui.FocusField, Index: 0}}}
	if original == nil {
		seed := fmt.Sprintf("ops-plan:%d:%v:%d", os.Getpid(), time.Now(), planFormSeed.Add(1)-1)
		digest := sha256.Sum256([]byte(seed))
		form.newID = uuidV8(digest[:])
		original = Obj("revision", Num(1), "name", "", "enabled", true, "targets", []any{Obj("kind", "all")},
			"schedule", Obj("kind", "always"), "fields", Obj(), "members", []any{})
	}
	form.original = original
	fields := Path(original, "fields")
	text := func(key string) string {
		if value, ok := Str(Path(fields, key)); ok {
			return value
		}
		return "inherit"
	}
	var targets []string
	items, _ := Arr(Path(original, "targets"))
	for _, target := range items {
		switch kind, _ := Str(Path(target, "kind")); kind {
		case "all":
			targets = append(targets, "all")
		case "identity":
			if id, ok := Str(Path(target, "id")); ok {
				targets = append(targets, "@"+id)
			}
		case "pattern":
			if pattern, ok := Str(Path(target, "pattern")); ok {
				targets = append(targets, "glob:"+pattern)
			}
		}
	}
	name, _ := Str(Path(original, "name"))
	priority, _ := I64(Path(original, "priority"))
	mode, ok := Str(Path(fields, "receiving", "mode"))
	if !ok {
		mode = "inherit"
	}
	minutes := "5"
	if interval, ok := U64(Path(fields, "receiving", "intervalMs")); ok {
		minutes = strconv.FormatUint(interval/60_000, 10)
	}
	limit := "inherit"
	if object, ok := fields.(*Object); ok && object.Has("talkLimit") {
		limit = "unlimited"
		if value := object.Get("talkLimit"); value != nil {
			limit = Encode(value)
		}
	}
	for _, value := range []string{name, strings.Join(targets, ", "), planScheduleText(Path(original, "schedule")), strconv.FormatInt(priority, 10),
		text("state"), mode, minutes, text("sending"), text("routine"), limit} {
		form.values = append(form.values, tui.NewEditor(value))
	}
	return form
}

func (f *orchPlanForm) existingID() *string { return orchOptText(Path(f.original, "id")) }

// Show names without turning a rename or reassignment into a different
// recipient. A displayed alias must still resolve to the original UUID.
func (f *orchPlanForm) nameTargets(members []orchMember) {
	names := map[string]string{}
	f.names = map[string]string{}
	for _, m := range members {
		if m.name != "" && !strings.ContainsAny(m.name, ",\r\n") && !uuidLike(m.name) {
			if _, seen := f.names[m.name]; seen {
				f.names[m.name] = ""
			} else {
				f.names[m.name] = m.identityID
			}
			names[m.identityID] = m.name
		}
	}
	tokens := strings.Split(f.values[1].String(), ",")
	for i, v := range tokens {
		v = strings.TrimSpace(v)
		if id, ok := strings.CutPrefix(v, "@"); ok && names[id] != "" && f.names[names[id]] == id {
			v = "@" + names[id]
		}
		tokens[i] = v
	}
	f.values[1] = tui.NewEditor(strings.Join(tokens, ", "))
}

func (f *orchPlanForm) dialog() tui.Dialog {
	editing := f.existingID() != nil
	title := "New rule"
	buttons := []tui.Button{tui.PrimaryButton("Preview").WithEnabled(!f.waiting), tui.SecondaryButton("Cancel")}
	if editing {
		buttons = append(buttons, tui.SecondaryButton("Delete").WithDestructive(true).WithEnabled(!f.waiting))
		title = "Edit rule"
	}
	if f.waiting {
		title += "  /  Reading impact…"
	}
	return tui.Dialog{Title: title, Kind: tui.DialogForm, Placement: tui.PlacementCenter, Buttons: buttons, Hints: "↑↓ move · Enter preview · Esc keep draft"}
}

func (f *orchPlanForm) areas(body tui.Rect) tui.ModalAreas {
	return fieldDialogAreas(f.dialog(), body, [2]uint16{84, uint16(len(planLabels) + 5)}, len(planLabels))
}

func (f *orchPlanForm) paint(buffer *tui.Buffer, a *boardApp, body tui.Rect) {
	if f.hours != nil {
		a.inputCaret = nil
		f.hours.paint(buffer, a, body)
		return
	}
	f.options = f.options[:0]
	look := a.look
	dialog := f.dialog()
	if snap := a.orch.snapshot(); snap != nil && body.Width >= 52 {
		dialog.Title += "   /   " + singleLine(snap.document.timeZone)
	}
	areas := f.areas(body)
	f.valuesAt = [10]tui.Rect{}
	f.picks = [2]tui.Rect{}
	a.inputCaret = nil
	if areas.Content.IsEmpty() {
		f.hits = tui.DialogHits{}
		tui.PaintLeft(buffer, takeTop(&body, 1), tui.StyledLine("Resize to edit · Esc to go back", a.role(clistyle.RoleMuted)))
		return
	}
	hits := dialog.Paint(areas, &f.state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, false)
	focused := -1
	if f.state.Focus.Kind == tui.FocusField {
		focused = f.state.Focus.Index
	} else {
		a.focusButton(buffer, hits, f.state.Focus.Index, clistyle.RoleAccent)
	}
	inner := hits.Content
	tips := [...]string{
		"Name this rule for your team.",
		"Ctrl+P people · @name, @UUID, glob:prefix* or all · comma-separated",
		"Ctrl+T hours · e for custom days and hours in the picker",
		"Higher numbers take priority.",
		"← → change availability",
		"← → change message delivery",
		"1–1440 minutes · batch only",
		"← → who this agent can message",
		"← → run or hold scheduled work",
		"Per hour · unlimited or inherit",
	}
	tip, role := "Preview shows the impact. Cancel discards this draft.", clistyle.RoleMuted
	if focused >= 0 {
		tip = tips[focused]
		if focused == 1 && clistyle.DisplayWidth(tip) > int(inner.Width) {
			tip = "Ctrl+P people · @name or all"
		}
		if focused == 2 && clistyle.DisplayWidth(tip) > int(inner.Width) {
			tip = "Ctrl+T hours · e for custom"
		}
	}
	if f.issue != "" {
		tip, role = f.issue, clistyle.RoleBlocked
	}
	tui.PaintLeft(buffer, areas.Status, tui.StyledLine(deckCell(tip, int(areas.Status.Width)), look.role(role)))
	first := a.fieldWindow(buffer, inner, areas.Position, &f.scroll, f.state.Focus, len(planLabels))
	hits.Fields = make([]tui.Rect, len(planLabels))
	for index := first; index < len(planLabels) && index-first < int(inner.Height); index++ {
		line := deckLine(inner, inner.Y+uint16(index-first))
		hits.Fields[index] = line
		hot := index == focused
		label := look.role(clistyle.RoleMuted)
		text := look.role(clistyle.RoleText)
		if hot {
			label = look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
		}
		if index == 1 && f.values[1].String() == "all" {
			label = look.role(clistyle.RoleWaiting)
			text = look.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold)
		}
		if index == 6 && f.values[5].String() != "batch" && !hot {
			text = look.role(clistyle.RoleDim)
		}
		w := min(uint16(17), line.Width)
		if line.Width < 60 {
			w = min(15, line.Width)
		}
		name := planLabels[index]
		if index == 6 && w < 16 {
			name = "Batch (min)"
		}
		tui.PaintLeft(buffer, tui.NewRect(line.X, line.Y, w, 1), tui.StyledLine(deckCell("  "+name, int(w)), label))
		valueArea := tui.NewRect(line.X+w, line.Y, line.Width-w, 1)
		if valueArea.IsEmpty() {
			continue
		}
		if (index == 1 || index == 2) && valueArea.Width >= 21 {
			pick := tui.NewRect(valueArea.Right()-12, line.Y, 12, 1)
			f.picks[index-1] = pick
			valueArea.Width -= 13
			style := a.role(clistyle.RoleAccent).Patch(look.wash(clistyle.RoleAccent, 10))
			if a.pointerCue == pick {
				style = look.focusStyle()
			}
			tui.PaintLeft(buffer, pick, tui.StyledLine([]string{" ^P People  ", " ^T Hours   "}[index-1], style))
		}
		f.valuesAt[index] = valueArea
		value := &f.values[index]
		if planFieldKinds[index] == tui.FieldChoice {
			if f.paintChoices(buffer, a, valueArea, index, hot) {
				if hot {
					buffer.SetString(line.X, line.Y, "›", label)
				}
				continue
			}
			style := look.role(clistyle.RoleAccent)
			if value.String() == "inherit" {
				style = look.role(clistyle.RoleMuted)
			}
			if hot {
				style = style.WithModifier(tui.ModifierBold)
			}
			tui.PaintLeft(buffer, valueArea, tui.LineFromSpans(tui.StyledSpan("‹ ", label), tui.StyledSpan(value.String(), style), tui.StyledSpan(" ›", label)))
		} else if index == 1 && !hot && value.String() == "" {
			tui.PaintLeft(buffer, valueArea, tui.StyledLine("Choose recipients…", look.role(clistyle.RoleWaiting)))
		} else if hot {
			layout := trimCaretWrap(value.Layout(valueArea.Width), valueArea.Width)
			offset := layout.Reveal(0, 1)
			if offset > 0 {
				buffer.SetString(valueArea.X-1, line.Y, "‹", label)
			}
			if offset+1 < len(*layout.Lines) {
				buffer.SetString(valueArea.Right(), line.Y, "›", label)
			}
			if layout.Cursor[1] == int(valueArea.Width) {
				valueArea.Width++
			}
			caret := layout.Paint(buffer, valueArea, offset, value.Selection(), text, look.selection())
			if a.confirm == nil && a.menu == nil && !f.waiting {
				a.inputCaret = caret
			}
		} else {
			tui.PaintLeft(buffer, valueArea, tui.StyledLine(deckCell(value.String(), int(valueArea.Width)), text))
		}
		if hot {
			a.look.tintRow(buffer, line, look.wash(clistyle.RoleAccent, 20))
			buffer.SetString(line.X, line.Y, "›", label)
		}
	}
	f.hits = hits
}

func (f *orchPlanForm) insert(i int, text string) {
	f.issue = ""
	if !f.values[i].Insert(text, planMaxField) {
		f.issue = fmt.Sprintf("%s limit · %d bytes", planLabels[i], planMaxField)
	}
}

func (f *orchPlanForm) input(event tui.Event) tui.DialogInput {
	ignored := tui.DialogInput{Kind: tui.DialogInputIgnored}
	if f.waiting {
		return ignored
	}
	dialog := f.dialog()
	var action tui.DialogInput
	switch event.Kind {
	case tui.EventKey:
		key := event.Key
		if key.Code.Kind == tui.KeyEnter && key.Kind != tui.KeyRelease && key.Modifiers == 0 && f.state.Focus.Kind == tui.FocusField {
			return tui.DialogInput{Kind: tui.DialogInputChoose, Index: 0}
		}
		focus := f.state.Focus
		if focus.Kind == tui.FocusField && planFieldKinds[focus.Index] == tui.FieldText && key.Modifiers.Intersects(tui.KeyModControl|tui.KeyModAlt) {
			action = tui.DialogInput{Kind: tui.DialogInputField, Index: focus.Index, Key: key}
		} else {
			action = agentDialogKey(&f.state, dialog.Kind, key, planFieldKinds, dialog.Buttons, -1)
		}
	case tui.EventMouse:
		ev := event.Mouse
		if scrollFields(event, &f.scroll, f.hits, &f.state) {
			return ignored
		}
		if left(ev, tui.MouseDown) || left(ev, tui.MouseDrag) {
			for _, c := range f.options {
				if c.area.Contains(tui.Position{X: ev.Column, Y: ev.Row}) {
					if ev.Kind == tui.MouseDown {
						f.state.Focus = tui.Focus{Kind: tui.FocusField, Index: c.field}
						f.values[c.field] = tui.NewEditor(c.value)
						f.issue = ""
					}
					return ignored
				}
			}
			for i, r := range f.valuesAt {
				if !r.Contains(tui.Position{X: ev.Column, Y: ev.Row}) {
					continue
				}
				focus := tui.Focus{Kind: tui.FocusField, Index: i}
				active := f.state.Focus == focus
				f.state.Focus = focus
				if planFieldKinds[i] == tui.FieldText {
					editor := &f.values[i]
					offset := 0
					if active {
						offset = trimCaretWrap(editor.Layout(r.Width), r.Width).Reveal(0, 1)
					}
					editor.Place(r.Width, offset, int(ev.Column-r.X), ev.Kind == tui.MouseDrag)
					return ignored
				}
				if ev.Kind == tui.MouseDrag || slices.ContainsFunc(f.options, func(c planChip) bool { return c.field == i }) {
					return ignored
				}
				kind := tui.KeyRight
				if ev.Column < r.X+2 {
					kind = tui.KeyLeft
				}
				action = tui.DialogInput{Kind: tui.DialogInputField, Index: i, Key: plainKey(tui.KeyCode{Kind: kind})}
				break
			}
		}
		if action.Kind != tui.DialogInputField {
			action = f.state.Mouse(ev, f.hits, dialog.Buttons)
		}
	case tui.EventPaste:
		if f.state.Focus.Kind == tui.FocusField && planFieldKinds[f.state.Focus.Index] == tui.FieldText {
			f.insert(f.state.Focus.Index, singleLine(event.Paste))
		}
		return ignored
	default:
		return ignored
	}
	if action.Kind == tui.DialogInputField {
		f.issue = ""
		index := action.Index
		if values := planOptions(index); values == nil {
			key := action.Key
			if key.Code.Kind == tui.KeyChar && key.Modifiers&^tui.KeyModShift == 0 && !isControl(key.Code.Char) {
				f.insert(index, string(key.Code.Char))
			} else {
				// Home, End and deletion act on the entire single-line value.
				f.values[index].Key(key, ^uint16(0), planMaxField)
			}
		} else {
			at := max(slices.Index(values, f.values[index].String()), 0)
			step := 1
			if action.Key.Code.Kind == tui.KeyLeft {
				step = len(values) - 1
			}
			f.values[index] = tui.NewEditor(values[(at+step)%len(values)])
		}
	}
	return action
}

func (f *orchPlanForm) mutation(remove bool, members []orchMember) (*Object, string) {
	id := f.existingID()
	if remove {
		if id == nil {
			return nil, "Select a rule to delete."
		}
		return Obj("kind", "plan.rm", "plan", *id), ""
	}
	invalid := func(index int, problem string) (*Object, string) {
		f.state.Focus = tui.Focus{Kind: tui.FocusField, Index: index}
		return nil, problem
	}
	field := func(index int) string { return strings.TrimSpace(f.values[index].String()) }
	if field(0) == "" {
		return invalid(0, "Enter a rule name.")
	}
	candidate := f.original.Clone()
	candidate.Set("name", field(0))
	if field(1) == "" {
		return invalid(1, "Choose recipients with Ctrl+P.")
	}
	var targets []any
	for _, target := range strings.Split(field(1), ",") {
		target = strings.TrimSpace(target)
		switch {
		case target == "all":
			targets = append(targets, Obj("kind", "all"))
		case strings.HasPrefix(target, "@"):
			who := strings.TrimPrefix(target, "@")
			if !uuidLike(who) {
				var current string
				for _, member := range members {
					if member.name != who {
						continue
					}
					if current != "" {
						return invalid(1, "More than one agent has this name. Use @UUID.")
					}
					current = member.identityID
				}
				if intended, seen := f.names[who]; seen && (intended == "" || current != intended) {
					return invalid(1, "Recipient changed. Check the target name before previewing.")
				}
				who = current
			}
			if !uuidLike(who) {
				return invalid(1, "Targets use all, @member, @UUID or glob:PATTERN.")
			}
			targets = append(targets, Obj("kind", "identity", "id", who))
		case strings.HasPrefix(target, "glob:") && len(target) > len("glob:"):
			targets = append(targets, Obj("kind", "pattern", "pattern", strings.TrimPrefix(target, "glob:")))
		default:
			return invalid(1, "Targets use all, @member, @UUID or glob:PATTERN.")
		}
	}
	candidate.Set("targets", targets)
	schedule, problem := planSchedule(field(2))
	if problem != "" {
		return invalid(2, problem)
	}
	candidate.Set("schedule", schedule)
	priority, err := strconv.ParseInt(field(3), 10, 32)
	if err != nil {
		return invalid(3, "Priority must be an integer.")
	}
	candidate.Set("priority", Num(priority))
	fields := Obj()
	for _, entry := range []struct {
		index int
		key   string
	}{{4, "state"}, {7, "sending"}, {8, "routine"}, {9, "talkLimit"}} {
		if problem := setPlanField(fields, entry.key, field(entry.index)); problem != "" {
			return invalid(entry.index, problem)
		}
	}
	receivingIndex := 5
	receiving := field(5)
	if receiving == "batch" {
		receivingIndex = 6
		receiving = "batch:" + field(6)
	}
	if problem := setPlanField(fields, "receiving", receiving); problem != "" {
		return invalid(receivingIndex, problem)
	}
	candidate.Set("fields", fields)
	if id != nil {
		return Obj("kind", "plan.set", "plan", *id, "candidate", candidate), ""
	}
	candidate.Set("id", f.newID)
	return Obj("kind", "plan.add", "candidate", candidate), ""
}

func planTimestamp(value any) string {
	ms, ok := I64(value)
	if !ok {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

func planScheduleText(value any) string {
	clock := func(key string) string {
		if text, ok := Str(Path(value, key)); ok {
			return text
		}
		return "00:00"
	}
	hours := clock("start") + " " + clock("end")
	if allDay, _ := Bool(Path(value, "allDay")); allDay {
		hours = "all-day"
	}
	switch kind, _ := Str(Path(value, "kind")); kind {
	case "daily":
		return "daily " + hours
	case "once":
		return "once " + planTimestamp(Path(value, "startMs")) + " " + planTimestamp(Path(value, "endMs"))
	case "weekly":
		var days []string
		items, _ := Arr(Path(value, "weekdays"))
		for _, item := range items {
			days = append(days, Encode(item))
		}
		return "weekly " + clock("anchorDate") + " " + Encode(Path(value, "intervalWeeks")) + " " + strings.Join(days, ",") + " " + hours
	}
	return "always"
}

func planSchedule(value string) (*Object, string) {
	const help = "Schedule: always; once START END (RFC3339); daily HH:MM HH:MM or all-day; weekly DATE WEEKS DAYS followed by hours or all-day."
	parts := strings.Fields(value)
	hours := func(parts []string) (string, string, bool, bool) {
		switch {
		case len(parts) == 1 && parts[0] == "all-day":
			return "00:00", "00:00", true, true
		case len(parts) == 2:
			return parts[0], parts[1], false, true
		}
		return "", "", false, false
	}
	switch {
	case len(parts) == 1 && parts[0] == "always":
		return Obj("kind", "always"), ""
	case len(parts) == 3 && parts[0] == "once":
		from, err1 := time.Parse(time.RFC3339Nano, parts[1])
		to, err2 := time.Parse(time.RFC3339Nano, parts[2])
		if err1 != nil || err2 != nil {
			return nil, help
		}
		return Obj("kind", "once", "startMs", Num(from.UnixMilli()), "endMs", Num(to.UnixMilli())), ""
	case len(parts) >= 1 && parts[0] == "daily":
		start, end, allDay, ok := hours(parts[1:])
		if !ok {
			return nil, help
		}
		return Obj("kind", "daily", "start", start, "end", end, "allDay", allDay), ""
	case len(parts) >= 4 && parts[0] == "weekly":
		start, end, allDay, ok := hours(parts[4:])
		weeks, err := strconv.ParseUint(parts[2], 10, 8)
		if !ok || err != nil {
			return nil, help
		}
		var days []any
		for _, day := range strings.Split(parts[3], ",") {
			n, err := strconv.ParseUint(day, 10, 8)
			if err != nil {
				return nil, help
			}
			days = append(days, Num(n))
		}
		return Obj("kind", "weekly", "anchorDate", parts[1], "intervalWeeks", Num(weeks), "weekdays", days, "start", start, "end", end, "allDay", allDay), ""
	}
	return nil, help
}

// activityPlanOpen opens the selected rule (or a new one) in the editor.
func (a *boardApp) activityPlanOpen(isNew bool) {
	state := &a.orch
	snapshot := state.snapshot()
	if !a.liveRules() {
		a.say("Rule changes are unavailable.")
		return
	}
	var original *Object
	if !isNew {
		selected := state.selectedPlan()
		if selected != nil {
			for _, plan := range snapshot.document.plans {
				if id, _ := Str(Path(plan, "id")); id == selected.id {
					original = plan.(*Object).Clone()
				}
			}
		}
		if original == nil {
			a.say("Select a rule to edit.")
			return
		}
	}
	id := orchOptText(Path(original, "id"))
	if form := state.form; form != nil {
		if !sameOptional(form.existingID(), id) {
			a.say("Resumed the previous draft. Save or cancel it before switching rules.")
		}
		form.shown = true
		return
	}
	state.form = newOrchPlanForm(original)
	if isNew {
		// The list may be on All, or the previous recipient may no longer
		// be visible. "Everyone" must be deliberately chosen.
		target := ""
		if selected := a.selectedMember(); selected != nil && hasMember(snapshot, &selected.Identity) {
			target = "@" + selected.Identity
		}
		state.form.values[1] = tui.NewEditor(target)
	}
	state.form.nameTargets(snapshot.document.members)
}

func (a *boardApp) planFormShown() bool { return a.orch.form != nil && a.orch.form.shown }

func (a *boardApp) activityPlanEvent(event tui.Event) {
	form := a.orch.form
	if form == nil || a.menu != nil {
		return
	}
	escape := event.Kind == tui.EventKey && event.Key.Code.Kind == tui.KeyEsc
	if form.hours != nil {
		if form.hours.hits.Content.IsEmpty() && !escape {
			_, _, body, _ := workspaceBands(a.screen)
			if form.hours.areas(body).Content.IsEmpty() {
				return
			}
		}
		form.hours.event(form, event)
		return
	}
	if form.hits.Content.IsEmpty() && !escape {
		_, _, body, _ := workspaceBands(a.screen)
		if form.areas(body).Content.IsEmpty() {
			return
		}
	}
	if !form.waiting {
		for i, r := range form.picks {
			if event.Kind == tui.EventKey && event.Key.Modifiers == tui.KeyModControl && event.Key.Code == tui.CharKey([...]rune{'p', 't'}[i]) ||
				event.Kind == tui.EventMouse && left(event.Mouse, tui.MouseDown) && r.Contains(tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}) {
				a.planPicker(i+1, 0)
				return
			}
		}
	}
	action := form.input(event)
	switch {
	case action.Kind == tui.DialogInputChoose && action.Index == 1:
		a.orch.form = nil
		return
	case action.Kind == tui.DialogInputCancel:
		form.shown = false
		return
	case action.Kind != tui.DialogInputChoose:
		return
	}
	snapshot := a.orch.snapshot()
	if !a.liveRules() {
		a.say("Rule changes are unavailable.")
		return
	}
	remove := action.Index == 2
	mutation, problem := form.mutation(remove, snapshot.document.members)
	if problem != "" {
		form.issue = problem
		return
	}
	form.issue = ""
	form.waiting = true
	title := "Review rule changes"
	if remove {
		name, _ := Str(form.original.Get("name"))
		title = "Delete rule · " + singleLine(name) + "?"
	}
	a.orchPreview(title, mutation)
}

// Each picker only changes the draft. Keep patterns and explicit IDs intact
// when adding recipients, and never silently broaden an empty set to "all".
func (a *boardApp) planPicker(field, selected int) {
	f, s := a.orch.form, a.orch.snapshot()
	if s == nil || f == nil || f.waiting {
		return
	}
	f.state.Focus = tui.Focus{Kind: tui.FocusField, Index: field}
	menu := &boardMenu{title: "Hours  /  " + singleLine(s.document.timeZone)}
	row := func(text, value string, multi bool) {
		index := len(menu.entries)
		menu.entries = append(menu.entries, boardMenuEntry{kind: choiceAction, label: text, discover: func(app *boardApp) {
			if app.orch.form != f || f.waiting || !app.planFormShown() {
				return
			}
			if len(value) > planMaxField {
				f.issue = "Too many targets. Remove a recipient first."
				return
			}
			f.values[field] = tui.NewEditor(value)
			f.issue = ""
			if multi {
				app.planPicker(field, index)
				if m := app.menu; menu.find != nil && m != nil && m.find != nil {
					m.find.editor = menu.find.editor.Clone()
					m.filterRows()
				}
			}
		}})
	}
	if field == 2 {
		zone, err := time.LoadLocation(s.document.timeZone)
		if err != nil {
			return
		}
		d := time.UnixMilli(int64(s.document.atMS)).In(zone)
		monday := d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
		weekly := "weekly " + monday.Format("2006-01-02") + " 1 "
		row("Weekdays      09:00 – 18:00", weekly+"1,2,3,4,5 09:00 18:00", false)
		row("Overnight     22:00 – 08:00", "daily 22:00 08:00", false)
		row("Weekends      All day", weekly+"6,7 all-day", false)
		row("Every day     09:00 – 18:00", "daily 09:00 18:00", false)
		row("Always        All day", "always", false)
		menu.entries = append(menu.entries, boardMenuEntry{kind: choiceAction, key: "e", label: "Custom        Days & hours…", discover: func(app *boardApp) {
			if app.orch.form != f || f.waiting || !app.planFormShown() {
				return
			}
			f.hours, f.issue = editPlanHours(f.values[2].String(), monday.Format(time.DateOnly), s.document.timeZone)
		}})
	} else {
		menu.title = "Targets  /  Select recipients"
		raw := strings.TrimSpace(f.values[1].String())
		mark := func(on bool) string {
			if on {
				return "[x]  "
			}
			return "[ ]  "
		}
		row(mark(raw == "all")+"Everyone  ·  replace targets", "all", false)
		var tokens []string
		for _, v := range strings.Split(raw, ",") {
			if v = strings.TrimSpace(v); v != "" && v != "all" {
				tokens = append(tokens, v)
			}
		}
		members := slices.Clone(s.document.members)
		slices.SortStableFunc(members, func(x, y orchMember) int { return strings.Compare(x.name, y.name) })
		for _, m := range members {
			id := "@" + m.identityID
			alias := id
			label := singleLine(m.name)
			if f.names[m.name] == m.identityID {
				alias = "@" + m.name
			} else {
				label += "  " + id
			}
			next := slices.DeleteFunc(slices.Clone(tokens), func(v string) bool { return v == id || v == alias })
			on := len(next) < len(tokens)
			if !on {
				next = append(next, alias)
			}
			row(mark(on)+label, strings.Join(next, ", "), true)
			menu.entries[len(menu.entries)-1].id = id
			if on && selected == 0 {
				selected = len(menu.entries) - 1
			}
		}
	}
	menu.selected = min(selected, len(menu.entries)-1)
	if field == 1 {
		if menu.selected == 0 && len(menu.entries) > 1 && strings.TrimSpace(f.values[1].String()) != "all" {
			menu.selected = 1
		}
		menu.allowFilter(nil)
	}
	a.menu = menu
}

func (a *boardApp) renderPlanForm(buffer *tui.Buffer, body tui.Rect) {
	if a.planFormShown() {
		a.orch.form.paint(buffer, a, body)
	}
}

// matrixEdit opens the rule that decides the selected cell or header.
func (a *boardApp) matrixEdit() {
	state := &a.orch
	snapshot := state.snapshot()
	if snapshot == nil || !snapshot.writes || state.failure != nil || state.unavailable || snapshot.sending.routes == nil {
		a.say("Route rules are unavailable.")
		return
	}
	from, to := a.matrixSelected()
	if from == nil {
		return
	}
	var plan string
	switch state.matrix.header {
	case matrixHeaderSender:
		if from.effective.sending.source.planID != nil {
			plan = *from.effective.sending.source.planID
		}
	case matrixHeaderRecipient:
		if to.effective.receiving.source.planID != nil && !a.digestOff() {
			plan = *to.effective.receiving.source.planID
		}
	default:
		plan = matrixDecidingPlan(snapshot, from, to, a.digestOff())
	}
	if plan == "" {
		a.say("No editable rule decides this field.")
		return
	}
	state.planSelection = &plan
	state.onEnded = false
	a.activityPlanOpen(false)
}

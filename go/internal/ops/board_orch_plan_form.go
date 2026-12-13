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
	shown    bool
	waiting  bool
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

func (f *orchPlanForm) dialog() tui.Dialog {
	editing := f.existingID() != nil
	buttons := []tui.Button{tui.PrimaryButton("Preview").WithEnabled(!f.waiting), tui.SecondaryButton("Cancel")}
	title := "New rule"
	if editing {
		buttons = append(buttons, tui.SecondaryButton("Delete").WithEnabled(!f.waiting))
		title = "Edit rule"
	}
	return tui.Dialog{Title: title, Kind: tui.DialogForm, Placement: tui.PlacementCenter, Buttons: buttons, Hints: "↑↓ fields · ←→ choices · Esc close"}
}

func (f *orchPlanForm) paint(buffer *tui.Buffer, look Look, body tui.Rect) {
	dialog := f.dialog()
	areas := dialog.Areas(body, [2]uint16{76, uint16(len(planLabels) + 2)}, false)
	hits := dialog.Paint(areas, &f.state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	focused := -1
	if f.state.Focus.Kind == tui.FocusField {
		focused = f.state.Focus.Index
	}
	room := int(hits.Content.Height)
	first := max(max(focused, 0)-max(room-1, 0), 0)
	hits.Fields = make([]tui.Rect, len(planLabels))
	for index := first; index < len(planLabels) && index < first+room; index++ {
		rect := tui.NewRect(hits.Content.X, hits.Content.Y+uint16(index-first), hits.Content.Width, 1)
		value := f.values[index].String()
		text := fmt.Sprintf("%-14s %s", planLabels[index], value)
		if planFieldKinds[index] == tui.FieldChoice {
			text = fmt.Sprintf("%-14s ‹ %s ›", planLabels[index], value)
		}
		tui.PaintLeft(buffer, rect, tui.StyledLine(fit(text, int(rect.Width)), look.selected(focused == index, look.role(clistyle.RoleText))))
		hits.Fields[index] = rect
	}
	f.hits = hits
}

func (f *orchPlanForm) input(event tui.Event) tui.DialogInput {
	dialog := f.dialog()
	var action tui.DialogInput
	switch event.Kind {
	case tui.EventKey:
		action = f.state.Key(dialog.Kind, event.Key, planFieldKinds, dialog.Buttons)
	case tui.EventMouse:
		action = f.state.Mouse(event.Mouse, f.hits, dialog.Buttons)
	case tui.EventPaste:
		if f.state.Focus.Kind == tui.FocusField && planFieldKinds[f.state.Focus.Index] == tui.FieldText {
			f.values[f.state.Focus.Index].Insert(singleLine(event.Paste), planMaxField)
		}
		return tui.DialogInput{Kind: tui.DialogInputIgnored}
	default:
		return tui.DialogInput{Kind: tui.DialogInputIgnored}
	}
	if action.Kind == tui.DialogInputField {
		index := action.Index
		if values := planOptions(index); values == nil {
			f.values[index].Key(action.Key, 60, planMaxField)
		} else {
			at := max(slices.Index(values, f.values[index].String()), 0)
			next := at + 1
			if action.Key.Code.Kind == tui.KeyLeft {
				next = at + len(values) - 1
			}
			f.values[index] = tui.NewEditor(values[next%len(values)])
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
	field := func(index int) string { return strings.TrimSpace(f.values[index].String()) }
	if field(0) == "" {
		return nil, "Enter a rule name."
	}
	candidate := f.original.Clone()
	candidate.Set("name", field(0))
	var targets []any
	for _, target := range strings.Split(field(1), ",") {
		target = strings.TrimSpace(target)
		switch {
		case target == "all":
			targets = append(targets, Obj("kind", "all"))
		case strings.HasPrefix(target, "@"):
			who := strings.TrimPrefix(target, "@")
			for _, member := range members {
				if member.name == who {
					who = member.identityID
					break
				}
			}
			if !uuidLike(who) {
				return nil, "Targets use all, @member, @UUID or glob:PATTERN."
			}
			targets = append(targets, Obj("kind", "identity", "id", who))
		case strings.HasPrefix(target, "glob:") && len(target) > len("glob:"):
			targets = append(targets, Obj("kind", "pattern", "pattern", strings.TrimPrefix(target, "glob:")))
		default:
			return nil, "Targets use all, @member, @UUID or glob:PATTERN."
		}
	}
	candidate.Set("targets", targets)
	schedule, problem := planSchedule(field(2))
	if problem != "" {
		return nil, problem
	}
	candidate.Set("schedule", schedule)
	priority, err := strconv.ParseInt(field(3), 10, 32)
	if err != nil {
		return nil, "Priority must be an integer."
	}
	candidate.Set("priority", Num(priority))
	fields := Obj()
	for _, entry := range []struct {
		index int
		key   string
	}{{4, "state"}, {7, "sending"}, {8, "routine"}, {9, "talkLimit"}} {
		if problem := setPlanField(fields, entry.key, field(entry.index)); problem != "" {
			return nil, problem
		}
	}
	receiving := field(5)
	if receiving == "batch" {
		receiving = "batch:" + field(6)
	}
	if problem := setPlanField(fields, "receiving", receiving); problem != "" {
		return nil, problem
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
	if snapshot == nil || !snapshot.writes {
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
	if form := state.form; form != nil && sameOptional(form.existingID(), id) {
		form.shown = true
		return
	}
	state.form = newOrchPlanForm(original)
}

func (a *boardApp) planFormShown() bool { return a.orch.form != nil && a.orch.form.shown }

func (a *boardApp) activityPlanEvent(event tui.Event) {
	form := a.orch.form
	if form == nil {
		return
	}
	action := form.input(event)
	switch {
	case action.Kind == tui.DialogInputCancel || action.Kind == tui.DialogInputChoose && action.Index == 1:
		form.shown = false
		return
	case action.Kind != tui.DialogInputChoose:
		return
	}
	snapshot := a.orch.snapshot()
	if snapshot == nil || !snapshot.writes {
		a.say("Rule changes are unavailable.")
		return
	}
	remove := action.Index == 2
	mutation, problem := form.mutation(remove, snapshot.document.members)
	if problem != "" {
		a.say(problem)
		return
	}
	form.waiting = true
	title := "Review rule changes"
	if remove {
		title = "Delete rule?"
	}
	a.orchPreview(title, mutation)
}

func (a *boardApp) renderPlanForm(buffer *tui.Buffer, body tui.Rect) {
	if a.planFormShown() {
		a.orch.form.paint(buffer, a.look, body)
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
	a.activityPlanOpen(false)
}

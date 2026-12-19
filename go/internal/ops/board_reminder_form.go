package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type reminderDraft struct {
	room                            string
	original, pending, reviewed     reminderRule
	deleting                        bool
	timer                           [2]tui.Editor
	toggle, shown, review, checking bool
	labels                          []string
	fields                          []tui.FieldKind
	editors                         []tui.Editor
	dialog                          tui.Dialog
	state                           tui.DialogState
	returnFocus                     tui.Focus
	hits                            tui.DialogHits
	scroll                          tui.ScrollState
	problem, summary                string
}

func newReminderDraft(team reminderTeam, r reminderRule, action rune) *reminderDraft {
	d := &reminderDraft{room: team.room, original: r, pending: r, toggle: action == ' ', deleting: action == 'x', shown: true}
	add := func(label, text string, kind tui.FieldKind) {
		d.labels = append(d.labels, label)
		d.fields = append(d.fields, kind)
		d.editors = append(d.editors, tui.NewEditor(text))
	}
	if d.toggle {
		d.pending.enabled = !r.enabled
	} else if !d.deleting {
		if r.revision == 0 {
			d.pending.enabled = true
			d.pending.target = "*"
			r.zone = "UTC"
			r.cron = "0 9 * * 1-5"
		}
		add("Name", r.title(), tui.FieldText)
		add("Send to", "", tui.FieldChoice)
		add("Trigger", "", tui.FieldChoice)
		if r.compact {
			r.cron = "0 9 * * 1-5"
			r.zone = "UTC"
		}
		d.timer = [2]tui.Editor{tui.NewEditor(r.schedule()), tui.NewEditor(r.zone)}
		if !r.compact {
			add("Schedule", r.schedule(), tui.FieldText)
			add("Time zone", r.zone, tui.FieldText)
		}
		add("Message", r.prompt, tui.FieldText)
		add("Enabled", "", tui.FieldChoice)
	}
	add("Reason", "", tui.FieldText)
	d.form()
	return d
}

func (d *reminderDraft) form() {
	title := "Edit reminder  /  " + d.original.title()
	if d.original.revision == 0 {
		title = "New reminder"
	}
	if d.toggle {
		title = "Disable " + d.original.title()
		if d.pending.enabled {
			title = "Enable " + d.original.title()
		}
	}
	if d.deleting {
		title = "Delete " + d.original.title()
	}
	d.dialog = tui.Dialog{Title: title, Kind: tui.DialogForm, Placement: tui.PlacementCenter, Buttons: []tui.Button{tui.PrimaryButton("Review"), tui.SecondaryButton("Discard")}, Hints: "Tab fields · Esc keep draft"}
	d.state = tui.DialogState{Focus: d.returnFocus}
	d.scroll = tui.ScrollState{}
	d.hits = tui.DialogHits{}
}

func (d *reminderDraft) reason() string {
	return strings.TrimSpace(d.editors[len(d.editors)-1].String())
}

func (d *reminderDraft) invalid(i int, problem string) string {
	d.state.Focus = tui.Focus{Kind: tui.FocusField, Index: i}
	return problem
}

func (d *reminderDraft) validate() string {
	for i, label := range d.labels {
		value := strings.TrimSpace(d.editors[i].String())
		if d.fields[i] == tui.FieldText && value == "" {
			return d.invalid(i, label+" is required.")
		}
		switch label {
		case "Name":
			if len(value) > 128 {
				return d.invalid(i, "Name exceeds 128 bytes.")
			}
			if d.original.name == "" && value == d.original.title() {
				d.pending.name = ""
			} else {
				d.pending.name = value
			}
		case "Schedule":
			f := strings.Fields(value)
			if len(f) == 2 && (strings.EqualFold(f[0], "daily") || strings.EqualFold(f[0], "weekdays")) {
				at, err := time.Parse("15:04", f[1])
				if err != nil {
					return d.invalid(i, "Use 24-hour time, for example Weekdays 09:00.")
				}
				days := "*"
				if strings.EqualFold(f[0], "weekdays") {
					days = "1-5"
				}
				value = fmt.Sprintf("%d %d * * %s", at.Minute(), at.Hour(), days)
			} else if len(f) != 5 {
				return d.invalid(i, "Use Daily 09:00, Weekdays 09:00 or five cron fields.")
			}
			d.pending.cron = value
		case "Time zone":
			d.pending.zone = value
		case "Message":
			d.pending.prompt = d.editors[i].String()
		}
	}
	return ""
}

func (t reminderTeam) memberIndex(id string) int {
	return slices.IndexFunc(t.members, func(m ManagementActor) bool { return m.ID == id })
}

// The picker owns input above the form, including paste and outside clicks.
func (a *boardApp) reminderFormFocused() bool {
	return a.reminders.editing() && a.menu == nil
}

func (a *boardApp) pickReminderRecipient() {
	p := a.reminders
	d := p.draft
	menu := &boardMenu{title: "Send to", choiceHint: "↑↓ move · ⏎ choose · Esc back"}
	search := make(map[string]string, len(p.team.members))
	add := func(id, label string) {
		if id == d.pending.target {
			menu.selected = len(menu.entries)
		}
		menu.entries = append(menu.entries, boardMenuEntry{id: id, label: label, kind: choiceAction, discover: func(app *boardApp) {
			if app.reminders != p || p.draft != d || !d.shown || d.review {
				return
			}
			if p.team.room != d.room || id != "*" && p.team.memberIndex(id) < 0 {
				d.problem = "Recipient unavailable. Refresh the team."
				return
			}
			d.pending.target = id
			d.problem = ""
		}})
	}
	// A parked draft can outlive a membership. Enter on its old target
	// must not silently widen delivery to everyone. Keep the cursor here
	// until the user chooses an available recipient.
	if id := d.pending.target; id != "*" && p.team.memberIndex(id) < 0 {
		menu.entries = append(menu.entries, boardMenuEntry{
			id: id, label: "Unavailable · " + singleLine(id), kind: choiceAction,
			discover: func(app *boardApp) {
				menu.title = "Choose another recipient"
				menu.surface = nil
				app.menu = menu
			},
		})
	}
	add("*", p.team.label("*"))
	nameWidth := 0
	for i, member := range p.team.members {
		nameWidth = max(nameWidth, len(itoa(i+1))+2+clistyle.DisplayWidth(singleLine(member.Name)))
	}
	for i, member := range p.team.members {
		name, id := singleLine(member.Name), singleLine(member.ID)
		search[member.ID] = name + " " + id
		add(member.ID, deckCell(itoa(i+1)+". "+name, min(32, nameWidth))+"  "+id)
	}
	menu.allowFilter(nil)
	menu.find.search = search
	// A second click after closing the picker can precede the form's repaint.
	d.hits = tui.DialogHits{}
	a.menu = menu
}

func (d *reminderDraft) choice(team reminderTeam, i, step int) {
	d.problem = ""
	switch d.labels[i] {
	case "Trigger":
		d.pending.compact = !d.pending.compact
		j := i + 1
		if d.pending.compact {
			copy(d.timer[:], d.editors[j:j+2])
			d.labels = slices.Delete(d.labels, j, j+2)
			d.fields = slices.Delete(d.fields, j, j+2)
			d.editors = slices.Delete(d.editors, j, j+2)
			d.pending.cron = ""
			d.pending.zone = ""
		} else {
			d.labels = slices.Insert(d.labels, j, "Schedule", "Time zone")
			d.fields = slices.Insert(d.fields, j, tui.FieldText, tui.FieldText)
			d.editors = slices.Insert(d.editors, j, d.timer[:]...)
		}
		d.form()
		d.state.Focus = tui.Focus{Kind: tui.FocusField, Index: i}
	case "Send to":
		n := len(team.members) + 1
		scope := team.memberIndex(d.pending.target) + 1
		scope = (scope + step + n) % n
		d.pending.target = "*"
		if scope > 0 {
			d.pending.target = team.members[scope-1].ID
		}
	case "Enabled":
		d.pending.enabled = !d.pending.enabled
	}
}

// Carry only the user's edits onto the latest rule for explicit review.
// Keep the editor and its original revision intact when the user goes back.
func (d *reminderDraft) proposal(current reminderRule) reminderRule {
	r, old := d.pending, d.original
	if d.deleting {
		return current
	}
	if r.name == old.name {
		r.name = current.name
	}
	if r.prompt == old.prompt {
		r.prompt = current.prompt
	}
	if r.target == old.target {
		r.target = current.target
	}
	if r.enabled == old.enabled {
		r.enabled = current.enabled
	}
	if r.compact == old.compact && r.cron == old.cron && r.zone == old.zone {
		r.compact, r.cron, r.zone = current.compact, current.cron, current.zone
	} else if !r.compact && !old.compact && !current.compact {
		if r.cron == old.cron {
			r.cron = current.cron
		}
		if r.zone == old.zone {
			r.zone = current.zone
		}
	}
	r.revision = current.revision
	return r
}

func (t reminderTeam) reviewRecipient(id string) string {
	label := t.label(id)
	if id == "*" || label == singleLine(id) {
		return label
	}
	return label + "  ·  " + singleLine(id)
}

func (a *boardApp) reviewReminder(d *reminderDraft) {
	if d.problem = d.validate(); d.problem != "" {
		return
	}
	p := a.reminders
	if p.problem != "" {
		d.problem = "Esc to close, then r to refresh before reviewing."
		return
	}
	if d.room != p.team.room {
		d.problem = "Original team unavailable. Refresh before editing."
		return
	}
	r := d.pending
	var comparison string
	if d.original.revision > 0 {
		current, found := p.currentRule(d.original.id)
		if !found {
			d.problem = "Rule unavailable. Draft kept. Refresh or discard."
			return
		}
		if current.revision != d.original.revision {
			if d.toggle && current.enabled == r.enabled {
				d.problem = "Already changed. Discard this draft."
				return
			}
			r = d.proposal(current)
			comparison = fmt.Sprintf("Changed elsewhere · revision %d → %d\n", d.original.revision, current.revision)
			if !d.deleting {
				comparison += fmt.Sprintf("Current  %s · %s · %s\n         %s\n%s\n\nProposed change\n", current.title(), p.team.reviewRecipient(current.target), current.state(), current.when(), sanitize(current.prompt))
			}
		}
	}
	d.checking = true
	a.submit("", func(core *Core) func(*boardApp) {
		next, field, problem := "Permanent · history retained. Re-create to restore.", "", ""
		if !d.deleting {
			next, field, problem = reminderNext(r, int64(nowMS()))
		}
		if r.id == "" && problem == "" {
			id, err := newV4()
			if err != nil {
				problem = "Could not create a rule ID."
			} else {
				r.id = id
			}
		}
		return func(a *boardApp) {
			if a.reminders != p || p.draft != d {
				return
			}
			d.checking = false
			if problem != "" {
				d.problem = singleLine(problem)
				if i := slices.Index(d.labels, field); i >= 0 {
					d.state.Focus = tui.Focus{Kind: tui.FocusField, Index: i}
				}
				return
			}
			d.review = true
			d.pending.id = r.id
			d.reviewed = r
			name := r.title()
			if r.revision != 0 {
				name += fmt.Sprintf("  ·  revision %d\nRule ID  %s", r.revision, singleLine(r.id))
			}
			d.summary = comparison + fmt.Sprintf("Team     %s\nSend to  %s\nRule     %s\nTrigger  %s\n%s\n\n%s\n\nReason   %s", singleLine(p.team.name), p.team.reviewRecipient(r.target), name, r.when(), next, sanitize(r.prompt), d.reason())
			title, action := "Review reminder", "Save"
			if d.deleting {
				title, action = "Delete permanently?", "Delete"
			} else if d.toggle {
				action = "Disable"
				if r.enabled {
					action = "Enable"
				}
				title = action + " reminder?"
			} else if comparison != "" {
				title, action = "Review updated reminder", "Apply draft"
			}
			d.dialog = tui.Dialog{Kind: tui.DialogConfirm, Title: title, Placement: tui.PlacementCenter, Buttons: []tui.Button{tui.PrimaryButton("Back"), tui.SecondaryButton(action)}, Hints: "←→ choose · Enter confirm"}
			d.scroll = tui.ScrollState{}
			d.returnFocus = d.state.Focus
			d.state = tui.NewDialogState(nil, d.dialog.Buttons)
			d.hits = tui.DialogHits{}
		}
	})
}

func reminderNext(r reminderRule, now int64) (next, field, problem string) {
	if r.compact {
		if !r.enabled {
			return "Off · no reminders will be sent.", "", ""
		}
		return "On · Claude and Codex only. No wake.", "", ""
	}
	loc, bad := time.LoadLocation(r.zone)
	if bad != nil || r.zone == "Local" {
		return "", "Time zone", "Invalid zone · try UTC"
	}
	schedule, err := ParseCronSchedule(jobcalendar.Cron(r.cron), r.zone, now)
	if err != nil {
		return "", "Schedule", err.Message
	}
	if !r.enabled {
		return "Off · no reminders will be sent.", "", ""
	}
	at, ok, e := schedule.NextAfter(now)
	if e != nil {
		return "", "Schedule", e.Message
	}
	if !ok {
		return "", "Schedule", "No next time. Check the schedule and time zone."
	}
	return "On · next scheduled for " + time.UnixMilli(at).In(loc).Format("Mon 02 Jan 2006 15:04 MST"), "", ""
}

func (a *boardApp) reminderEvent(ev tui.Event) {
	p := a.reminders
	d := p.draft
	if p.saving || d.checking {
		return
	}
	// Input can arrive between opening a draft (or switching triggers)
	// and its first paint. Check the same geometry the painter will use.
	if d.hits.Content.IsEmpty() && !(ev.Kind == tui.EventKey && ev.Key.Code.Kind == tui.KeyEsc) {
		_, _, body, _ := workspaceBands(a.screen)
		if d.areas(body).Content.IsEmpty() {
			return
		}
	}
	var in tui.DialogInput
	fields := d.fields
	if d.review {
		fields = nil
	}
	f := d.state.Focus
	switch ev.Kind {
	case tui.EventKey:
		if d.review && d.scroll.Input(ev) {
			return
		}
		if !d.review && f.Kind == tui.FocusField && d.labels[f.Index] == "Send to" && ev.Key.Code == tui.CharKey('/') && ev.Key.Modifiers == 0 {
			a.pickReminderRecipient()
			return
		}
		if !d.review && f.Kind == tui.FocusField && d.labels[f.Index] == "Message" && d.messageKey(f.Index, ev.Key) {
			return
		}
		in = agentDialogKey(&d.state, d.dialog.Kind, ev.Key, fields, d.dialog.Buttons, -1)
		if !d.review && f.Kind == tui.FocusField && fields[f.Index] == tui.FieldText && ev.Key.Modifiers.Intersects(tui.KeyModAlt|tui.KeyModControl) {
			in = tui.DialogInput{Kind: tui.DialogInputField, Index: f.Index, Key: ev.Key}
		}
	case tui.EventPaste:
		if !d.review && f.Kind == tui.FocusField && fields[f.Index] == tui.FieldText {
			value := lineBreaks(ev.Paste)
			if hasControl(value, "\n") {
				d.problem = "Paste contains control characters."
				return
			}
			if d.labels[f.Index] != "Message" {
				value = singleLine(value)
			}
			d.insert(f.Index, value)
		}
		return
	case tui.EventMouse:
		if d.hits.Outer.IsEmpty() {
			return
		}
		if ev.Mouse.Kind == tui.MouseMoved {
			at := tui.Position{X: ev.Mouse.Column, Y: ev.Mouse.Row}
			for _, r := range d.hits.Buttons {
				if r != nil && r.Contains(at) {
					a.pointerCue = *r
					return
				}
			}
			for i, r := range d.hits.Fields {
				if fields[i] == tui.FieldChoice && r.Contains(at) {
					a.pointerCue = r
					return
				}
			}
			return
		}
		in = d.state.Mouse(ev.Mouse, d.hits, d.dialog.Buttons)
		if d.review {
			d.scroll.Input(ev)
		} else if d.scroll.Limit() > 0 && d.scroll.Input(ev) {
			// Wheel navigation keeps the caret in the visible field window.
			first := d.scroll.Offset()
			last := first + int(d.hits.Content.Height) - 1
			i := first
			if f.Kind == tui.FocusField {
				i = min(max(first, f.Index), last)
			}
			d.state.Focus = tui.Focus{Kind: tui.FocusField, Index: i}
		} else if left(ev.Mouse, tui.MouseDown) {
			for i, r := range d.hits.Fields {
				if r.Contains(tui.Position{X: ev.Mouse.Column, Y: ev.Mouse.Row}) {
					if fields[i] == tui.FieldChoice {
						if d.labels[i] == "Send to" && ev.Mouse.Column > r.X && ev.Mouse.Column < r.Right()-1 {
							a.pickReminderRecipient()
							return
						}
						step := 1
						if ev.Mouse.Column == r.X {
							step = -1
						}
						d.choice(p.team, i, step)
					} else {
						_, offset := d.textLayout(i, r, f.Kind == tui.FocusField && f.Index == i)
						d.editors[i].Place(r.Width, offset+int(ev.Mouse.Row-r.Y), int(ev.Mouse.Column-r.X), false)
					}
				}
			}
		}
	}
	switch in.Kind {
	case tui.DialogInputCancel:
		if d.review {
			d.review = false
			d.form()
		} else {
			d.shown = false
			d.hits = tui.DialogHits{}
		}
	case tui.DialogInputChoose:
		if d.hits.Content.IsEmpty() || in.Index >= len(d.hits.Buttons) || d.hits.Buttons[in.Index] == nil {
			return
		}
		switch {
		case d.review && in.Index == 1:
			a.saveReminder(d)
		case d.review:
			d.review = false
			d.form()
		case in.Index == 1:
			p.draft = nil
			a.reminderDraft = nil
			if p.problem != "" {
				a.loadReminders(p.team.room, 0)
			}
		default:
			a.reviewReminder(d)
		}
	case tui.DialogInputField:
		d.problem = ""
		i := in.Index
		if fields[i] == tui.FieldChoice {
			step := 1
			if in.Key.Code.Kind == tui.KeyLeft {
				step = -1
			}
			d.choice(p.team, i, step)
		} else if in.Key.Code.Kind == tui.KeyChar && in.Key.Modifiers&^tui.KeyModShift == 0 && !isControl(in.Key.Code.Char) {
			d.insert(i, string(in.Key.Code.Char))
		} else {
			// Home, End and line deletion cover the full single-line value.
			w := ^uint16(0)
			if d.labels[i] == "Message" && i < len(d.hits.Fields) {
				w = max(1, d.hits.Fields[i].Width)
			}
			d.editors[i].Key(in.Key, w, d.limit(i))
		}
	}
}

// Preview every field from the start. A focused message uses the composer's
// normal wrapped rows so editing and vertical movement share a layout.
func (d *reminderDraft) textLayout(i int, r tui.Rect, active bool) (tui.EditorLayout, int) {
	layout := d.editors[i].Layout(r.Width)
	if active && d.labels[i] == "Message" {
		return layout, layout.Reveal(0, r.Height)
	}
	// A wrap added for the caret starts at the previous row's end.
	// A real trailing newline consumes bytes and stays visible.
	lines := *layout.Lines
	if last := len(lines) - 1; last > 0 && len(lines[last].Cells) == 0 && lines[last].Start == lines[last-1].End {
		lines = lines[:last]
		layout.Lines = &lines
		if layout.Cursor[0] == last {
			layout.Cursor = [2]int{last - 1, int(r.Width)}
		}
	}
	if !active {
		return layout, 0
	}
	return layout, layout.Reveal(0, r.Height)
}

// Editor.Key consumes printable keys even when the edit exceeds the limit.
// Use Insert for all text so typing, paste and newlines give the same feedback.
func (d *reminderDraft) insert(i int, text string) {
	d.problem = ""
	if !d.editors[i].Insert(text, d.limit(i)) {
		d.problem = fmt.Sprintf("%s limit · %d bytes", d.labels[i], d.limit(i))
	}
}

// Match the Talk composer's newline keys. Keep vertical movement inside
// wrapped messages until the cursor reaches the first or last visual line.
func (d *reminderDraft) messageKey(i int, key tui.KeyEvent) bool {
	if key.Kind == tui.KeyRelease {
		return false
	}
	e := &d.editors[i]
	switch {
	case key.Code.Kind == tui.KeyEnter && key.Modifiers.Intersects(tui.KeyModShift|tui.KeyModAlt),
		key.Modifiers == tui.KeyModControl && (key.Code == tui.CharKey('j') || key.Code == tui.CharKey('n')):
		d.insert(i, "\n")
		return true
	case (key.Code.Kind == tui.KeyUp || key.Code.Kind == tui.KeyDown) && i < len(d.hits.Fields):
		width := max(1, d.hits.Fields[i].Width)
		layout := e.Layout(width)
		if key.Code.Kind == tui.KeyUp && layout.Cursor[0] > 0 || key.Code.Kind == tui.KeyDown && layout.Cursor[0]+1 < len(*layout.Lines) {
			return e.Key(key, width, d.limit(i))
		}
	}
	return false
}

func (d *reminderDraft) limit(i int) int {
	switch d.labels[i] {
	case "Name":
		return 128
	case "Message":
		return 4096
	default:
		return 512
	}
}

func (d *reminderDraft) areas(body tui.Rect) tui.ModalAreas {
	rows := len(d.fields)
	height := uint16(rows + 9)
	if d.review {
		rows = strings.Count(d.summary, "\n") + 1
		height = body.Height
	}
	areas := d.dialog.Areas(body, [2]uint16{min(body.Width, 80), min(body.Height, height)}, true)
	// Spend the vertical margins on fields before scrolling. Keep the
	// normal dialog width, even on a wide, short board.
	dialog := d.dialog
	if int(areas.Content.Height) < rows {
		dialog.Placement = tui.PlacementBody
		body.X, body.Width = areas.Outer.X, areas.Outer.Width
		areas = dialog.Areas(body, [2]uint16{}, true)
	}
	dialog.Hints = ""
	if areas.Content.IsEmpty() || areas.Footer.Width < dialog.FooterWidth() {
		return tui.ModalAreas{}
	}
	return areas
}

func (a *boardApp) paintReminderDraft(b *tui.Buffer, body tui.Rect) {
	p := a.reminders
	d := p.draft
	areas := d.areas(body)
	if areas.Content.IsEmpty() {
		d.hits = tui.DialogHits{}
		tui.PaintLeft(b, takeTop(&body, 1), tui.StyledLine("Resize to edit · Esc to go back", a.role(clistyle.RoleMuted)))
		return
	}
	var lines []string
	if d.review {
		lines = reminderLines(d.summary, areas.Content.Width)
		if spare := int(areas.Content.Height) - len(lines); spare > 0 && areas.Outer.Height < body.Height {
			areas = d.dialog.Areas(body, [2]uint16{areas.Outer.Width, areas.Outer.Height - uint16(spare)}, true)
		}
	}
	d.hits = d.dialog.Paint(areas, &d.state, b, tui.DialogLook{Theme: a.look.Theme, Depth: a.look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(b, areas, d.deleting)
	area := areas.Content
	var hint string
	if d.review {
		d.scroll.Update(area, len(lines), nil)
		for _, line := range lines[d.scroll.Offset():] {
			if area.IsEmpty() {
				break
			}
			tui.PaintLeft(b, takeTop(&area, 1), tui.StyledLine(line, a.role(clistyle.RoleText)))
		}
		hint = "←→ pick · Enter"
		if position, ok := d.scroll.OverflowPosition(); ok {
			hint = reminderPosition("PgUp/PgDn · ", position, areas.Status.Width)
		} else if areas.Footer.Width >= d.dialog.FooterWidth() {
			hint = "Check the details before confirming."
		}
	} else {
		hint = a.paintReminderFields(b, areas)
	}
	role := clistyle.RoleMuted
	if d.checking {
		hint = "⠋ Checking schedule…"
	}
	if p.saving {
		hint = "⠋ Saving…"
	}
	if d.problem != "" {
		hint = d.problem
		role = clistyle.RoleBlocked
	}
	tui.PaintLeft(b, areas.Status, tui.StyledLine(fit(hint, int(areas.Status.Width)), a.role(role)))
}

func reminderPosition(prefix, position string, width uint16) string {
	if clistyle.DisplayWidth(prefix+position) > int(width) {
		position, _, _ = strings.Cut(position, " · ")
	}
	if clistyle.DisplayWidth(prefix+position) > int(width) {
		return position
	}
	return prefix + position
}

func (a *boardApp) paintReminderFields(b *tui.Buffer, areas tui.ModalAreas) string {
	p := a.reminders
	d := p.draft
	area := areas.Content
	if d.toggle || d.deleting {
		// The reason is the only editable field. Keep it visible even
		// when the terminal cannot fit the read-only context above it.
		for _, pair := range [][2]string{
			{"Send to", p.team.label(d.original.target)},
			{"Rule ID", singleLine(d.original.id)},
			{"Trigger", d.original.when()},
		} {
			if area.Height <= 1 {
				break
			}
			row := takeTop(&area, 1)
			tui.PaintLeft(b, takeLeft(&row, 12), tui.StyledLine(pair[0], a.role(clistyle.RoleMuted)))
			tui.PaintLeft(b, row, tui.StyledLine(fit(pair[1], int(row.Width)), a.role(clistyle.RoleText)))
		}
	}
	hint := "←→ pick · Enter"
	var selected *tui.LineRange
	if f := d.state.Focus; f.Kind == tui.FocusField {
		selected = &tui.LineRange{Start: f.Index, End: f.Index + 1}
	}
	d.scroll.Update(area, len(d.fields), selected)
	if position, ok := d.scroll.OverflowPosition(); ok {
		note := reminderPosition("Fields ", position, areas.Position.Width)
		tui.PaintLeft(b, areas.Position, tui.StyledLine(note+" ", a.role(clistyle.RoleMuted)))
	}
	// Preserve logical indices for focus, clicks and cursor movement.
	d.hits.Fields = make([]tui.Rect, len(d.fields))
	for i := d.scroll.Offset(); i < len(d.fields) && !area.IsEmpty(); i++ {
		label := d.labels[i]
		h := uint16(1)
		if label == "Message" && d.scroll.Limit() == 0 {
			h = area.Height - uint16(len(d.fields)-i-1)
		}
		row := takeTop(&area, h)
		value := row
		caption := takeLeft(&value, 12)
		tui.PaintLeft(b, caption, tui.StyledLine(label, a.role(clistyle.RoleMuted)))
		d.hits.Fields[i] = value
		active := d.state.Focus.Kind == tui.FocusField && d.state.Focus.Index == i
		if active {
			a.formFocus(b, row, value)
		}
		if d.fields[i] == tui.FieldChoice {
			text := p.team.label(d.pending.target)
			if label == "Trigger" {
				text = "Timer"
				if d.pending.compact {
					text = "After compaction"
				}
			}
			if label == "Enabled" {
				text = d.pending.state()
			}
			text = "‹ " + strings.TrimRight(fit(text, max(0, int(value.Width)-4)), " ") + " ›"
			value.Width = min(value.Width, uint16(clistyle.DisplayWidth(text)))
			d.hits.Fields[i] = value
			style := a.role(clistyle.RoleAccent)
			if a.pointerCue == value {
				style = a.look.keycap(true)
			}
			tui.PaintLeft(b, value, tui.StyledLine(text, style))
		} else {
			e := &d.editors[i]
			layout, offset := d.textLayout(i, value, active)
			more := ""
			if offset > 0 {
				more += "↑"
			}
			if offset+int(value.Height) < len(*layout.Lines) {
				more += "↓"
			}
			if more != "" {
				tui.PaintRight(b, caption, tui.StyledLine(more+" ", a.role(clistyle.RoleAccent)))
			}
			if layout.Cursor[1] == int(value.Width) {
				value.Width++
			}
			caret := layout.Paint(b, value, offset, e.Selection(), a.role(clistyle.RoleText), a.look.selection())
			if active {
				a.inputCaret = caret
			}
		}
		if active {
			hint = "← → change choice"
			compact := ""
			switch label {
			case "Send to":
				hint = "← → change · / or click name to find an agent"
				compact = "← → change · / find"
			case "Schedule":
				hint = "Daily 09:00 · Weekdays 09:00 · or five cron fields"
				compact = "Daily 09:00 or cron"
			case "Trigger":
				hint = "Timer or after compaction (Claude and Codex only)."
				compact = "← → change trigger"
				if d.pending.compact {
					compact = "Claude and Codex only"
				}
			case "Reason":
				hint = "Required for history"
			case "Time zone":
				hint = "Use UTC or a city zone such as Asia/Taipei."
				compact = "UTC or Asia/Taipei"
			case "Name":
				hint = "e.g. Morning review"
			case "Message":
				hint = "Ctrl+N new line · ↑↓ move in message"
				if extra := " · Ctrl+Home / Ctrl+End jump"; clistyle.DisplayWidth(hint+extra) <= int(areas.Status.Width) {
					hint += extra
				}
				compact = "Ctrl+N new line"
			}
			if compact != "" && clistyle.DisplayWidth(hint) > int(areas.Status.Width) {
				hint = compact
			}
		}
	}
	return hint
}

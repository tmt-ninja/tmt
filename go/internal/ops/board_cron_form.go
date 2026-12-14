package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A request retains the viewed revision and actor across editing and the
// lane handoff. Only the lane resolves names or calls the job service.
type cronRequest struct {
	actor           ManagementActor
	change          CronChange
	owner, schedule string
	manual          bool
}

func (req cronRequest) run(core *Core) (string, *SquadError) {
	actor, err := CronActor(core, nil)
	if err != nil {
		return "", err
	}
	if actor.ID != req.actor.ID {
		return "", newError("SQUAD_CRON_PERMISSION_DENIED", "The caller changed. Reopen Timers.")
	}
	c := req.change
	if req.manual {
		id, e := newV4()
		if e != nil {
			return "", newError("SQUAD_CRON_CLOCK_IO", rustIOError(e))
		}
		_, _, _, err := RunCronManual(core, c.Key, actor, c.ExpectedRevision, id)
		return c.Key.ID + " sent", err
	}
	if c.Add || c.Mutation.Kind == CronReassign {
		owner, err := CronMember(core, strings.TrimSpace(req.owner))
		if err != nil {
			return "", err
		}
		if c.Add {
			c.OwnerID = owner.ID
		} else {
			c.Mutation.OwnerID = owner.ID
		}
	}
	now := int64(nowMS())
	if c.Add {
		zone, err := LocalZone()
		if err != nil {
			return "", err
		}
		c.Schedule, err = ParseScheduleText(req.schedule, zone, now)
		if err != nil {
			return "", err
		}
	}
	result, err := ApplyCron(core, actor, c, now)
	if err != nil {
		return "", err
	}
	if len(result.Warnings) > 0 {
		return result.Warnings[0].Message, nil
	}
	if !result.Changed {
		return "No changes", nil
	}
	if !c.Add && c.Mutation.Kind == CronRemove {
		return c.Key.ID + " deleted", nil
	}
	return result.Job.Job.ID() + " saved", nil
}

func (a *boardApp) postCron(req cronRequest) {
	if a.cron.writing {
		return
	}
	a.cron.writing = true
	a.submit("Updating timer…", func(core *Core) func(*boardApp) {
		message, err := req.run(core)
		return func(a *boardApp) {
			a.cron.writing = false
			a.cron.due = true
			a.orch.requested = nil
			if err != nil {
				a.notice = &boardNotice{text: err.Message, failed: true}
				return
			}
			a.cron.draft = nil
			a.say(message)
		}
	})
}

type cronDraft struct {
	scopeOwner string
	shown      bool
	req        cronRequest
	original   *JobView
	labels     []string
	editors    []tui.Editor
	fields     []tui.FieldKind
	dialog     tui.Dialog
	state      tui.DialogState
	hits       tui.DialogHits
	problem    string
}

func (d *cronDraft) add(label, value string) {
	d.labels = append(d.labels, label)
	d.editors = append(d.editors, tui.NewEditor(value))
	d.fields = append(d.fields, tui.FieldText)
}

// A caller outside Timers supplies the displayed scope and revision without
// opening a list. The same worker still rechecks the actor and job.
func (a *boardApp) cronScopedAction(key rune, v *JobView, room, owner string) {
	s := &a.cron
	if s.writing {
		a.say("Updating timer…")
		return
	}
	if s.cron == nil || s.failure != nil {
		a.say("Reload timers before changing a job.")
		return
	}
	if s.cron.refusal != "" {
		a.say(s.cron.refusal)
		return
	}
	req := cronRequest{actor: s.cron.actor}
	if key != 'n' {
		if v == nil {
			return
		}
		req.change.Key = jobKeyOf(&v.Job)
		req.change.ExpectedRevision = v.Job.Revision
	} else {
		req.change.Add = true
		req.change.RoomID = room
		if req.change.RoomID == "" && v != nil {
			req.change.RoomID = v.Job.RoomID
		}
		if req.change.RoomID == "" {
			a.say("Select a squad before adding a timer.")
			return
		}
		req.change.Squad = a.cronScopeName(req.change.RoomID)
	}
	switch key {
	case 'p':
		req.change.Mutation.Kind = CronPauseJob
		if v.Job.Pause != nil {
			req.change.Mutation.Kind = CronResume
		}
		a.postCron(req)
		return
	case 'x':
		req.manual = true
		a.postCron(req)
		return
	case 'o':
		req.change.Mutation.Kind = CronReassign
	case 'd':
		req.change.Mutation.Kind = CronRemove
	case 'n', 'E':
	default:
		return
	}
	a.modal = true
	if old := s.draft; old != nil && old.req.actor.ID == req.actor.ID &&
		old.req.change.Key == req.change.Key && old.req.change.RoomID == req.change.RoomID &&
		old.req.change.ExpectedRevision == req.change.ExpectedRevision &&
		old.req.change.Mutation.Kind == req.change.Mutation.Kind && old.scopeOwner == owner {
		old.shown = true
		s.list = nil
		return
	}
	d := &cronDraft{shown: true, req: req, original: v, scopeOwner: owner}
	d.dialog = tui.Dialog{Kind: tui.DialogForm, Placement: tui.PlacementCenter, Buttons: []tui.Button{tui.PrimaryButton("Save"), tui.SecondaryButton("Cancel")}, Hints: "↑↓ fields · Enter save · Esc back"}
	switch key {
	case 'n':
		d.dialog.Title = "New timer · " + req.change.Squad
		if snap := a.snapshot(); snap != nil && snap.Roster.Members[owner] != nil {
			owner = snap.Roster.Members[owner].Name
		}
		d.add("Owner", owner)
		d.add("Schedule", "every 30m")
		d.add("Message", "")
	case 'E':
		d.dialog.Title = "Edit timer · " + v.Job.ID()
		d.add("Schedule", ScheduleText(v.Job.Schedule))
		d.add("Message", v.Job.Message)
	case 'o':
		d.dialog.Title = "Reassign timer · " + v.Job.ID()
		d.add("Owner", "")
	case 'd':
		d.dialog = tui.Dialog{Kind: tui.DialogConfirm, Title: "Delete timer " + v.Job.ID() + "?", Placement: tui.PlacementCenter, Buttons: []tui.Button{tui.PrimaryButton("Cancel"), tui.SecondaryButton("Delete").WithDestructive(true)}}
	}
	d.state = tui.NewDialogState(d.fields, d.dialog.Buttons)
	s.draft, s.list = d, nil
}

func (d *cronDraft) request(now int64) (cronRequest, string) {
	r := d.req
	switch {
	case r.change.Add:
		r.owner = strings.TrimSpace(d.editors[0].String())
		r.schedule = strings.TrimSpace(d.editors[1].String())
		r.change.Message = d.editors[2].String()
		if r.owner == "" {
			return r, "Enter an owner."
		}
		if err := validCronMessage(r.change.Message); err != nil {
			return r, err.Message
		}
	case r.change.Mutation.Kind == CronReassign:
		r.owner = strings.TrimSpace(d.editors[0].String())
		if r.owner == "" {
			return r, "Enter an owner."
		}
	case r.change.Mutation.Kind == CronEdit:
		original := d.original.Job
		schedule := strings.TrimSpace(d.editors[0].String())
		if schedule != ScheduleText(original.Schedule) {
			parsed, err := ParseScheduleText(schedule, original.Schedule.s.Zone(), now)
			if err != nil {
				return r, err.Message
			}
			r.change.Mutation.Schedule = &parsed
		}
		if message := d.editors[1].String(); message != original.Message {
			if err := validCronMessage(message); err != nil {
				return r, err.Message
			}
			r.change.Mutation.Message = &message
		}
	}
	return r, ""
}

func (a *boardApp) cronFormEvent(ev tui.Event) {
	d := a.cron.draft
	var in tui.DialogInput
	switch ev.Kind {
	case tui.EventKey:
		in = d.state.Key(d.dialog.Kind, ev.Key, d.fields, d.dialog.Buttons)
	case tui.EventMouse:
		in = d.state.Mouse(ev.Mouse, d.hits, d.dialog.Buttons)
	case tui.EventPaste:
		if f := d.state.Focus; f.Kind == tui.FocusField {
			d.editors[f.Index].Insert(ev.Paste, 1<<20)
			d.problem = ""
		}
		return
	}
	switch in.Kind {
	case tui.DialogInputField:
		width := uint16(1)
		if in.Index < len(d.hits.Fields) {
			width = d.hits.Fields[in.Index].Width
		}
		d.editors[in.Index].Key(in.Key, width, 1<<20)
		d.problem = ""
	case tui.DialogInputChoose, tui.DialogInputCancel:
		confirm := d.dialog.Kind == tui.DialogConfirm
		if in.Kind == tui.DialogInputChoose && (in.Index == 1) == confirm {
			req, problem := d.request(int64(a.nowMS))
			if problem != "" {
				d.problem = problem
				return
			}
			a.postCron(req)
		}
		d.shown, a.modal = false, false
		if confirm {
			a.cron.draft = nil
		}
	}
}

func (d *cronDraft) paint(buffer *tui.Buffer, body tui.Rect, look Look) {
	height := uint16(6 + len(d.fields))
	if len(d.fields) > 1 {
		height += 3
	}
	areas := d.dialog.Areas(body, [2]uint16{min(body.Width, 76), min(body.Height, height)}, true)
	d.hits = d.dialog.Paint(areas, &d.state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	if d.dialog.Kind == tui.DialogConfirm {
		tui.PaintLeft(buffer, areas.Content, tui.StyledLine(firstLine(d.original.Job.Message), look.role(clistyle.RoleText)))
		return
	}
	area := areas.Content
	for i, label := range d.labels {
		if area.Y >= area.Bottom() || area.Width <= 11 {
			break
		}
		line := tui.NewRect(area.X, area.Y, 10, 1)
		field := tui.NewRect(area.X+10, area.Y, area.Width-10, 1)
		if label == "Message" {
			field.Height = area.Height
		}
		d.hits.Fields = append(d.hits.Fields, field)
		style := look.role(clistyle.RoleMuted)
		active := d.state.Focus.Kind == tui.FocusField && d.state.Focus.Index == i
		if active {
			style = look.keycap(true)
		}
		tui.PaintLeft(buffer, line, tui.StyledLine(label, style))
		editor := &d.editors[i]
		layout := editor.Layout(field.Width)
		cursor := layout.Paint(buffer, field, layout.Reveal(0, field.Height), editor.Selection(), look.role(clistyle.RoleText), look.selection())
		if active && cursor != nil {
			buffer.SetStyle(tui.NewRect(cursor.X, cursor.Y, 1, 1), look.selection())
		}
		area.Y++
		area.Height--
	}
	tui.PaintLeft(buffer, areas.Status, tui.StyledLine(d.problem, look.role(clistyle.RoleBlocked)))
}

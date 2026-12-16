package ops

import (
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type cronReview struct {
	req    cronRequest
	text   string
	ready  bool
	state  tui.DialogState
	hits   tui.DialogHits
	scroll tui.ScrollState
}

func (a *boardApp) previewCron(d *cronDraft, req cronRequest) {
	r := &cronReview{state: tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons}}, text: "Calculating scheduled invocations…"}
	d.review = r
	var old JobView
	if d.original != nil {
		old = *d.original
	}
	clock := "clock unknown"
	if a.cron.failure != nil {
		clock += " · latest read failed: " + *a.cron.failure
	} else if a.cron.cron != nil {
		clock = a.cron.clockText(a.nowMS)
	}
	a.submit("", func(*Core) func(*boardApp) {
		text, problem := req.project(old, int64(nowMS()))
		return func(a *boardApp) {
			if a.cron.draft != d || !d.shown || d.review != r {
				return
			}
			if problem != "" {
				r.text = "Preview unavailable: " + problem + " Nothing written."
				return
			}
			r.req, r.ready, r.text = req, true, clock+"\n"+text
			r.hits = tui.DialogHits{}
		}
	})
}

// Freeze the elapsed schedule anchor as well as the viewed revision. Applying
// the review must not reparse a relative schedule against a different clock.
func (req *cronRequest) project(old JobView, now int64) (string, string) {
	c := &req.change
	schedule, message := old.Job.Schedule, old.Job.Message
	var description string
	if c.Add {
		zone, err := LocalZone()
		if err != nil {
			return "", err.Message
		}
		schedule, err = ParseScheduleText(req.schedule, zone, now)
		if err != nil {
			return "", err.Message
		}
		c.Schedule, message = schedule, c.Message
		description = "New timer · " + c.Squad + " · Owner: " + req.owner
	} else {
		description = fmt.Sprintf("%s · %s · Viewed revision: %d · %s", old.Squad, c.Key.ID, c.ExpectedRevision, old.StateLabel())
		if c.Mutation.Kind == CronReassign {
			description += "\nReassign owner: " + req.owner + " · pause state unchanged"
		}
		if c.Mutation.Kind == CronEdit {
			description = "Edit timer · " + description
			if schedule.s != nil && req.schedule != ScheduleText(schedule) {
				parsed, err := ParseScheduleText(req.schedule, schedule.s.Zone(), now)
				if err != nil {
					return "", err.Message
				}
				c.Mutation.Schedule = &parsed
				schedule = parsed
			}
		}
		if c.Mutation.Message != nil {
			message = *c.Mutation.Message
		}
	}
	if schedule.s == nil {
		return "", "Stored schedule unavailable."
	}
	zone := schedule.s.Zone()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return "", "Schedule timezone unavailable."
	}
	count, cursor, next, suffix := 0, now, "", ""
	for {
		at, ok, e := schedule.NextAfter(cursor)
		if e != nil {
			return "", e.Message
		}
		if !ok || at > now+86400000 {
			break
		}
		if at <= cursor {
			return "", "Schedule did not advance."
		}
		if count == 4096 {
			suffix = "+ (preview capped)"
			break
		}
		count++
		if count <= 3 {
			next += "\nNext: " + time.UnixMilli(at).In(loc).Format("2006-01-02 15:04:05 MST")
		}
		cursor = at
	}
	return fmt.Sprintf("%s\nSchedule: %s · %s\nScheduled invocations in next 24h: %d%s%s\nSubject to owner and clock state.\nMessage: %s", description, ScheduleText(schedule), zone, count, suffix, next, message), ""
}

func (r *cronReview) dialog() tui.Dialog {
	buttons := []tui.Button{tui.SecondaryButton("Cancel")}
	if r.ready {
		buttons = append(buttons, tui.PrimaryButton("Apply"))
	}
	return tui.Dialog{Title: "Review timer", Kind: tui.DialogConfirm, Placement: tui.PlacementCenter, Buttons: buttons, Hints: "←→ choose · ↑↓ scroll · Esc edit"}
}

func (r *cronReview) paint(b *tui.Buffer, body tui.Rect, look Look) {
	dialog := r.dialog()
	areas := dialog.Areas(body, [2]uint16{min(body.Width, 86), min(body.Height, 20)}, true)
	r.hits = dialog.Paint(areas, &r.state, b, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	if areas.Content.Height == 0 || areas.Content.Width == 0 {
		r.hits.Buttons = nil
		return
	}
	lines := noteWrap(sanitize(r.text), int(areas.Content.Width))
	r.scroll.Update(areas.Content, len(lines), nil)
	area := areas.Content
	for _, line := range lines[r.scroll.Offset():] {
		if area.Height == 0 {
			break
		}
		tui.PaintLeft(b, takeTop(&area, 1), tui.StyledLine(line, look.role(clistyle.RoleText)))
	}
	tui.PaintLeft(b, areas.Status, tui.StyledLine(r.scroll.Position(), look.role(clistyle.RoleMuted)))
}

func (a *boardApp) cronReviewEvent(d *cronDraft, ev tui.Event) {
	r := d.review
	buttons := r.dialog().Buttons
	var in tui.DialogInput
	switch ev.Kind {
	case tui.EventKey:
		if ev.Key.Code.Kind == tui.KeyUp || ev.Key.Code.Kind == tui.KeyDown {
			r.scroll.Input(ev)
			return
		}
		in = r.state.Key(tui.DialogConfirm, ev.Key, nil, buttons)
	case tui.EventMouse:
		in = r.state.Mouse(ev.Mouse, r.hits, buttons)
	}
	switch in.Kind {
	case tui.DialogInputCancel:
		d.review = nil
	case tui.DialogInputChoose:
		if in.Index == 0 {
			d.review = nil
			return
		}
		if !r.ready || len(r.hits.Buttons) != 2 || r.hits.Buttons[1] == nil {
			return
		}
		d.review, d.shown, a.modal = nil, false, false
		a.postCron(r.req)
	case tui.DialogInputIgnored:
		r.scroll.Input(ev)
	}
}

package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The deck is a public projection. Only Timers has the actor and editable
// definition. Join on the room-scoped key and the displayed revision.
func (a *boardApp) activityJobAction(key rune) {
	s := &a.orch
	snap := s.snapshot()
	if !s.onPage(deckJobs) || s.failure != nil || s.unavailable || snap == nil || snap.jobs.listed == nil {
		a.say("Reload Jobs before making a change.")
		return
	}
	if key == 'n' {
		if hasMember(snap, s.selected) && a.snapshot() != nil {
			for _, squad := range a.snapshot().Roster.Squads {
				if slices.Contains(squad.Members, *s.selected) {
					a.cronScopedAction(key, nil, squad.RoomID, *s.selected)
					return
				}
			}
		}
		a.say("Select an agent in a squad to add a job.")
		return
	}
	row := s.selectedJob()
	if row == nil {
		a.say("Select a job first.")
		return
	}
	if row.key == nil {
		a.say(row.displayID + " was made with tmt orch job. Change it there.")
		return
	}
	if key == 'p' && row.state == cronJobNoOwner {
		a.say(row.displayID + " has no owner. Reassign it in Timers.")
		return
	}
	if c := a.cron.cron; c != nil && a.cron.failure == nil {
		for i := range c.jobs {
			v := &c.jobs[i]
			if jobKeyOf(&v.Job) != *row.key || v.Job.Revision != row.revision {
				continue
			}
			if key == 'E' {
				a.cronScopedAction(key, v, v.Job.RoomID, "")
				return
			}
			title := singleLine(row.displayID + " · " + row.name())
			action, question, detail := "Pause", "Pause "+title+"?", row.displayID+" stops running until it is resumed."
			if key == 'x' {
				owner := "its owner"
				if row.ownerName != nil {
					owner = singleLine(*row.ownerName)
				}
				action, question, detail = "Run now", "Run "+title+" now?", "Sends its message to "+owner+" once now; the schedule does not change."
			} else if v.Job.Pause != nil {
				action, question, detail = "Resume", "Resume "+title+"?", row.displayID+" runs on its schedule again."
			}
			actor := c.actor.ID
			a.confirmWith(question, []string{detail}, action, false, func(a *boardApp) {
				if current := a.cron.cron; current == nil || current.actor.ID != actor {
					a.say("The caller changed. Reopen Timers.")
					return
				}
				a.cronScopedAction(key, v, v.Job.RoomID, "")
			})
			return
		}
	}
	a.cron.due = true
	a.orch.requested = nil
	a.say("The job is out of date. Reloading Jobs and Timers.")
}

type activityJobText struct {
	title, text string
	sources     []string
	scroll      tui.ScrollState
	outer       tui.Rect
}

func (a *boardApp) openActivityJob() {
	row := a.orch.selectedJob()
	if row == nil {
		return
	}
	id, revision := row.jobID, row.revision
	a.submit("Reading job…", func(core *Core) func(*boardApp) {
		page, err := core.API("orchestration.read", Obj("view", "job", "jobId", id))
		return func(a *boardApp) {
			current := a.orch.selectedJob()
			if a.tab != TabActivity || !a.orch.onPage(deckJobs) || a.modalOpen() || current == nil || current.jobID != id || current.revision != revision {
				return
			}
			if err != nil {
				a.orchFailed(err)
				return
			}
			a.showActivityJob(current, Path(page, "job"))
		}
	})
}

func (a *boardApp) showActivityJob(row *cronJobRow, doc any) {
	text, ok := Str(Path(doc, "definition", "message"))
	rev, valid := U64(Path(doc, "revision"))
	if !ok || !valid || rev != row.revision || Path(doc, "jobId") != row.jobID {
		a.say("Could not verify this job. Reload Jobs and try again.")
		return
	}
	a.orch.jobText = &activityJobText{title: singleLine(row.name()), text: sanitize(text)}
}

func (m *activityJobText) paint(buffer *tui.Buffer, body tui.Rect, look Look) {
	d := tui.Dialog{Title: m.title, Kind: tui.DialogReadOnly, Placement: tui.PlacementCenter}
	height := min(30, max(4, strings.Count(strings.TrimSuffix(m.text, "\n"), "\n")+3))
	areas := d.Areas(body, [2]uint16{92, uint16(height)}, false)
	state := tui.NewDialogState(nil, nil)
	hits := d.Paint(areas, &state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	m.outer = areas.Outer
	area := hits.Content
	if area.IsEmpty() {
		return
	}
	rows := renderMarkdown(m.text, int(area.Width), look, nil).lines
	m.scroll.Update(area, len(rows), nil)
	for i, line := range rows[m.scroll.Offset():] {
		if i >= int(area.Height) {
			break
		}
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y+uint16(i), area.Width, 1), line)
	}
}

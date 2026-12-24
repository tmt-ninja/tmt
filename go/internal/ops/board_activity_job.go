package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The deck is a public projection. Only Timers has the actor and editable
// definition. Join on the room-scoped key and the displayed revision.
func (a *boardApp) activityJobAction(key rune) {
	s := &a.orch
	snap := s.snapshot()
	if !s.followNow {
		a.say("Return to Now before changing jobs.")
		return
	}
	if !s.onPage(deckJobs) || s.failure != nil || s.unavailable || snap == nil || snap.jobs.listed == nil {
		a.say("Reload Jobs before making a change.")
		return
	}
	if key == 'n' {
		owner := s.selected
		if target := a.selectedMember(); target != nil {
			owner = &target.Identity
		} else if !hasMember(snap, owner) && a.digestPanels().Shown(DigestList) {
			a.newJobPicker()
			return
		}
		if !hasMember(snap, owner) {
			a.say("Select an agent in a squad to add a job.")
			return
		}
		a.activityRoom(*owner, "New timer", func(app *boardApp, chosen OpsTarget) {
			if current := app.orch.snapshot(); current != nil && hasMember(current, &chosen.Identity) && app.orch.failure == nil && !app.orch.unavailable {
				app.cronScopedAction('n', nil, chosen.Room, chosen.Identity)
			} else {
				app.say("Refresh Jobs before adding a timer.")
			}
		})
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
	if (key == 'p' || key == 'x') && row.state == cronJobNoOwner {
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
			jobKey, rev := *row.key, row.revision
			a.confirmWith(question, []string{detail}, action, false, func(a *boardApp) {
				if current := a.cron.cron; current == nil || current.actor.ID != actor {
					a.say("The caller changed. Reopen Timers.")
					return
				}
				if latest := a.orch.selectedJob(); !a.orch.onPage(deckJobs) || !a.orch.followNow || a.orch.failure != nil || a.orch.unavailable || latest == nil || latest.key == nil || *latest.key != jobKey || latest.revision != rev || a.cron.failure != nil {
					a.say("The selected job changed. Review it again.")
					return
				}
				for i := range a.cron.cron.jobs {
					candidate := &a.cron.cron.jobs[i]
					if jobKeyOf(&candidate.Job) == jobKey && candidate.Job.Revision == rev {
						a.cronScopedAction(key, candidate, candidate.Job.RoomID, "")
						return
					}
				}
				a.say("Timer changed. Reload Jobs before trying again.")
			})
			return
		}
	}
	a.cron.due = true
	a.orch.requested = nil
	a.say("The job is out of date. Reloading Jobs and Timers.")
}

// The detail pane follows the painted job, not the roster cursor. It uses
// the same bounded report as Jobs. Opening the message is a separate read.
func (a *boardApp) jobCard(s *orchSnapshot) (string, []cardRow) {
	j := a.orch.selectedJob()
	switch {
	case a.orch.failure != nil || a.orch.unavailable || s.jobs.failed != "":
		return "Jobs", []cardRow{plainRow("Job details unavailable.", clistyle.RoleWaiting)}
	case s.jobs.listed == nil:
		return "Jobs", []cardRow{plainRow("Reading jobs…", clistyle.RoleMuted)}
	case j == nil:
		if len(s.jobs.listed.rows) > 0 {
			return "Jobs", []cardRow{plainRow("Select a job to see its schedule.", clistyle.RoleMuted)}
		}
		rows := []cardRow{plainRow("No scheduled messages.", clistyle.RoleText)}
		if a.orch.followNow {
			rows = append(rows, plainRow("Choose a recipient in People, then add a job here.", clistyle.RoleMuted))
		}
		return "Jobs", rows
	}
	title := j.displayID + "  /  " + singleLine(j.name())
	state, ink := a.jobWords(s, *j)
	owner := "Unassigned"
	if j.ownerName != nil {
		owner = singleLine(*j.ownerName)
	}
	if j.roomID != nil {
		if sq := a.rosterSquad(*j.roomID); sq != nil {
			owner += "  ·  " + singleLine(sq.Name)
		}
	}
	ownerRow := labelledRow("Owner", cardSpan{owner, clistyle.RoleText, true})
	stateRow := labelledRow("State", cardSpan{state, ink, true})
	lines := []cardRow{ownerRow, stateRow}
	if j.approved != nil {
		lines = append([]cardRow{stateRow}, checkCardRows(s, j)...)
	}
	if j.failure != nil {
		lines = append(lines, labelledRow("Failed", cardSpan{s.shortTime(j.failure.slotMS) + "  ·  " + singleLine(j.failure.code), clistyle.RoleBlocked, false}))
		if j.failure.message != "" {
			lines = append(lines, plainRow(singleLine(j.failure.message), clistyle.RoleText))
		}
	}
	if a.cron.idle() && j.state == cronJobReady {
		lines = append(lines, labelledRow("Next", cardSpan{"when a clock runs  ·  " + a.cron.idleText(a.nowMS, &a.clock), clistyle.RoleWaiting, true}))
	} else if j.failure != nil && j.failure.retried {
		lines = append(lines, labelledRow("Next", cardSpan{"tries again every minute", clistyle.RoleAccent, true}))
	} else if at := j.nextMS(); at != nil {
		label := "Next"
		if j.state == cronJobHeld && j.hold != nil && j.hold.untilMS != nil {
			label = "Held to"
		}
		lines = append(lines, labelledRow(label, cardSpan{s.shortTime(*at), clistyle.RoleAccent, true}))
	}
	lines = append(lines, labelledRow("Schedule", cardSpan{j.schedule, clistyle.RoleText, false}).because(s.document.timeZone))
	if j.approved != nil {
		lines = append(lines, ownerRow)
	}
	if !a.orch.followNow {
		lines = append(lines, plainRow("Job status is live. Return to Now to make changes.", clistyle.RoleWaiting))
	} else if j.key == nil {
		lines = append(lines, plainRow("Read only here  ·  edit with tmt orch job", clistyle.RoleMuted))
	}
	if j.approved != nil && !j.needsApproval() {
		span := cardSpan{"yes", clistyle.RoleWorking, false}
		switch {
		case !*j.approved:
			span = cardSpan{"no  ·  runs without one, approval is off", clistyle.RoleText, false}
		case j.approvalOff:
			span.text = "yes  ·  approval is off"
		}
		lines = append(lines, labelledRow("Approved", span))
	}
	if len(j.recentRuns) == 0 {
		lines = append(lines, labelledRow("Recent", cardSpan{"No run recorded", clistyle.RoleMuted, false}).optionalRow())
	}
	for i, run := range j.recentRuns {
		label, role := jobRunWords(run)
		key := ""
		if i == 0 {
			key = "Recent"
		}
		lines = append(lines, labelledRow(key, cardSpan{deckCell(s.shortTime(run.atMS), 12), clistyle.RoleMuted, false}, cardSpan{label, role, false}).optionalRow())
	}
	return title, lines
}

// checkCardRows is what a check found and used, and what keeps it from
// running. They come before the schedule: the result is why someone looks.
func checkCardRows(s *orchSnapshot, j *cronJobRow) []cardRow {
	var lines []cardRow
	switch {
	case j.needsApproval():
		lines = append(lines, labelledRow("Approved", cardSpan{"no  ·  tmt orch job approve " + j.displayID, clistyle.RoleWaiting, false}))
	case j.lateMS != nil && j.state == cronJobReady:
		lines = append(lines, labelledRow("Late", cardSpan{s.shortTime(*j.lateMS) + "  ·  not run yet", clistyle.RoleWaiting, false}))
	case j.state == cronJobPaused && j.pausedBy != nil && strings.HasPrefix(*j.pausedBy, "TMT:"):
		lines = append(lines, labelledRow("Paused", cardSpan{singleLine(*j.pausedBy), clistyle.RoleWaiting, false}))
	}
	last := j.lastCheck()
	if last != nil && last.summary != "" {
		lines = append(lines, labelledRow("Found", cardSpan{s.shortTime(j.recentRuns[0].atMS) + " · " + singleLine(last.summary), clistyle.RoleText, false}))
	}
	lines = append(lines, labelledRow("Evaluator", cardSpan{j.evaluator, clistyle.RoleText, false}))
	if last != nil && last.used != "" {
		lines = append(lines, labelledRow("Used", cardSpan{last.used, clistyle.RoleMuted, false}))
	}
	return lines
}

func jobRunWords(run cronLastRun) (string, clistyle.Role) {
	if run.check != nil {
		return checkWords(run.check)
	}
	if run.failed != "" {
		return "✕ " + singleLine(run.failed), clistyle.RoleBlocked
	}
	return jobAcceptance(run)
}

func jobAcceptance(run cronLastRun) (string, clistyle.Role) {
	role := clistyle.RoleMuted
	switch run.acceptance {
	case "queued":
		role = clistyle.RoleWorking
	case "recipient_unavailable", "route_restricted":
		role = clistyle.RoleBlocked
	case "held_for_person":
		role = clistyle.RoleWaiting
	}

	return singleLine(strings.ReplaceAll(run.acceptance, "_", " ")), role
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
	if runs, _ := Arr(Path(doc, "recentRuns")); row.approved != nil && len(runs) > 0 {
		text += checkReport(Path(runs[0], "check"))
	}
	a.orch.jobText = &activityJobText{title: singleLine(row.name()), text: sanitize(text)}
}

// checkReport is the newest result under a check's instruction. A script or an
// evaluator wrote its text, so every line is indented and never markup. A lone
// \r starts a line too, as in core.CheckMessage, which Ops may not import.
func checkReport(check any) string {
	result := Path(check, "result")
	if result == nil {
		return ""
	}
	outcome, _ := Str(Path(check, "outcome"))
	summary, _ := Str(Path(result, "summary"))
	lines := []string{outcome + ": " + summary}
	items, _ := Arr(Path(result, "items"))
	for _, item := range items {
		target, _ := Str(Path(item, "target"))
		reason, _ := Str(Path(item, "reason"))
		line := "- " + target + ": " + reason
		if action, _ := Str(Path(item, "suggestedAction")); action != "" {
			line += " | suggested: " + action
		}
		lines = append(lines, line)
	}
	if output, _ := Str(Path(result, "probeOutput")); output != "" {
		lines = append(lines, "", "Script output:", output)
	}
	text := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.Join(lines, "\n"))
	return "\n\n**Last check**\n\n    " + strings.ReplaceAll(text, "\n", "\n    ") + "\n"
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

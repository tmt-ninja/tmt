package ops

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/tuicomponents"
)

// The deck under the behaviour card (orchestration/surface.rs): the page
// names, the page's status, and one page.

func deckCell(text string, width int) string {
	return clistyle.Fit(sanitize(text), width, clistyle.AlignLeft, clistyle.TruncateEnd)
}

func (a *boardApp) deckText(buffer *tui.Buffer, area tui.Rect, value string, role clistyle.Role) {
	if !area.IsEmpty() {
		// A cut line ends with an ellipsis.
		tui.PaintLeft(buffer, area, tui.StyledLine(deckCell(value, int(area.Width)), a.role(role)))
	}
}

func deckLine(area tui.Rect, y uint16) tui.Rect {
	height := uint16(0)
	if y < area.Y+area.Height {
		height = 1
	}
	return tui.NewRect(area.X, y, area.Width, height)
}

func (a *boardApp) paintOrchDeck(buffer *tui.Buffer, area tui.Rect) {
	state := &a.orch
	state.enlarge = area.Width < 20 || area.Height < 2
	if area.IsEmpty() {
		return
	}
	snapshot := state.snapshot()
	// Every page is named in the heading; a highlight marks the shown one.
	pages := state.deckPages()
	var titles []string
	for _, page := range pages {
		titles = append(titles, page.title())
	}
	note := "[ ] switch"
	switch state.deck {
	case deckJobs:
		note = ""
		if snapshot != nil && snapshot.jobs.listed != nil {
			note = state.jobNote(snapshot.jobs.listed)
		}
	case deckOwner:
		note = a.ownerStatus()
	}
	paintSectionRule(buffer, deckLine(area, area.Y), strings.Join(titles, " · "), tui.StyledLine(note, a.role(clistyle.RoleMuted)), state.section == sectionDeck, a.look)
	// The shown page's name, where the rule kept it.
	x := area.X + 3
	for _, page := range pages {
		width := uint16(clistyle.DisplayWidth(page.title()))
		if page == state.deck {
			style := a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
			for column := x; column < min(x+width, area.X+area.Width); column++ {
				if cell := buffer.At(column, area.Y); cell != nil {
					cell.SetStyle(style)
				}
			}
			break
		}
		x += width + 3
	}
	body := tui.NewRect(area.X, area.Y+1, area.Width, satSub16(area.Height, 1))
	if body.IsEmpty() {
		return
	}
	if state.deck == deckOwner {
		a.paintOwnerPage(buffer, body)
		return
	}
	if snapshot == nil {
		message := "Loading rules…"
		switch {
		case state.failure != nil:
			message = *state.failure
		case state.unavailable:
			message = "Rules unavailable"
		}
		a.deckText(buffer, deckLine(body, body.Y), message, clistyle.RoleMuted)
		return
	}
	if state.deck == deckJobs {
		a.paintJobRows(buffer, snapshot, body)
	} else {
		a.paintRules(buffer, snapshot, body)
	}
}

type deckRow struct {
	label  string
	plan   int
	isPlan bool
	chosen bool
	role   clistyle.Role
}

// paintRules is one line per rule; ended one-off rules fold into a last
// "N ended ▸" row.
func (a *boardApp) paintRules(buffer *tui.Buffer, snapshot *orchSnapshot, area tui.Rect) {
	state := &a.orch
	at := snapshot.document.atMS
	focused := state.section == sectionDeck
	width := int(satSub16(area.Width, 2))
	var chosen *orchRuleRow
	if focused {
		chosen = state.selectedRuleRow()
	}
	var rows []deckRow
	for _, row := range state.ruleRows() {
		picked := chosen != nil && *chosen == row
		if row.isEnded {
			fold := "▸"
			if state.endedOpen {
				fold = "▾"
			}
			rows = append(rows, deckRow{label: fmt.Sprintf("%d ended %s", row.ended, fold), chosen: picked, role: clistyle.RoleMuted})
			continue
		}
		if row.plan >= len(snapshot.planRows) {
			continue
		}
		plan := snapshot.planRows[row.plan]
		active := false
		for _, slot := range snapshot.document.timeline {
			if slot.startMS <= at && at < slot.endMS {
				for _, id := range slot.planIDs {
					active = active || id == plan.id
				}
			}
		}
		// ● is only working (#7256): a rule applying now reads ✓.
		mark := "○"
		switch {
		case plan.ended(at):
			mark = "✓"
		case !plan.enabled:
			mark = "off"
		case active:
			mark = "✓"
		}
		role := clistyle.RoleText
		if plan.ended(at) {
			role = clistyle.RoleMuted
		}
		label := sanitize(fmt.Sprintf("%s %s   %s   %s   %s", mark, plan.name, plan.who, plan.when, plan.sets))
		rows = append(rows, deckRow{label: deckCell(label, width), plan: row.plan, isPlan: true, chosen: picked, role: role})
	}
	if len(rows) == 0 {
		a.deckEmpty(buffer, area, "No rules · n new rule")
		return
	}
	selected := -1
	for i, row := range rows {
		if row.chosen {
			selected = i
		}
	}
	room := int(area.Height)
	start, _, _, _ := deckWindow(len(rows), room, selected)
	for offset, row := range rows[start:min(start+room, len(rows))] {
		line := deckLine(area, area.Y+uint16(offset))
		tui.PaintLeft(buffer, tui.NewRect(line.X+1, line.Y, satSub16(line.Width, 1), line.Height), tui.StyledLine(row.label, a.look.selected(row.chosen, a.role(row.role))))
		control := orchControl{kind: controlEndedRow}
		if row.isPlan {
			control = orchControl{kind: controlPlan, index: row.plan}
		}
		state.addHit(line, control)
	}
}

func (a *boardApp) deckEmpty(buffer *tui.Buffer, area tui.Rect, message string) {
	if area.Height > 0 {
		paintEmptyState(buffer, tui.NewRect(area.X+1, area.Y, satSub16(area.Width, 2), 1), message, nil, a.look)
	}
}

// deckFailed is a failed read: the reason, its ✕ in the Blocked role, and
// the retry key under it.
func (a *boardApp) deckFailed(buffer *tui.Buffer, area tui.Rect, message string) {
	a.deckEmpty(buffer, area, message)
	if area.Height == 0 {
		return
	}
	if cell := buffer.At(area.X+1, area.Y); cell != nil {
		cell.SetStyle(a.role(clistyle.RoleBlocked))
	}
	key := a.effectiveKey(a.bindings(), func(action *Action) bool { return action.Verb == "refresh" }, "ctrl-r")
	if key != "" && area.Height > 2 {
		label := keyLabel(key)
		tui.PaintLeft(buffer, tui.NewRect(area.X+1, area.Y+2, satSub16(area.Width, 2), 1), keycapLabel(&label, "Retry", false, a.look))
	}
}

// holdReason is why a held job waits, by name.
func holdReason(snapshot *orchSnapshot, job cronJobRow) string {
	if job.hold == nil {
		return ""
	}
	switch job.hold.kind {
	case "plan":
		if job.hold.planID == nil {
			return "a rule"
		}
		return snapshot.document.planName(*job.hold.planID)
	case "focus":
		owner := "owner"
		if job.ownerName != nil {
			owner = *job.ownerName
		}
		return owner + " focus"
	case "member":
		return "member setting"
	}
	return "Base"
}

// jobStateWords is a job's state as its words and role.
func jobStateWords(snapshot *orchSnapshot, job cronJobRow) (string, clistyle.Role) {
	switch job.state {
	case cronJobReady:
		return "✓ ready", clistyle.RoleWorking
	case cronJobHeld:
		if why := holdReason(snapshot, job); why != "" {
			return "◆ held · " + why, clistyle.RoleWaiting
		}
		return "◆ held", clistyle.RoleWaiting
	case cronJobPaused:
		if job.pausedBy != nil {
			for _, member := range snapshot.document.members {
				if member.identityID == *job.pausedBy {
					return "⏸ paused by " + member.name, clistyle.RoleMuted
				}
			}
		}
		return "⏸ paused", clistyle.RoleMuted
	}
	return "○ no owner", clistyle.RoleMuted
}

func jobNext(snapshot *orchSnapshot, job cronJobRow) string {
	if next := job.nextMS(); next != nil {
		return snapshot.clockTime(*next)
	}
	return "—"
}

// jobNote is the Jobs page status in the deck heading: 5 ready · 11 paused.
func (s *orchState) jobNote(jobs *cronJobRows) string {
	count := func(state cronJobState) int {
		n := 0
		for _, job := range jobs.rows {
			if job.state == state {
				n++
			}
		}
		return n
	}
	var note []string
	for _, entry := range []struct {
		state cronJobState
		word  string
	}{{cronJobReady, "ready"}, {cronJobHeld, "held"}, {cronJobPaused, "paused"}, {cronJobNoOwner, "no owner"}} {
		if n := count(entry.state); n > 0 {
			note = append(note, fmt.Sprintf("%d %s", n, entry.word))
		}
	}
	if !s.followNow {
		note = append(note, "now")
	}
	return strings.Join(note, " · ")
}

func (a *boardApp) paintJobRows(buffer *tui.Buffer, snapshot *orchSnapshot, area tui.Rect) {
	state := &a.orch
	switch {
	case snapshot.jobs.unavailable:
		return
	case snapshot.jobs.failed != "":
		a.deckFailed(buffer, area, "✕ Could not read jobs · "+snapshot.jobs.failed)
		return
	case snapshot.jobs.listed == nil:
		return
	}
	jobs := snapshot.jobs.listed.rows
	if len(jobs) == 0 {
		a.deckEmpty(buffer, area, "No jobs · tmt ops sq cron add …")
		return
	}
	// Columns sized to their widest value; the title yields first.
	var states []string
	var roles []clistyle.Role
	var nexts []string
	for _, job := range jobs {
		words, role := jobStateWords(snapshot, job)
		states, roles, nexts = append(states, words), append(roles, role), append(nexts, jobNext(snapshot, job))
	}
	widest := func(header string, values []string) int {
		width := clistyle.DisplayWidth(header)
		for _, value := range values {
			width = max(width, clistyle.DisplayWidth(value))
		}
		return width
	}
	var ids, owners, schedules, titles []string
	for _, job := range jobs {
		owner := "—"
		if job.ownerName != nil {
			owner = *job.ownerName
		}
		ids, owners, schedules, titles = append(ids, job.displayID), append(owners, owner), append(schedules, job.schedule), append(titles, job.name())
	}
	idW, ownerW, scheduleW, nextW := widest("ID", ids), widest("OWNER", owners), widest("SCHEDULE", schedules), widest("NEXT", nexts)
	titleFull, stateFull := widest("TITLE", titles), widest("STATE", states)
	// A leading space, one between columns and one gutter.
	fixed := 1 + idW + 1 + ownerW + 1 + scheduleW + 1 + nextW + 1
	roomW := max(int(area.Width)-(fixed+2), 0)
	titleW := min(max(max(roomW-stateFull, 0), min(5, titleFull)), titleFull)
	stateW := max(roomW-titleW, 0)
	columns := func(id, owner, title, schedule, next string) string {
		return " " + deckCell(id, idW) + " " + deckCell(owner, ownerW) + " " + deckCell(title, titleW) + " " + deckCell(schedule, scheduleW) + " " + deckCell(next, nextW) + " "
	}
	stateX := uint16(fixed + titleW + 1)
	a.deckText(buffer, deckLine(area, area.Y), columns("ID", "OWNER", "TITLE", "SCHEDULE", "NEXT")+"STATE", clistyle.RoleMuted)
	room := int(satSub16(area.Height, 1))
	selected := 0
	for i, job := range jobs {
		if state.job != nil && job.jobID == *state.job {
			selected = i
			break
		}
	}
	focused := state.section == sectionDeck
	focus := -1
	if focused {
		focus = selected
	}
	start, shown, above, below := deckWindow(len(jobs), room, focus)
	y := area.Y + 1
	hint := func(y uint16, hidden int, direction tuicomponents.MoreDirection) {
		a.deckText(buffer, tui.NewRect(area.X+1, y, satSub16(area.Width, 2), 1), tuicomponents.MoreHint{}.Label(uint64(hidden), direction, false), clistyle.RoleMuted)
	}
	if above > 0 {
		hint(y, above, tuicomponents.MoreDirectionUp)
		y++
	}
	for index := start; index < min(start+shown, len(jobs)); index++ {
		chosen := focused && index == selected
		row := tui.NewRect(area.X, y, area.Width, 1)
		tui.PaintLeft(buffer, row, tui.LineFromSpans(
			tui.StyledSpan(columns(ids[index], owners[index], titles[index], schedules[index], nexts[index]), a.look.selected(chosen, a.role(clistyle.RoleText))),
			tui.StyledSpan(deckCell(states[index], stateW), a.look.selected(chosen, a.role(roles[index])))))
		if chosen {
			a.ink = append(a.ink, tui.NewRect(row.X+stateX, row.Y, uint16(stateW), 1))
		}
		state.addHit(row, orchControl{kind: controlJob, index: index})
		y++
	}
	if below > 0 {
		hint(y, below, tuicomponents.MoreDirectionDown)
	}
}

// deckWindow is which rows of len fit in room with selected (-1: none)
// shown: first, shown, hidden above, hidden below. A count of hidden rows
// takes a row of its own.
func deckWindow(length, room, selected int) (int, int, int, int) {
	if length <= room {
		return 0, length, 0, 0
	}
	if room < 2 {
		// No room for a count: the selected row alone.
		return min(max(selected, 0), length-1), room, 0, 0
	}
	selected = max(selected, 0)
	rows := room - 1
	if selected < rows {
		return 0, rows, 0, length - rows
	}
	rows = max(room-2, 1)
	start := selected + 1 - min(rows, selected+1)
	if start+rows >= length {
		rows = max(room-1, 1)
		start = length - rows
		return start, rows, start, 0
	}
	return start, rows, start, length - start - rows
}

// ownerStatus is the Owner page status (digest_owner.rs status); the
// Owner page joins in its own commit.
func (a *boardApp) ownerStatus() string { return "" }

func (a *boardApp) paintOwnerPage(buffer *tui.Buffer, area tui.Rect) {}

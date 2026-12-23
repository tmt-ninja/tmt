package ops

import (
	"fmt"
	"slices"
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
	title, note, approvalOff := "Schedule", "", false
	switch state.deck {
	case deckRules:
		if snapshot != nil {
			note = fmt.Sprintf("%d rules · %s", len(snapshot.planRows), snapshot.document.timeZone)
		}
	case deckJobs:
		title = "Jobs"
		if snapshot != nil && snapshot.jobs.listed != nil {
			note, approvalOff = a.jobNote(snapshot.jobs.listed), snapshot.jobs.listed.approvalOff
		}
	case deckOwner:
		title, note = "Digest owner", a.ownerStatus()
	}
	heading := tui.RawLine(note)
	if approvalOff {
		heading = a.approvalOffNote(title, note, int(area.Width))
	}
	paintSectionRule(buffer, deckLine(area, area.Y), title, heading, state.section == sectionDeck, a.look)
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

// One slot per rule. Tall decks have room for a local-day strip and
// effects. Keep the complete slot clickable, even the timeline.
func (a *boardApp) paintRules(buffer *tui.Buffer, snapshot *orchSnapshot, area tui.Rect) {
	s := &a.orch
	rows := s.ruleRows()
	if len(rows) == 0 {
		note := "No rules"
		if a.liveRules() {
			note += " · n new rule"
		}
		a.deckEmpty(buffer, area, note)
		for i, line := range []string{
			"A rule changes how a group gets messages, for a time you set.",
			"WHO    everyone, a squad, or single agents",
			"WHEN   always, daily hours, weekdays, or once",
			"DOES   send at once · gather into batches · urgent only · limit talks",
			"Without a rule everyone keeps their own setting (SET BY: Base).",
		} {
			if area.Height > uint16(i)+3 {
				a.deckText(buffer, deckLine(area, area.Y+uint16(i)+2), " "+line, clistyle.RoleMuted)
			}
		}
		return
	}
	stride := 1
	if area.Height >= 6 && area.Width >= 42 {
		stride = 2
	}
	if area.Height >= 9 && area.Width >= 48 {
		stride = 3
	}
	if area.Height >= 16 && area.Width >= 48 {
		stride = 4
	}
	if area.Width >= 48 && int(area.Height) >= 6*min(len(rows), 3) && area.Height >= 6 {
		stride = 6
	}
	room := int(area.Height) / stride
	selected := -1
	if s.section == sectionDeck {
		if sel := s.selectedRuleRow(); sel != nil {
			selected = slices.Index(rows, *sel)
		}
	}
	start, _, _, _ := deckWindow(len(rows), room, selected)
	at := snapshot.document.atMS
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	for offset, row := range rows[start:min(len(rows), start+room)] {
		rect := tui.NewRect(area.X, area.Y+uint16(offset*stride), area.Width, uint16(map[bool]int{true: 5, false: min(stride, 3)}[stride == 6]))
		chosen := selected == start+offset
		if row.isEnded {
			word := "Show"
			if s.endedOpen {
				word = "Hide"
			}
			tui.PaintLeft(buffer, deckLine(rect, rect.Y), tui.StyledLine(fmt.Sprintf("  %s %d ended", word, row.ended), a.look.selected(chosen, a.role(clistyle.RoleMuted))))
			s.addHit(deckLine(rect, rect.Y), orchControl{kind: controlEndedRow})
			continue
		}
		plan := snapshot.planRows[row.plan]
		tag, ink := "Ready", clistyle.RoleAccent
		switch {
		case plan.ended(at):
			tag, ink = "Ended", clistyle.RoleDim
		case !plan.enabled:
			tag, ink = "Off", clistyle.RoleDim
		case slices.ContainsFunc(snapshot.document.timeline, func(t orchInterval) bool {
			return t.startMS <= at && at < t.endMS && slices.Contains(t.planIDs, plan.id)
		}):
			tag, ink = "Active", clistyle.RoleWorking
		}
		text := a.role(clistyle.RoleText)
		muted := a.role(clistyle.RoleMuted)
		if !plan.enabled || plan.ended(at) {
			text = muted
		}
		line := func(i uint16, spans ...tui.Span) {
			tui.PaintLeft(buffer, tui.NewRect(rect.X+2, rect.Y+i, satSub16(rect.Width, 3), 1), tui.LineFromSpans(ellipsizedSpans(spans, int(satSub16(rect.Width, 3)))...))
		}
		title := []tui.Span{tui.StyledSpan(fmt.Sprintf("%-7s", tag), a.role(ink).WithModifier(tui.ModifierBold)), tui.StyledSpan(singleLine(plan.name), text.WithModifier(tui.ModifierBold)), tui.StyledSpan("   "+singleLine(plan.when), muted)}
		if stride == 1 {
			title = append(title, tui.StyledSpan("   "+singleLine(plan.who)+" · "+singleLine(plan.sets), text))
		}
		if stride == 6 {
			tui.PaintLeft(buffer, tui.NewRect(rect.X+2, rect.Y, satSub16(rect.Width, 3), 1), tui.LineFromSpans(roleChip(strings.ToUpper(tag), ink, a.look),
				tui.StyledSpan("  "+fitCaption(singleLine(plan.name), int(satSub16(rect.Width, 16))), text.WithModifier(tui.ModifierBold))))
			label := muted.WithModifier(tui.ModifierBold)
			line(1, tui.StyledSpan("WHO   ", label), tui.StyledSpan(singleLine(plan.who), a.role(clistyle.RoleAccent)))
			line(2, tui.StyledSpan("WHEN  ", label), tui.StyledSpan(singleLine(plan.when), text))
			settings := strings.Split(singleLine(plan.sets), " · ")
			does := ruleMeaning(settings[0])
			if len(settings) > 1 {
				does += "  +" + orchPlural(len(settings)-1, "more setting")
			}
			line(3, tui.StyledSpan("DOES  ", label), tui.StyledSpan(does, text))
			width := int(satSub16(rect.Width, 9))
			var bar []tui.Span
			bar = append(bar, tui.StyledSpan("TODAY ", label))
			for _, seg := range dayStrip(snapshot, []string{plan.id}, width, glyph) {
				bar = append(bar, tui.StyledSpan(seg.text, a.role(seg.role)))
			}
			line(4, bar...)
		} else {
			line(0, title...)
		}
		if stride == 6 {
			// The card above says it all.
		} else if stride >= 2 {
			line(1, tui.StyledSpan(singleLine(plan.who)+"  ", a.role(clistyle.RoleAccent)), tui.StyledSpan(ruleMeanings(singleLine(plan.sets)), text))
		}
		if stride >= 3 && stride != 6 {
			var bar []tui.Span
			for _, seg := range dayStrip(snapshot, []string{plan.id}, int(rect.Width), glyph) {
				bar = append(bar, tui.StyledSpan(seg.text, a.role(seg.role)))
			}
			line(2, bar...)
		}
		if chosen || a.pointerCue == rect {
			wash := a.look.wash(clistyle.RoleAccent, 13)
			for y := rect.Y; y < rect.Bottom(); y++ {
				a.look.tintRow(buffer, deckLine(rect, y), wash)
				buffer.SetString(rect.X, y, glyph.pick("▌", "|"), a.role(clistyle.RoleAccent))
			}
			if !wash.HasBg {
				buffer.SetStyle(deckLine(rect, rect.Y), a.look.selection())
			}
		}
		s.addHit(rect, orchControl{kind: controlPlan, index: row.plan})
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
		if job.needsApproval() {
			return "○ needs approval", clistyle.RoleWaiting
		}
		if job.lateMS != nil {
			return "○ late", clistyle.RoleWaiting
		}
		if job.failure != nil {
			return "✕ failed", clistyle.RoleBlocked
		}
		if job.approvalOff && !*job.approved {
			return "✓ unapproved", clistyle.RoleWorking
		}
		return "✓ ready", clistyle.RoleWorking
	case cronJobHeld:
		if job.failure != nil && job.failure.retried {
			return "✕ failed", clistyle.RoleBlocked
		}
		if why := holdReason(snapshot, job); why != "" {
			return "◆ held · " + why, clistyle.RoleWaiting
		}
		return "◆ held", clistyle.RoleWaiting
	case cronJobPaused:
		if job.pausedBy != nil {
			if job.approved != nil && strings.HasPrefix(*job.pausedBy, "TMT:") {
				return "⏸ paused by TMT", clistyle.RoleWaiting
			}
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

// jobWords are jobStateWords, but no job is ready while no clock runs.
func (a *boardApp) jobWords(snapshot *orchSnapshot, job cronJobRow) (string, clistyle.Role) {
	words, role := jobStateWords(snapshot, job)
	if a.cron.idle() && job.state == cronJobReady && role == clistyle.RoleWorking {
		return "○ waiting", clistyle.RoleWaiting
	}
	return words, role
}

// checkWords is a check result as its words and role.
func checkWords(check *cronCheckRun) (string, clistyle.Role) {
	if check == nil {
		return "—", clistyle.RoleMuted
	}
	switch check.outcome {
	case "ok":
		return "✓ ok", clistyle.RoleWorking
	case "alert":
		return "! alert", clistyle.RoleWaiting
	case "error":
		if check.code == "daily_cap" {
			return "✕ daily cap reached", clistyle.RoleBlocked
		}
		if check.code == "" {
			return "✕ error", clistyle.RoleBlocked
		}
		return "✕ " + singleLine(strings.ReplaceAll(check.code, "_", " ")), clistyle.RoleBlocked
	}
	return singleLine(check.outcome), clistyle.RoleMuted
}

func jobNext(snapshot *orchSnapshot, job cronJobRow) string {
	if job.failure != nil && job.failure.retried {
		return "in 1 min"
	}
	if next := job.nextMS(); next != nil {
		return snapshot.clockTime(*next)
	}
	return "—"
}

// approvalOffNote puts the setting before the counts. A heading drops a note that
// does not fit, so the last counts go first: the setting must stay visible.
func (a *boardApp) approvalOffNote(title, counts string, width int) tui.Line {
	const off = "approval off"
	for counts != "" && sectionNeeded(title, clistyle.DisplayWidth(off+" · "+counts)) > width {
		counts = counts[:max(strings.LastIndex(counts, " · "), 0)]
	}
	spans := []tui.Span{tui.StyledSpan(off, a.look.role(clistyle.RoleWaiting))}
	if counts != "" {
		spans = append(spans, tui.RawSpan(" · "+counts))
	}
	return tui.LineFromSpans(spans...)
}

// jobNote is the Jobs page status in the deck heading: 5 ready · 11 paused.
func (a *boardApp) jobNote(jobs *cronJobRows) string {
	ready := "ready"
	if a.cron.idle() {
		ready = "waiting"
	}
	var note []string
	for _, entry := range []struct {
		state cronJobState
		word  string
	}{{cronJobReady, ready}, {cronJobHeld, "held"}, {cronJobPaused, "paused"}, {cronJobNoOwner, "no owner"}} {
		if n := jobs.count(entry.state); n > 0 {
			note = append(note, fmt.Sprintf("%d %s", n, entry.word))
		}
	}
	if !a.orch.followNow {
		note = append(note, "now")
	}
	return strings.Join(note, " · ")
}

func (a *boardApp) paintJobRows(buffer *tui.Buffer, snapshot *orchSnapshot, area tui.Rect) {
	state := &a.orch
	switch {
	case snapshot.jobs.unavailable:
		a.deckText(buffer, deckLine(area, area.Y), "Jobs unavailable · update tmt to list them", clistyle.RoleMuted)
		return
	case snapshot.jobs.failed != "":
		a.deckFailed(buffer, area, "✕ Could not read jobs · "+snapshot.jobs.failed)
		return
	case snapshot.jobs.listed == nil:
		return
	}
	jobs := snapshot.jobs.listed.rows
	if len(jobs) == 0 {
		a.deckEmpty(buffer, area, "No jobs · n new job")
		return
	}
	// Columns sized to their widest value; the title yields first.
	var states []string
	var roles []clistyle.Role
	var nexts []string
	for _, job := range jobs {
		words, role := a.jobWords(snapshot, job)
		next := jobNext(snapshot, job)
		if a.cron.idle() && job.state == cronJobReady {
			next = "no clock"
		}
		states, roles, nexts = append(states, words), append(roles, role), append(nexts, next)
	}
	widest := func(header string, values []string) int {
		width := clistyle.DisplayWidth(header)
		for _, value := range values {
			width = max(width, clistyle.DisplayWidth(value))
		}
		return width
	}
	// A board without check jobs keeps its columns.
	var checks []string
	var checkRoles []clistyle.Role
	if slices.ContainsFunc(jobs, func(job cronJobRow) bool { return job.approved != nil }) {
		for _, job := range jobs {
			words, role := "—", clistyle.RoleMuted
			if job.approved != nil {
				words, role = checkWords(job.lastCheck())
			}
			checks, checkRoles = append(checks, words), append(checkRoles, role)
		}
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
	checkW, dropSchedule := 0, false
	if checks != nil {
		checkW = widest("LAST CHECK", checks)
		roomW = max(int(area.Width)-(fixed+2)-checkW-1, 0)
		// A readable title is worth more than the schedule, which the detail has.
		if dropSchedule = roomW-stateFull < min(24, titleFull); dropSchedule {
			roomW = max(int(area.Width)-(fixed-scheduleW-1+2)-checkW-1, 0)
		}
	}
	titleW := min(max(max(roomW-stateFull, 0), min(5, titleFull)), titleFull)
	stateW := max(roomW-titleW, 0)
	if checks != nil {
		stateW = min(stateW, stateFull)
	}
	columns := func(id, owner, title, schedule, next string) string {
		row := " " + deckCell(id, idW) + " " + deckCell(owner, ownerW) + " " + deckCell(title, titleW) + " "
		if !dropSchedule {
			row += deckCell(schedule, scheduleW) + " "
		}
		return row + deckCell(next, nextW) + " "
	}
	// Keep the owner, next slot and status visible even with a long
	// schedule or a narrow split. The detail pane carries the full schedule.
	compact := stateW < 10 || titleW < min(9, titleFull)
	if compact {
		if checks != nil {
			// One column is left: a job that runs shows what it found last.
			checkW = 0
			for i, job := range jobs {
				if job.state == cronJobReady && job.approved != nil && !job.needsApproval() && job.lateMS == nil && job.lastCheck() != nil {
					states[i], roles[i] = checks[i], checkRoles[i]
					if job.lastCheck().code == "daily_cap" {
						states[i] = "✕ daily cap"
					}
				}
			}
		}
		stateW = min(12, int(area.Width)/4)
		idW = min(idW, 6)
		ownerW = min(ownerW, int(area.Width)/4)
		nextW = min(nextW, 9)
		if area.Width < 46 {
			nextW = 0
		}
		titleW = max(0, int(area.Width)-idW-ownerW-stateW-nextW-5)
		columns = func(id, owner, title, schedule, next string) string {
			return " " + deckCell(id, idW) + " " + deckCell(owner, ownerW) + " " + deckCell(title, titleW) + " " + deckCell(next, nextW) + " "
		}
	}
	header := columns("ID", "OWNER", "TITLE", "SCHEDULE", "NEXT")
	stateX := uint16(clistyle.DisplayWidth(header))
	if checkW > 0 {
		header += deckCell("STATE", stateW) + " LAST CHECK"
	} else {
		header += "STATE"
	}
	a.deckText(buffer, deckLine(area, area.Y), header, clistyle.RoleMuted)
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
		spans := []tui.Span{
			tui.StyledSpan(columns(ids[index], owners[index], titles[index], schedules[index], nexts[index]), a.look.selected(chosen, a.role(clistyle.RoleText))),
			tui.StyledSpan(deckCell(states[index], stateW), a.look.selected(chosen, a.role(roles[index])))}
		inkW := stateW
		if checkW > 0 {
			spans = append(spans, tui.StyledSpan(" "+deckCell(checks[index], checkW), a.look.selected(chosen, a.role(checkRoles[index]))))
			inkW += 1 + checkW
		}
		tui.PaintLeft(buffer, row, tui.LineFromSpans(spans...))
		if chosen {
			a.ink = append(a.ink, tui.NewRect(row.X+stateX, row.Y, uint16(inkW), 1).Intersect(row))
		} else if row == a.pointerCue {
			a.look.tintRow(buffer, row, a.look.wash(clistyle.RoleAccent, 12))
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

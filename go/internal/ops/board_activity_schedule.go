package ops

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A deck is a master list and a detail pane. A narrow window stacks them
// in the same order. Secondary panels yield to selection on short screens.
func (a *boardApp) splitSchedule(l *activityLayout) {
	s := a.orch.snapshot()
	if s == nil {
		return
	}
	two := !l.divider.IsEmpty()
	if a.orch.deck == deckRules && l.deck.Width >= 42 && a.liveRules() && a.digestPanels().Shown(DigestList) {
		h := uint16(5)
		if l.deck.Width >= 82 {
			h = 6
		}
		floor := max(3, 1+4*len(a.orch.ruleRows()))
		if int(l.deck.Height) >= floor+int(h) {
			l.patterns = tui.NewRect(l.deck.X, l.deck.Bottom()-h, l.deck.Width, h)
			l.deck.Height -= h
		}
	}
	if !two {
		return
	}
	if a.orch.deck == deckRules {
		if n := max(4, 1+4*len(a.orch.ruleRows())); int(l.deck.Height) >= n+6 {
			l.timeline = l.deck
			l.deck = takeTop(&l.timeline, uint16(n))
		}
	}
	detail := uint16(9)
	if a.orch.deck == deckJobs {
		detail = 12
		if j := a.orch.selectedJob(); j != nil {
			detail = uint16(7 + max(1, len(j.recentRuns)))
			if j.approved != nil {
				detail += 5 // evaluator, approval, late, what it found and what it used
			}
		}
		if s.jobs.listed != nil {
			n := max(5, len(s.jobs.listed.rows)+3)
			if int(l.deck.Height) >= n+6 {
				l.timeline = l.deck
				l.deck = takeTop(&l.timeline, uint16(n))
			}
		}
	}
	if a.orch.deck == deckOwner {
		detail = 9
	}
	if l.context.Height >= detail+5 {
		l.related = l.context
		l.context = takeTop(&l.related, detail)
	}
}

func (a *boardApp) paintScheduleDetail(b *tui.Buffer, r tui.Rect) {
	s := a.orch.snapshot()
	if r.IsEmpty() || s == nil {
		return
	}
	switch a.orch.deck {
	case deckRules:
		if plan := a.orch.selectedPlan(); plan != nil {
			a.paintRuleReach(b, r, s, plan)
		} else {
			a.paintSenderList(b, r)
		}
	case deckJobs:
		a.paintJobAgenda(b, r, s)
	case deckOwner:
		a.paintDecisionLog(b, r, s)
	}
}

type ruleMatch struct {
	m      *orchMember
	fields string
}

// A rule can match a person but lose individual fields to another rule.
// Use Core's field sources instead of guessing from target patterns.
func (a *boardApp) ruleReach(s *orchSnapshot, p *orchPlanRow) []ruleMatch {
	var list []ruleMatch
	for i := range s.document.members {
		m := &s.document.members[i]
		if !slices.Contains(m.activePlans, p.id) {
			continue
		}
		var fields []string
		names := [...]string{"state", "receive", "send", "routines", "limit"}
		for j, src := range m.effective.sources() {
			if src.planID != nil && *src.planID == p.id && !(a.digestOff() && j == 1) {
				fields = append(fields, names[j])
			}
		}
		list = append(list, ruleMatch{m, strings.Join(fields, " · ")})
	}
	return list
}

func (a *boardApp) paintRuleReach(b *tui.Buffer, r tui.Rect, s *orchSnapshot, p *orchPlanRow) {
	list := a.ruleReach(s, p)
	note := fmt.Sprintf("%d active", len(list))
	paintSectionRule(b, takeTop(&r, 1), "Rule reach", tui.RawLine(note), false, a.look)
	if len(list) == 0 {
		a.deckText(b, takeTop(&r, 1), "  No active matches at this time.", clistyle.RoleMuted)
		if p.enabled {
			a.deckText(b, takeTop(&r, 1), "  Choose an hour to inspect another shift.", clistyle.RoleAccent)
		}
		a.paintRulePeriods(b, r, s, p)
		return
	}
	w := int(r.Width)
	nameW, recvW := min(24, w/4), min(20, w/4)
	line := func(label, recv, detail string, ink, detailInk clistyle.Role, member *orchMember) {
		row := takeTop(&r, 1)
		if row.IsEmpty() {
			return
		}
		text := clistyle.RoleText
		if member == nil {
			text = clistyle.RoleMuted
		}
		tui.PaintLeft(b, row, tui.LineFromSpans(tui.StyledSpan("  "+deckCell(label, nameW), a.role(text)), tui.StyledSpan(deckCell(recv, recvW), a.role(ink)), tui.StyledSpan(deckCell(detail, w-nameW-recvW-2), a.role(detailInk))))
		if member != nil && a.digestPanels().Shown(DigestList) && slices.Contains(a.activityData.projection.ids, member.identityID) {
			if a.pointerCue == row {
				a.look.tintRow(b, row, a.look.selection())
			}
			a.orch.addHit(row, orchControl{kind: controlRecipient, command: member.identityID})
		}
	}
	line("RECIPIENT", "RECEIVES", "SET BY THIS RULE", clistyle.RoleMuted, clistyle.RoleMuted, nil)
	for i, m := range list {
		if r.Height == 0 {
			break
		}
		if r.Height == 1 && len(list)-i > 1 {
			a.deckText(b, takeTop(&r, 1), fmt.Sprintf("  +%d more   ·   Inspect", len(list)-i), clistyle.RoleMuted)
			break
		}
		mode, _, ink := orchReceivingOf(m.m, a.digestOff())
		role := clistyle.RoleAccent
		if m.fields == "" {
			m.fields = "No fields in effect"
			role = clistyle.RoleMuted
		}
		line(singleLine(m.m.name), mode, m.fields, ink, role, m.m)
	}
	a.paintRulePeriods(b, r, s, p)
}

// Core splits a day at each schedule boundary. An overlap does not
// imply a conflict or a common recipient. Rule reach explains those.
func rulePeriods(s *orchSnapshot, p *orchPlanRow) []orchInterval {
	var rows []orchInterval
	for _, slot := range s.document.timeline {
		if slices.Contains(slot.planIDs, p.id) {
			rows = append(rows, slot)
		}
	}
	return rows
}

func periodLabels(s *orchSnapshot, p *orchPlanRow, slot orchInterval) (string, string) {
	start := time.UnixMilli(int64(slot.startMS)).In(s.zone)
	end := time.UnixMilli(int64(slot.endMS)).In(s.zone)
	format := "15:04"
	if start.YearDay() != end.YearDay() || start.Year() != end.Year() {
		format = "Mon 02 15:04"
	}
	span := start.Format("Mon 02 15:04") + " – " + end.Format(format)
	var names []string
	for _, id := range slot.planIDs {
		if id != p.id {
			names = append(names, singleLine(s.document.planName(id)))
		}
	}
	if len(names) == 0 {
		return span, "Only this rule"
	}
	return span, strings.Join(names, " · ")
}

func (a *boardApp) showRulePeriods() {
	s, p := a.orch.snapshot(), a.orch.selectedPlan()
	if p == nil || !a.orch.onPage(deckRules) || a.orch.failure != nil || a.orch.unavailable {
		a.say("Select a current rule first.")
		return
	}
	m := &boardMenu{choiceHint: "1–3 range · ↑↓ period · Enter preview · Esc back", title: "Schedule  /  " + singleLine(p.name)}
	for i, days := range []uint8{1, 7, 30} {
		mark := "  "
		if a.orch.query.days == days {
			mark = "* "
		}
		m.entries = append(m.entries, boardMenuEntry{key: fmt.Sprint(i + 1), label: fmt.Sprintf("%sShow %dd of rules", mark, days), kind: choiceAction, discover: func(app *boardApp) {
			app.orch.rangeDays(days)
		}})
	}
	for _, slot := range rulePeriods(s, p) {
		span, names := periodLabels(s, p, slot)
		m.entries = append(m.entries, boardMenuEntry{label: "  " + span + "   " + names, kind: choiceAction, discover: func(app *boardApp) {
			now, rule := app.orch.snapshot(), app.orch.selectedPlan()
			if now != nil && rule != nil && rule.id == p.id && app.orch.onPage(deckRules) && app.orch.failure == nil && !app.orch.unavailable && slices.ContainsFunc(now.document.timeline, func(v orchInterval) bool {
				return v.startMS == slot.startMS && v.endMS == slot.endMS && slices.Equal(v.planIDs, slot.planIDs)
			}) {
				app.orch.previewTime(slot.startMS)
				return
			}
			app.say("Schedule changed. Choose the time again.")
		}})
	}
	a.menu = m
}

func (a *boardApp) paintRulePeriods(b *tui.Buffer, r tui.Rect, s *orchSnapshot, p *orchPlanRow) {
	if r.Height < 5 || r.Width < 44 || !p.enabled || a.orch.failure != nil || a.orch.unavailable {
		return
	}
	takeTop(&r, 1)
	head := takeTop(&r, 1)
	windows := tui.NewRect(head.Right()-15, head.Y, 15, 1)
	head.Width -= 16
	paintSectionRule(b, head, "Scheduled together", tui.RawLine(""), false, a.look)
	a.dispatchChip(b, &windows, "1d", "OrchestrationDay", a.orch.query.days == 1)
	a.dispatchChip(b, &windows, "7d", "OrchestrationWeek", a.orch.query.days == 7)
	a.dispatchChip(b, &windows, "30d", "OrchestrationMonth", a.orch.query.days == 30)
	list := rulePeriods(s, p)
	if len(list) == 0 {
		a.deckText(b, takeTop(&r, 1), "  No scheduled periods in this range.", clistyle.RoleMuted)
		return
	}
	const times = 30
	a.deckText(b, takeTop(&r, 1), "  "+deckCell("PERIOD IN REPORT", times)+"OTHER RULES", clistyle.RoleMuted)
	at := s.document.atMS
	pivot := slices.IndexFunc(list, func(v orchInterval) bool { return v.endMS > at })
	if pivot < 0 {
		pivot = len(list) - 1
	}
	height := int(r.Height) - 1
	first := max(0, min(pivot-height/2, len(list)-height))
	for _, slot := range list[first:min(first+height, len(list))] {
		row := takeTop(&r, 1)
		span, names := periodLabels(s, p, slot)
		active := slot.startMS <= at && at < slot.endMS
		text, prefix := clistyle.RoleText, "  "
		if active {
			text, prefix = clistyle.RoleWorking, (cardGlyph{ascii: a.asciiGlyphs}).pick("› ", "> ")
		}
		role := clistyle.RoleAccent
		if len(slot.planIDs) == 1 {
			role = clistyle.RoleMuted
		}
		tui.PaintLeft(b, row, tui.LineFromSpans(tui.StyledSpan(prefix+deckCell(span, times), a.role(text)), tui.StyledSpan(deckCell(names, int(row.Width)-times-2), a.role(role))))
		if row == a.pointerCue {
			a.look.tintRow(b, row, a.look.selection())
		}
		a.orch.addHit(row, orchControl{kind: controlPreviewTime, instant: slot.startMS})
	}
	hint := "  Click a period to preview"
	if a.bindings()["V"] == nil {
		hint += fmt.Sprintf("   ·   V all %d", len(list))
	}
	a.deckText(b, takeTop(&r, 1), hint, clistyle.RoleMuted)
}

// The public job list has up to five recent attempts per job. A queued
// attempt is not proof that the recipient received or read the message.
func (a *boardApp) paintJobHistory(b *tui.Buffer, r tui.Rect) {
	s := a.orch.snapshot()
	if r.IsEmpty() || s == nil || s.jobs.listed == nil || s.jobs.unavailable || s.jobs.failed != "" || a.orch.failure != nil || a.orch.unavailable {
		return
	}
	type item struct {
		run   cronLastRun
		index int
	}
	var items []item
	for i, j := range s.jobs.listed.rows {
		for _, run := range j.recentRuns {
			items = append(items, item{run, i})
		}
	}
	slices.SortStableFunc(items, func(x, y item) int { return cmp.Compare(y.run.atMS, x.run.atMS) })
	note := fmt.Sprintf("last %d per job", cronRecentRuns)
	if s.jobs.listed.more {
		note += " · partial"
	}
	paintSectionRule(b, takeTop(&r, 1), "Recent attempts", tui.RawLine(note), false, a.look)
	if len(items) == 0 {
		a.deckText(b, takeTop(&r, 1), "  No runs recorded for these jobs.", clistyle.RoleMuted)
		a.paintJobFailureNote(b, r)
		return
	}
	const before = 17
	const outcome = 24
	for i, it := range items {
		if r.Height == 0 {
			return
		}
		if r.Height == 1 && len(items)-i > 1 {
			a.deckText(b, takeTop(&r, 1), fmt.Sprintf("  +%d more   ·   Select a job for its history", len(items)-i), clistyle.RoleMuted)
			return
		}
		j := s.jobs.listed.rows[it.index]
		label, role := jobRunWords(it.run)
		a.paintJobLink(b, takeTop(&r, 1), it.index, j.jobID, tui.StyledSpan(deckCell(s.shortTime(it.run.atMS), before-2), a.role(clistyle.RoleMuted)), tui.StyledSpan(deckCell(label, outcome), a.role(role)), tui.StyledSpan(deckCell(j.displayID+"  "+singleLine(j.name()), int(r.Width)-before-outcome), a.role(clistyle.RoleText)))
	}
	a.paintJobFailureNote(b, r)
}

// paintJobFailureNote says what the history leaves out. Core records a run
// when it accepts the message; a failed start is only in the clock's report.
// A check records its failures, so a list of checks alone needs no note.
func (a *boardApp) paintJobFailureNote(b *tui.Buffer, r tui.Rect) {
	if !slices.ContainsFunc(a.orch.snapshot().jobs.listed.rows, func(j cronJobRow) bool { return j.approved == nil }) {
		return
	}
	for _, line := range []string{"  Failed starts are not recorded here.", "  Look in the output of the clock that ran."} {
		a.deckText(b, takeTop(&r, 1), line, clistyle.RoleMuted)
	}
}

func (a *boardApp) paintJobLink(b *tui.Buffer, row tui.Rect, index int, id string, spans ...tui.Span) {
	mark := "  "
	if a.orch.job != nil && id == *a.orch.job {
		mark = (cardGlyph{ascii: a.asciiGlyphs}).pick("› ", "> ")
	}
	tui.PaintLeft(b, row, tui.LineFromSpans(append([]tui.Span{tui.StyledSpan(mark, a.role(clistyle.RoleAccent))}, spans...)...))
	if row == a.pointerCue {
		a.look.tintRow(b, row, a.look.selection())
	}
	a.orch.addHit(row, orchControl{kind: controlJob, index: index, command: id})
}

func (a *boardApp) paintJobAgenda(b *tui.Buffer, r tui.Rect, s *orchSnapshot) {
	if s.jobs.listed == nil || s.jobs.failed != "" || s.jobs.unavailable {
		return
	}
	type entry struct {
		at    uint64
		index int
	}
	var queue []entry
	for i, j := range s.jobs.listed.rows {
		if next := j.nextMS(); next != nil && (j.state == cronJobReady || j.state == cronJobHeld) {
			queue = append(queue, entry{*next, i})
		}
	}
	slices.SortStableFunc(queue, func(x, y entry) int {
		if x.at < y.at {
			return -1
		}
		if x.at > y.at {
			return 1
		}
		return 0
	})
	paintSectionRule(b, takeTop(&r, 1), "Next runs & holds", tui.RawLine(s.document.timeZone), false, a.look)
	if len(queue) == 0 {
		a.deckText(b, takeTop(&r, 1), "  No scheduled runs in this report.", clistyle.RoleMuted)
		return
	}
	for i, ev := range queue {
		if r.Height == 0 {
			break
		}
		if r.Height == 1 && len(queue)-i > 1 {
			a.deckText(b, takeTop(&r, 1), fmt.Sprintf("  +%d more", len(queue)-i), clistyle.RoleMuted)
			break
		}
		j := s.jobs.listed.rows[ev.index]
		label, ink := "Due", clistyle.RoleWorking
		if j.state == cronJobHeld {
			label, ink = "Held", clistyle.RoleWaiting
		}
		a.paintJobLink(b, takeTop(&r, 1), ev.index, j.jobID, tui.StyledSpan(deckCell(s.shortTime(ev.at), 15), a.role(clistyle.RoleAccent)), tui.StyledSpan(deckCell(label, 7), a.role(ink)), tui.StyledSpan(deckCell(j.displayID+"  "+singleLine(j.name()), int(r.Width)-24), a.role(clistyle.RoleText)))
	}
}

// Suggestions are loaded after the report has built its date index.
func (s *orchSnapshot) ownerTime(ms uint64) string {
	if ms == 0 || s.zone == nil {
		return "—"
	}
	return time.UnixMilli(int64(ms)).In(s.zone).Format("02 Jan 15:04")
}

func (a *boardApp) ownerReview(s *orchSnapshot, width int) (string, []cardRow) {
	doc, err, ok := a.ownerDocument()
	if !ok {
		return "Review", []cardRow{plainRow("Reading Digest owner…", clistyle.RoleMuted)}
	}
	if err != nil || doc == nil {
		return "Review", []cardRow{plainRow("Suggestions unavailable.", clistyle.RoleWaiting)}
	}
	cards := a.ownerOpenCards()
	if len(cards) == 0 || doc.Owner == nil {
		rows := []cardRow{
			labelledRow("Observe", cardSpan{"Usage, delivery decisions and holds", clistyle.RoleText, false}),
			labelledRow("Suggest", cardSpan{"A change to an existing rule", clistyle.RoleText, false}),
			labelledRow("Review", cardSpan{"You choose what to apply", clistyle.RoleWorking, true}),
		}
		if doc.Owner != nil {
			rows = append(rows, plainRow("Enter   Send a request to "+singleLine(doc.Owner.Name), clistyle.RoleAccent))
		}
		return "How suggestions work", rows
	}
	index := min(a.orch.ownerCard, len(cards)-1)
	card := cards[index]
	rows := []cardRow{
		labelledRow("Proposed", cardSpan{singleLine(card.ByName) + "   " + s.ownerTime(card.CreatedAtMS), clistyle.RoleText, true}),
		labelledRow("Rule", cardSpan{singleLine(card.PlanName), clistyle.RoleAccent, true}).because(fmt.Sprintf("rev %d", card.PlanRevision)),
	}
	if card.Note != nil {
		for i, line := range noteWrap(safe(*card.Note), max(12, width-12)) {
			key := ""
			if i == 0 {
				key = "Why"
			}
			if i == 3 {
				break
			}
			rows = append(rows, labelledRow(key, cardSpan{line, clistyle.RoleText, false}))
		}
	}
	for _, c := range card.Changes {
		rows = append(rows, labelledRow(c.Field, cardSpan{ownerValue(c.Field, c.From), clistyle.RoleMuted, false}, cardSpan{" → " + ownerValue(c.Field, c.To), clistyle.RoleWorking, true}))
	}
	return fmt.Sprintf("Review  %d / %d", index+1, len(cards)), rows
}

func (a *boardApp) paintDecisionLog(b *tui.Buffer, r tui.Rect, s *orchSnapshot) {
	doc, err, ok := a.ownerDocument()
	if !ok || doc == nil || err != nil {
		return
	}
	var history []*DigestSuggestion
	for i := range doc.Suggestions {
		c := &doc.Suggestions[i]
		if c.State != "open" && c.SettledAtMS != nil {
			history = append(history, c)
		}
	}
	slices.SortStableFunc(history, func(x, y *DigestSuggestion) int {
		if *x.SettledAtMS > *y.SettledAtMS {
			return -1
		}
		if *x.SettledAtMS < *y.SettledAtMS {
			return 1
		}
		return 0
	})
	paintSectionRule(b, takeTop(&r, 1), "Decision history", tui.RawLine(fmt.Sprint(len(history))), false, a.look)
	if len(history) == 0 {
		a.deckText(b, takeTop(&r, 1), "  No settled suggestions yet.", clistyle.RoleMuted)
	}
	for _, c := range history {
		if r.Height == 0 {
			break
		}
		ink := clistyle.RoleMuted
		if c.State == "applied" {
			ink = clistyle.RoleWorking
		}
		tui.PaintLeft(b, takeTop(&r, 1), tui.LineFromSpans(tui.StyledSpan("  "+deckCell(s.ownerTime(*c.SettledAtMS), 15), a.role(clistyle.RoleText)), tui.StyledSpan(deckCell(c.State, 13), a.role(ink)), tui.StyledSpan(deckCell(singleLine(c.PlanName), int(r.Width)-30), a.role(clistyle.RoleText))))
	}
	if r.Height >= 6 && a.orch.followNow && a.digestPanels().Shown(DigestList) {
		takeTop(&r, 1)
		a.paintHotPairs(b, r, false)
	}
}

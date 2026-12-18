package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// One Digest read owns both sides of a comparison. In particular, never
// compare today's traffic at one watermark with a previous report's total.
func trialIntervals() []int         { return []int{5, 15, 30, 60} }
func trialLabel(minutes int) string { return fmt.Sprintf("%dm", minutes) }

type trialKey struct {
	period  DigestWindow
	minutes int
}
type trialRead struct {
	next   time.Time
	report *trialReport
}
type trialReport struct {
	actual   *settledReport
	estimate *settledReport
	flush    uint64
}

func parseTrial(key trialKey, doc any) *trialReport {
	method, _ := Str(Path(doc, "recompute", "method"))
	ms, _ := digestNumber(Path(doc, "recompute", "intervalMs"))
	flush, _ := digestNumber(Path(doc, "recompute", "flushCount"))
	estimate, _ := Bool(Path(doc, "recompute", "estimate"))
	if !estimate || method != "arrival-batching-v1" || !slices.Contains(trialIntervals(), key.minutes) || ms != uint64(key.minutes)*60000 || flush == 0 {
		return nil
	}
	actual := settledReportFromDocument(key.period, doc)
	if actual == nil {
		return nil
	}
	model := &settledReport{members: map[string]settledCounts{}}
	members, _ := Arr(Path(doc, "members"))
	for _, row := range members {
		id, _ := digestIdentity(Path(row, "id"))
		tc, ok := actual.members[id]
		if !ok {
			continue
		}
		n, valid := digestNumber(Path(row, "recomputed", "deliveries"))
		if !valid || n > tc.messages || n == 0 && tc.messages != 0 {
			return nil
		}
		c := settledCounts{messages: tc.messages, batches: n, complete: tc.complete}
		if median, ok := digestNumber(Path(row, "recomputed", "delayMs", "median")); ok && n > 0 {
			c.medianMS = &median
		}
		model.members[id] = c
	}
	return &trialReport{actual, model, flush}
}

func (a *boardApp) trialKey() trialKey { return trialKey{a.reportWindow(), a.orch.trialMinutes} }

func (a *boardApp) trialJob(now time.Time, path string) (LaneJob, bool) {
	key := a.trialKey()
	d := &a.digest
	if !slices.Contains(trialIntervals(), key.minutes) || now.Before(d.trials[key].next) {
		return LaneJob{}, false
	}
	d.reportReading = true
	return LaneJob{work: func(core *Core) func(*boardApp) {
		value, err := core.JSONWithin([]string{"digest", "decisions", "--report", "--since", key.period.argument(), "--recompute", trialLabel(key.minutes)}, 3*time.Second)
		var report *trialReport
		if err == nil {
			report = parseTrial(key, value)
		}
		return func(app *boardApp) {
			d := &app.digest
			d.reportReading = false
			ws := app.snapshot()
			if ws == nil || ws.ConfigPath != path || !slices.Contains(ws.labelSources, "digest") {
				return
			}
			if d.trials == nil {
				d.trials = make(map[trialKey]trialRead)
			}
			d.trials[key] = trialRead{time.Now().Add(time.Minute), report}
		}
	}}, true
}

// A route identifies a recipient for Digest. Delivery and wake counts
// are for that person's whole inbox, never an estimate for the pair.
type trialOrigin struct {
	selected *OpsTarget
	matrix   orchMatrixSelection
	from, to string
	period   *DigestWindow
}

func (a *boardApp) routeTrialAvailable() bool {
	s := &a.orch
	if s.section != sectionMatrix || s.matrix.header != matrixHeaderNone || !s.followNow || s.unavailable || s.failure != nil || !a.impactAvailable() {
		return false
	}
	from, to := a.matrixSelected()
	return from != nil && to != nil && from != to
}

func (a *boardApp) startRouteTrial() {
	if !a.routeTrialAvailable() {
		return
	}
	s := &a.orch
	from, to := a.matrixSelected()
	for i, row := range a.rows() {
		if row.Target.Kind != TargetMember || row.Target.Identity != to.identityID {
			continue
		}
		origin := &trialOrigin{a.workspace.Selected, s.matrix, from.identityID, to.identityID, s.impactPeriod}
		a.focusActivity(sectionChart)
		a.workspaceSelect(i)
		s.routeBack = origin
		s.impactPeriod = nil
		s.trialMinutes = 15
		return
	}
	a.say("The recipient is outside this view. Clear the filter first.")
}

func (a *boardApp) leaveTrial() {
	s := &a.orch
	s.trialMinutes = 0
	origin := s.routeBack
	s.routeBack = nil
	if origin == nil {
		return
	}
	s.impactPeriod = origin.period
	if origin.selected != nil {
		a.selectRecipient(*origin.selected)
	}
	if !a.digestPanels().SideShown() {
		return
	}
	s.section, s.matrix = sectionMatrix, origin.matrix
	s.selected, s.target = ptr(origin.from), ptr(origin.to)
	if from, to := a.matrixSelected(); from == nil || to == nil || from.identityID != origin.from || to.identityID != origin.to {
		a.focusActivity(sectionAgents)
		a.say("The previous route is no longer visible.")
	}
}

func (a *boardApp) trialDraft() {
	if !a.showImpact() || a.orch.trialMinutes == 0 {
		return
	}
	target := a.selectedMember()
	if target == nil {
		a.say("Choose one agent to draft a rule.")
		return
	}
	report := a.digest.trials[a.trialKey()].report
	if report == nil || report.actual.members[target.Identity].messages == 0 {
		a.say("No comparison for this agent. Esc returns to delivery history.")
		return
	}
	if !a.liveRules() || !a.digestPanels().SideShown() {
		a.say("Return to live rules before creating a draft.")
		return
	}
	a.recipientRule("draft-trial")
}

func (a *boardApp) paintTrial(b *tui.Buffer, l activityLayout, keys tui.Rect) {
	key := a.trialKey()
	read := a.digest.trials[key]
	report := read.report
	muted := a.role(clistyle.RoleMuted)
	bold := a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	minute := trialLabel(key.minutes)
	group := keys
	if group.Width < 23 {
		group = takeTop(&l.band, 1)
	}
	for _, n := range trialIntervals() {
		a.dispatchChip(b, &group, trialLabel(n), trialLabel(n), n == key.minutes)
	}
	if group.Width >= 30 {
		tui.PaintLeft(b, group, tui.StyledLine(deckCell(" ←→ interval  ·  estimates only", int(group.Width)), muted))
	}
	line := func(area *tui.Rect, txt string, style tui.Style) {
		if !area.IsEmpty() {
			tui.PaintLeft(b, takeTop(area, 1), tui.StyledLine(deckCell(" "+txt, int(area.Width)), style))
		}
	}
	recipient := ""
	if a.orch.routeBack != nil {
		if target := a.selectedMember(); target != nil {
			if m := a.snapshot().Roster.Members[target.Identity]; m != nil {
				recipient = singleLine(m.Name)
			}
		}
	}
	if report == nil {
		message := "Comparing " + minute + " against observed deliveries…"
		if !read.next.IsZero() || a.snapshot() == nil || !slices.Contains(a.snapshot().labelSources, "digest") {
			message = "Comparison unavailable. Esc returns to delivery history."
		}
		if recipient != "" {
			message = recipient + " · all senders   " + strings.TrimSuffix(message, " Esc returns to delivery history.")
		}
		line(&l.band, message, muted)
		return
	}
	rows := a.rows()
	ids := a.activityData.projection.ids
	delta := func(before, after uint64) string {
		diff := int64(after) - int64(before)
		if diff > 0 {
			return fmt.Sprintf("%d more", diff)
		}
		if diff < 0 {
			return fmt.Sprintf("%d fewer", -diff)
		}
		return "same"
	}
	summary := ids
	if recipient != "" {
		summary = []string{a.selectedMember().Identity}
	}
	if all, ok := report.actual.counts(summary); ok {
		projection, _ := report.estimate.counts(summary)
		note := fmt.Sprintf("%d batches → ~%d at %s  ·  %s", all.batches, projection.batches, minute, delta(all.batches, projection.batches))
		if recipient != "" {
			note = fmt.Sprintf("%s · all senders   %d → ~%d batches  ·  %s", strings.TrimSpace(deckCell(recipient, min(24, max(8, int(l.band.Width)-48)))), all.batches, projection.batches, delta(all.batches, projection.batches))
		}
		if !all.complete {
			note += "  ·  partial"
		}
		if l.band.Width >= 92 {
			note += fmt.Sprintf("  ·  flush at %d messages", report.flush)
		}
		line(&l.band, note, bold)
	} else {
		message := "No recorded deliveries for this selection."
		if recipient != "" {
			message = recipient + " · all senders   No recorded deliveries."
		}
		line(&l.band, message, muted)
	}
	detail := "Same arrivals  ·  simulated waits exclude agent readiness  ·  no settings changed"
	if l.band.Width < 84 {
		detail = "Estimated wait excludes agent readiness."
	}
	line(&l.band, detail, muted)
	a.paintDeliveryReasons(b, &l.agents, report.actual)
	r := l.agents
	if r.IsEmpty() || r.Width < 40 {
		return
	}
	width := int(r.Width) - 3
	// Keep current and trial values aligned on every row, including
	// the scoped total. Percentiles never aggregate by averaging people.
	nameWidth := min(27, max(12, width-48))
	delays := width-nameWidth >= 43
	fields := []int{nameWidth, 8, 8, width - nameWidth - 16}
	if delays {
		fields[3] -= 19
		fields = append(fields, 10, 9)
	}
	put := func(y uint16, cells []string, ink tui.Style) {
		area := tui.NewRect(r.X+1, y, r.Width-2, 1)
		for i, w := range fields {
			style := ink
			if i == 2 || i == 5 {
				style = bold
			}
			tui.PaintLeft(b, takeLeft(&area, uint16(w)), tui.StyledLine(deckCell(cells[i], w-1), style))
		}
	}
	put(takeTop(&r, 1).Y, []string{"AGENT", "ACTUAL", "~" + minute, "BATCHES", "WAIT P50", "~P50"}, muted)
	indices := a.activityVisibleRows()
	if i := slices.Index(indices, a.selectedIndex()); i >= 0 && a.follow {
		a.revealTableRange(PaneRows, i, i+1, r)
	}
	wait := func(ms *uint64) string {
		if ms == nil {
			return "—"
		}
		return settledWait(*ms)
	}
	if r.IsEmpty() {
		return
	}
	a.showTable(b, PaneRows, r, len(indices), func(body tui.Rect, off int) {
		for y := body.Y; y < body.Bottom() && off < len(indices); y++ {
			i := indices[off]
			off++
			row := rows[i]
			who := []string{row.Target.Identity}
			name := singleLine(row.Title)
			if row.Target.Kind == TargetDigestAll {
				who = ids
				name = "All agents"
			}
			fields := []string{name, "—", "—", "—", "—", "—"}
			if now, ok := report.actual.counts(who); ok {
				sim, _ := report.estimate.counts(who)
				fields[1], fields[2], fields[3] = fmt.Sprint(now.batches), fmt.Sprint(sim.batches), delta(now.batches, sim.batches)
				if !now.complete {
					fields[3] += "*"
				}
				fields[4], fields[5] = wait(now.medianMS), wait(sim.medianMS)
			}
			area := tui.NewRect(body.X, y, body.Width, 1)
			put(y, fields, a.role(clistyle.RoleText))
			if a.workspace.Selected != nil && row.Target == *a.workspace.Selected {
				a.look.tintRow(b, area, a.look.selection())
				b.SetString(area.X, y, cardGlyph{ascii: a.asciiGlyphs}.pick("▌", ">"), bold)
			}
			a.hits = append(a.hits, boardHit{area: area, kind: hitRow, row: i, target: row.Target})
		}
	})
	side := l.impact
	if side.Height < 4 {
		return
	}
	name := "All agents"
	if selected := a.selectedMember(); selected != nil {
		ids = []string{selected.Identity}
		if m := a.snapshot().Roster.Members[selected.Identity]; m != nil {
			name = singleLine(m.Name)
		}
	}
	paintSectionRule(b, takeTop(&side, 1), "What if  /  "+name, tui.RawLine(key.period.label()), false, a.look)
	now, ok := report.actual.counts(ids)
	if !ok || now.messages == 0 {
		line(&side, "No messages to compare in this period.", muted)
		return
	}
	sim, _ := report.estimate.counts(ids)
	action := tui.NewRect(side.X, side.Bottom()-1, side.Width, 1)
	side.Height--
	line(&side, fmt.Sprintf("%d messages  ·  batch every %s or at %d messages", now.messages, minute, report.flush), a.role(clistyle.RoleText))
	if side.Height >= 6 {
		w := int(side.Width) - 23
		bar := func(label string, count uint64, s tui.Style) {
			on := max(1, int(float64(w)*float64(count)/float64(max(now.batches, sim.batches, 1))+.5))
			if count == 0 {
				on = 0
			}
			glyph := cardGlyph{ascii: a.asciiGlyphs}
			line(&side, deckCell(label, 11)+strings.Repeat(glyph.pick("━", "="), on)+strings.Repeat(glyph.pick("─", "-"), w-on)+fmt.Sprintf(" %d", count), s)
		}
		bar("Actual", now.batches, muted)
		bar("Estimate", sim.batches, bold)
	}
	if now.medianMS != nil && sim.medianMS != nil {
		line(&side, fmt.Sprintf("Median delay  %s → ≥%s", wait(now.medianMS), wait(sim.medianMS)), a.role(clistyle.RoleText))
	}
	if !now.complete {
		line(&side, "* Partial history", a.role(clistyle.RoleWaiting))
	}
	line(&side, "Delay is a lower bound. Wakes and cost may vary.", muted)
	if side.Height >= 2 {
		if a.selectedMember() != nil {
			line(&side, "Review hours and conflicts in the draft.", muted)
		} else {
			line(&side, "Select one agent to draft a rule.", muted)
		}
	}
	if a.selectedMember() != nil && a.liveRules() && a.digestPanels().SideShown() {
		a.dispatchChip(b, &action, "Draft "+minute+" rule", "draft-trial", false)
	}
	back := "Back to actual"
	if a.orch.routeBack != nil {
		back = "Back to route"
	}
	a.dispatchChip(b, &action, back, "what-if", false)
}

func (a *boardApp) paintRouteInbox(b *tui.Buffer, area tui.Rect, to *orchMember) {
	period := a.digestWindow
	paintSectionRule(b, takeTop(&area, 1), "Inbox  /  "+to.name, tui.RawLine("all senders · "+period.label()), false, a.look)
	write := func(text string, ink clistyle.Role) {
		line := takeTop(&area, 1)
		tui.PaintLeft(b, line, tui.StyledLine(deckCell("  "+text, int(line.Width)), a.role(ink)))
	}
	counts, ok := a.labels.settledReport(period).counts([]string{to.identityID})
	if ok {
		if area.Width >= 64 && counts.messages > 0 {
			a.paintCompression(b, takeTop(&area, 1), counts)
		} else {
			write(fmt.Sprintf("%d messages → %d deliveries", counts.messages, counts.batches), clistyle.RoleText)
		}
		label, role := counts.wakeLabel()
		if counts.medianMS != nil {
			label += "   ·   P50 wait " + settledWait(*counts.medianMS)
		}
		write(label, role)
	} else {
		write("No settled history for this period.", clistyle.RoleMuted)
	}
	action := takeTop(&area, 1)
	title := "Try a batch interval"
	if a.bindings()["t"] == nil {
		title = "t  " + title
	}
	a.dispatchChip(b, &action, title, "route-trial", false)
}

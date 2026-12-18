package ops

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Digest windows are coarser than many live windows. Keep their
// estimates separate instead of extrapolating a rate or dropping data.
func (a *boardApp) activitySavings(ids []string) savingsSummary {
	status, stale, held := a.labels.digest()
	return summarizeSavings(status, stale, held, ids, a.reportWindow())
}
func (a *boardApp) activityUnit() SavingsUnit {
	if a.activityData.cost {
		return SavingsCost
	}
	return SavingsTokens
}

func (a *boardApp) paintActivitySummary(b *tui.Buffer, l activityLayout) {
	r := l.band
	if r.IsEmpty() || a.snapshot() == nil {
		return
	}
	d := &a.activityData
	summary := a.overviewSummary()
	muted := a.role(clistyle.RoleMuted)
	text := a.role(clistyle.RoleText)
	period := "h"
	if a.digestWindow != DigestDay {
		period = "d"
	}
	each := fmt.Sprintf(" %d%s per bar ", max(1, d.each), period)
	if !a.digestMatches() {
		each = " " + liveCellTime(a.liveWindow(), 1) + " per bar "
	}
	span := " " + a.liveWindowLabel() + " ▾ "
	start := max(0, int(r.Width)-20-clistyle.DisplayWidth(span+each))
	chip := func(selected bool) tui.Style {
		state := tui.ChipStateIdle
		if selected {
			state = tui.ChipStateHot
		}
		return tui.ScreenChip(a.look.Theme, tui.ChipKindSecondary, state, a.look.Depth)
	}
	controls := tui.LineFromSpans(tui.StyledSpan("Range ", muted), tui.StyledSpan(span, chip(false)), tui.RawSpan("   "), tui.StyledSpan(each, muted), tui.StyledSpan(" TOK ", chip(!d.cost)), tui.StyledSpan("  ", muted), tui.StyledSpan(" $ ", func() tui.Style {
		if d.cost {
			return chip(true)
		}
		return muted
	}()))
	at := r.X + uint16(start)
	tui.PaintLeft(b, tui.NewRect(at, r.Y, r.Right()-at, 1), controls)
	if r.Right()-at > 6 {
		width := min(uint16(clistyle.DisplayWidth(span)), r.Right()-at-6)
		a.orch.addHit(tui.NewRect(at+6, r.Y, width, 1), orchControl{kind: controlDigestWindow})
	}
	unit := at + uint16(clistyle.DisplayWidth("Range "+span+"   "+each))
	for _, option := range []struct {
		offset, width uint16
		cmd           string
	}{{0, 5, "tokens"}, {7, 3, "cost"}} {
		if unit+option.offset+option.width <= r.Right() {
			a.orch.addHit(tui.NewRect(unit+option.offset, r.Y, option.width, 1), orchControl{kind: controlDispatch, command: option.cmd})
		}
	}
	status := "Digest unavailable"
	if summary.digestAvailable {
		switch {
		case summary.unknownHeld == 0:
			status = fmt.Sprintf("Digest · %d held", summary.held)
		case summary.unknownHeld < summary.total:
			status = fmt.Sprintf("Digest · ≥%d held", summary.held)
		default:
			status = "Digest · — held"
		}
	}
	parts := []tui.Span{tui.StyledSpan("Digest ", text.WithModifier(tui.ModifierBold)), tui.StyledSpan(strings.TrimPrefix(status, "Digest "), muted)}
	state := "Usage loading…"
	if d.failed {
		state = "Usage unavailable"
	} else if d.rows != nil && d.window == a.digestWindow {
		state = fmt.Sprintf("%d reporting", len(d.rows))
	}
	if clistyle.DisplayWidth(status+state)+3 <= start-2 {
		parts = append(parts, tui.StyledSpan(" · ", muted), tui.StyledSpan(state, text))
	}
	tui.PaintLeft(b, tui.NewRect(r.X, r.Y, satSub16(uint16(start), 2), 1), tui.LineFromSpans(parts...))
	if r.Height < 2 {
		return
	}
	a.rows()
	sum := a.activitySavings(a.activityData.projection.ids)
	saved := activitySaved(sum, SavingsTokens)
	label, tail := saved+" TOK saved", ""
	if sum.cost.value != nil {
		cost := usdText(*sum.cost.value)
		if sum.cost.included < sum.total {
			cost = "≥" + cost
		}
		if d.cost {
			label = cost + " saved"
			tail = "  ·  " + saved + " TOK · list price"
		} else {
			tail = "  ·  " + cost + " at list price"
		}
	}
	if sum.percent.value != nil {
		tail += "  ·  " + percentText(uint16(*sum.percent.value))
		if sum.percent.included < sum.total {
			tail += fmt.Sprintf(" · data incomplete (%d/%d agents)", sum.percent.included, sum.total)
		}
	} else {
		_, _, note := savingsValue(sum, SavingsPercent)
		if note == "" {
			note = "no comparable input coverage"
		}
		tail += "  ·  data incomplete (" + note + ")"
	}
	if !a.digestMatches() {
		if sum.tokens == nil && sum.cost.value == nil {
			label, tail = "Savings unavailable for "+a.liveWindowLabel(), "  ·  No "+a.digestWindow.label()+" estimate"
		} else {
			label = "Digest " + a.digestWindow.label() + "   " + label
			tail += "  ·  Usage " + a.liveWindowLabel()
		}
	}
	line := tui.NewRect(r.X, r.Y+1, r.Width, 1)
	spans := []tui.Span{tui.StyledSpan(label, a.role(clistyle.RoleWorking).WithModifier(tui.ModifierBold))}
	if c, ok := a.labels.settledReport(a.digestWindow).counts(a.activityData.projection.ids); ok && c.measured > 0 {
		wakes, role := c.wakeLabel()
		spans = append(spans, tui.StyledSpan("  ·  "+wakes, a.role(role)))
	}
	spans = append(spans, tui.StyledSpan(tail, muted))
	tui.PaintLeft(b, line, tui.LineFromSpans(ellipsizedSpans(spans, int(r.Width))...))
	if r.Height < 3 {
		return
	}
	if activityCharted(r) {
		a.paintActivityBars(b, tui.NewRect(r.X, r.Y+2, r.Width, 5))
	}
	if a.digestPanels().Shown(DigestSubscriptions) {
		a.paintAllowance(b, tui.NewRect(r.X, r.Bottom()-1, r.Width, 1))
	}
	if !l.budgets.IsEmpty() {
		a.paintActivityBudgets(b, l.budgets)
	}
}

// An observed zero is a value. Only a missing bucket stays nil.
func addBucket(dst **uint64, n uint64) {
	if *dst == nil {
		*dst = new(uint64)
	}
	**dst += n
}

// Bucket sums follow the activity projection and the current Digest sample.
// Width, selection and focus affect only the final scene.
type activityBarProjection struct {
	status         *digestStatus
	stale, matches bool
	data           sparkData
}

func (a *boardApp) activityBarData() sparkData {
	d := &a.activityData
	members := a.rows()
	status, stale, _ := a.labels.digest()
	p := d.projection.bars
	if p != nil && p.status == status && p.stale == stale && p.matches == a.digestMatches() {
		return p.data
	}
	pending := d.rows == nil || d.window != a.digestWindow
	n := a.activityBars()
	if pending {
		n = 1
	}
	rows := []sparkRow{{name: "Used"}, {name: "Saved"}}
	for i := range rows {
		rows[i].values = make([]*uint64, n)
		rows[i].total = "—"
		rows[i].muted = true
	}
	if !pending {
		for _, row := range members {
			id := row.Target.Identity
			if row.Target.Kind != TargetMember {
				continue
			}
			for i, p := range d.rows[id] {
				if i >= n {
					break
				}
				if p.complete || p.inputTokens+p.outputTokens > 0 {
					addBucket(&rows[0].values[i], p.inputTokens+p.outputTokens)
				}
				if !a.digestMatches() || status == nil || stale {
					continue
				}
				s := status.members[id].savings
				if s == nil || s.window != a.digestWindow {
					continue
				}
				for _, bin := range s.series {
					if bin.fromMS == p.fromMS && bin.toMS == p.toMS && bin.tokens != nil {
						addBucket(&rows[1].values[i], *bin.tokens)
					}
				}
			}
		}
	}
	for i, row := range rows {
		var total uint64
		for _, v := range row.values {
			if v != nil {
				total += *v
				rows[i].muted = false
			}
		}
		if !rows[i].muted {
			rows[i].total = sourceTokens(total)
		}
	}
	data := sparkData{rows: rows, nameWidth: 8, buckets: n, noData: pending}
	d.projection.bars = &activityBarProjection{status, stale, a.digestMatches(), data}
	return data
}

func (a *boardApp) paintActivityBars(b *tui.Buffer, r tui.Rect) {
	d := &a.activityData
	data := a.activityBarData()
	rows, n, pending := data.rows, data.buckets, data.noData
	scene, err := newSparkScene(data, r.Width, 0, max(1, sparkScale(rows)), false)
	if err != nil {
		return
	}
	plot := tui.NewRect(r.X, r.Y, r.Width, scene.rows)
	layer := tui.EmptyBuffer(plot)
	if _, err := scene.paint(layer, a.look, nil, nil); err != nil {
		return
	}
	for y := plot.Y; y < plot.Bottom(); y++ {
		for x := plot.X; x < plot.Right(); x++ {
			*b.At(x, y) = *layer.At(x, y)
		}
	}
	if !pending && a.orch.section == sectionChart {
		i := d.selected
		if i < 0 || i >= n {
			i = n - 1
		}
		hint := fmt.Sprintf("Bar %d/%d   Used %s", i+1, n, activityTokens(rows[0].values[i]))
		if a.digestMatches() {
			hint += "   Saved " + activityTokens(rows[1].values[i])
		} else {
			hint += "   ·   Savings by bar available at 1d / 7d / 30d"
		}
		tui.PaintLeft(b, tui.NewRect(r.X, r.Bottom()-1, r.Width, 1), tui.StyledLine(hint, a.role(clistyle.RoleText)))
	}
}
func activityTokens(n *uint64) string {
	if n == nil {
		return "—"
	}
	return sourceTokens(*n)
}

func (a *boardApp) providerClock(at uint64) string {
	t := time.UnixMilli(int64(at)).In(a.zone())
	return t.Format("Mon")[:2] + t.Format(" 15:04")
}
func (a *boardApp) paintAllowance(b *tui.Buffer, r tui.Rect) {
	muted, dim := a.role(clistyle.RoleMuted), a.role(clistyle.RoleDim)
	x := r.X
	put := func(s string, style tui.Style) {
		if x >= r.Right() || len(s) == 0 {
			return
		}
		width := clistyle.DisplayWidth(s)
		if width > int(r.Right()-x) {
			b.SetString(x, r.Y, "…", style)
			x = r.Right()
			return
		}
		b.SetString(x, r.Y, s, style)
		x += uint16(width)
	}
	put("Allowance ", muted)
	if len(a.limits) == 0 {
		put("unavailable", muted)
	}
	on, off := "▰", "▱"
	if a.asciiGlyphs {
		on, off = "#", "-"
	}
	for i, l := range a.limits {
		if i > 0 {
			put(" · ", tui.NewStyle())
		}
		put(l.provider.label()+" ", a.role(clistyle.RoleText))
		week := l.window(quotaWeekly, a.nowMS)
		if week == nil {
			put("—", dim)
			put("  no recent reading", muted)
			continue
		}
		n := int(math.Round(week.left / 10))
		put(strings.Repeat(on, n), muted)
		put(strings.Repeat(off, 10-n), dim)
		put(fmt.Sprintf(" %.0f%%", week.left), a.role(clistyle.RoleText).WithModifier(tui.ModifierBold))
		put(" · ", tui.NewStyle())
		put("—  resets "+a.providerClock(week.resetsAtMs), muted)
	}
}

func (a *boardApp) paintActivityBudgets(b *tui.Buffer, r tui.Rect) {
	if r.Width >= 151 {
		tui.PaintLeft(b, takeTop(&r, 1), tui.StyledLine("Allowance budgets    Provider             Period       Limit", a.role(clistyle.RoleMuted)))
	}
	for _, budget := range a.snapshot().Budgets {
		if r.Height == 0 {
			return
		}
		tui.PaintLeft(b, takeTop(&r, 1), tui.StyledLine(fmt.Sprintf("%s %s %s %s  ·  Spend unavailable", fit(budget.Name, 20), fit(budget.Provider, 20), fit(budget.Period, 12), usdText(budget.LimitUSDMicros)), a.role(clistyle.RoleText)))
	}
}

// Measured wake-ups and list-price context estimates answer different
// questions. A batch may even wake a busy member more often than direct
// delivery would have. Never present that as a saving.
func (c settledCounts) wakeLabel() (string, clistyle.Role) {
	if c.measured == 0 {
		return "Wakes unknown", clistyle.RoleMuted
	}
	n := int64(c.idle) - int64(c.measured)
	suffix := ""
	if !c.complete || c.measured != c.batches {
		suffix = " · partial"
	}
	switch {
	case n == 1:
		return "1 fewer wake" + suffix, clistyle.RoleWorking
	case n == -1:
		return "1 extra wake" + suffix, clistyle.RoleWaiting
	case n > 0:
		return fmt.Sprintf("%d fewer wakes", n) + suffix, clistyle.RoleWorking
	case n < 0:
		return fmt.Sprintf("%d extra wakes", -n) + suffix, clistyle.RoleWaiting
	default:
		return "Wakes unchanged" + suffix, clistyle.RoleText
	}
}

func (a *boardApp) paintImpact(b *tui.Buffer, r tui.Rect) {
	if r.Height < 6 || r.Width < 32 {
		return
	}
	ids := a.activityData.projection.ids
	title := "All agents"
	if target := a.selectedMember(); target != nil {
		ids = []string{target.Identity}
		if m := a.snapshot().Roster.Members[target.Identity]; m != nil {
			title = singleLine(m.Name)
		}
	}
	report := a.labels.settledReport(a.reportWindow())
	data, ok := report.counts(ids)
	estimate := a.activitySavings(ids)
	paintSectionRule(b, takeTop(&r, 1), "Digest  /  "+title, tui.RawLine(a.reportWindow().label()), false, a.look)
	action := tui.NewRect(r.X, r.Bottom()-1, r.Width, 1)
	r.Height--
	muted := clistyle.RoleMuted
	row := func(key, value string, role clistyle.Role) {
		if r.IsEmpty() {
			return
		}
		spans := []tui.Span{tui.StyledSpan(deckCell("  "+key, 17), a.role(muted)), tui.StyledSpan(value, a.role(role))}
		tui.PaintLeft(b, takeTop(&r, 1), tui.LineFromSpans(ellipsizedSpans(spans, int(r.Width))...))
	}
	if ok {
		wakes, ink := data.wakeLabel()
		row("Wake-ups", wakes, ink)
		delivery := fmt.Sprintf("%d messages → %d deliveries", data.messages, data.batches)
		if !data.complete {
			delivery += "  ·  partial"
		}
		row("Settled", delivery, clistyle.RoleText)
		if data.measured > 0 {
			row("Measured", fmt.Sprintf("%d idle arrivals − %d deliveries", data.idle, data.measured), muted)
			// The same scale shows the relative cost of waking a member
			// before and after grouping, even if the second bar is longer.
			if r.Height >= 6 {
				width := min(44, int(r.Width)-19)
				glyph := cardGlyph{ascii: a.asciiGlyphs}
				bar := func(key string, v uint64, role clistyle.Role) {
					on := int(float64(v)*float64(width)/float64(max(data.idle, data.measured)) + .5)
					if v != 0 {
						on = max(on, 1)
					}
					spans := []tui.Span{
						tui.StyledSpan(deckCell("  "+key, 17), a.role(muted)),
						tui.StyledSpan(strings.Repeat(glyph.pick("━", "="), on), a.role(role)),
						tui.StyledSpan(strings.Repeat(glyph.pick("─", "-"), width-on), a.role(clistyle.RoleDim)),
					}
					tui.PaintLeft(b, takeTop(&r, 1), tui.LineFromSpans(spans...))
				}
				bar("Idle arrivals", data.idle, clistyle.RoleAccent)
				bar("Deliveries", data.measured, ink)
			}
		} else if data.batches != 0 {
			row("Measured", "Arrival states unknown", muted)
		}
		if data.medianMS != nil {
			delay := settledWait(*data.medianMS)
			if data.p90MS != nil && r.Width >= 51 {
				delay += "  ·  P90 " + settledWait(*data.p90MS)
			}
			if data.maximumMS != nil && r.Width >= 67 {
				delay += "  ·  Max " + settledWait(*data.maximumMS)
			}
			row("Median wait", delay, clistyle.RoleText)
		}
	} else {
		status := "No settled report"
		switch {
		case report != nil && report.stale:
			status = "Report unavailable · last read failed"
		case report != nil:
			status = "No settled data for this selection"
		case a.digest.reportReading:
			status = "Reading delivery history…"
		}
		row("Wake-ups", status, muted)
	}
	if r.Height >= 4 {
		takeTop(&r, 1)
	}
	label := "Unavailable"
	if estimate.tokens != nil {
		label = activitySaved(estimate, SavingsTokens) + " input TOK avoided"
		if estimate.included != estimate.total {
			label += fmt.Sprintf(" (%d/%d)", estimate.included, estimate.total)
		}
	}
	row("Est. context", label, clistyle.RoleWorking)
	if price, coverage, reason := savingsValue(estimate, SavingsCost); price != nil {
		row("Est. cost", *price+coverage, clistyle.RoleText)
	} else if reason != "" {
		row("Est. cost", reason, muted)
	}
	if share, coverage, _ := savingsValue(estimate, SavingsPercent); share != nil {
		row("Share", *share+coverage, clistyle.RoleText)
	}
	a.dispatchChip(b, &action, "Estimate basis", "estimate-basis", false)
	if a.selectedMember() != nil {
		a.dispatchChip(b, &action, "Adjust", "recipient", false)
	}
}

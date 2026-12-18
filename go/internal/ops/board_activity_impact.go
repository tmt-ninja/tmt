package ops

import (
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The report compares settled batches. Live usage keeps its own scale
// and unit. Neither changing tabs nor comparing periods saves a setting.
func (a *boardApp) impactAvailable() bool {
	p := a.digestPanels()
	return p.Shown(DigestChart) && p.Shown(DigestList)
}

func (a *boardApp) showImpact() bool {
	return a.tab == TabActivity && a.orch.section == sectionChart && !a.orch.showUsage && a.impactAvailable()
}

func (a *boardApp) reportWindow() DigestWindow {
	if w := a.orch.impactPeriod; w != nil && a.showImpact() {
		return *w
	}
	return a.digestWindow
}

func settledWait(ms uint64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	if ms < 3600000 {
		if ms%60000 == 0 {
			return fmt.Sprintf("%dm", ms/60000)
		}
		return fmt.Sprintf("%dm%02ds", ms/60000, ms/1000%60)
	}
	return limitDuration(ms, true)
}

func (a *boardApp) paintSettlements(b *tui.Buffer, l activityLayout) {
	width := int(l.band.Width)
	if width < 24 || l.band.IsEmpty() {
		return
	}
	keys := takeTop(&l.band, 1)
	label := "  Digest  "
	if width >= 74 {
		label = "  Delivery history    "
	}
	if width >= 48 {
		tui.PaintLeft(b, takeLeft(&keys, uint16(len(label))), tui.StyledLine(label, a.role(clistyle.RoleText).WithModifier(tui.ModifierBold)))
	}
	period := a.reportWindow()
	for d := DigestDay; d <= DigestMonth; d++ {
		a.dispatchChip(b, &keys, d.label(), d.label(), period == d)
	}
	trial := a.orch.trialMinutes != 0
	if keys.Width >= 9 {
		label := "What if"
		if trial {
			label = "Actual"
			if a.orch.routeBack != nil {
				label = "Route"
			}
		}
		if a.bindings()["t"] == nil && keys.Width >= 22 {
			label = "t " + label
		}
		a.dispatchChip(b, &keys, label, "what-if", trial)
	}
	if trial {
		a.paintTrial(b, l, keys)
		return
	}
	if keys.Width >= 9 {
		label := impactOrders[a.orch.order].short
		if a.bindings()["V"] == nil {
			label = "V " + label
		}
		if len(label)+2 > int(keys.Width) {
			label = "Sort"
		}
		a.dispatchChip(b, &keys, label, "order", a.orch.order != orderRoster)
	}
	if keys.Width >= 7 {
		usage := "Usage"
		if keys.Width >= 14 && a.effectiveKey(a.bindings(), isUI("PlanToggle"), "space") == "space" {
			usage = "Space  Usage"
		}
		n := uint16(len(usage) + 2)
		keys.X = keys.Right() - n
		keys.Width = n
		a.dispatchChip(b, &keys, usage, "Usage", false)
	}
	rows := a.rows()
	ids := a.activityData.projection.ids
	report := a.labels.settledReport(period)
	data, ok := report.counts(ids)
	a.paintSavingsTotals(b, l.savings, report, ids, data)
	if ok {
		a.paintWakeBalance(b, l.balance, report)
	}
	if ok && !l.savings.IsEmpty() && !l.band.IsEmpty() && data.messages > 0 {
		a.paintCompression(b, takeTop(&l.band, 1), data)
		l.band = tui.Rect{}
	}
	neutral := a.role(clistyle.RoleMuted)
	emphasis := a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	if !l.band.IsEmpty() {
		var spans []tui.Span
		if ok {
			wakes, role := data.wakeLabel()
			delta := data.messages - data.batches
			summary := fmt.Sprintf("  %d messages → %d deliveries", data.messages, data.batches)
			if width < 74 {
				summary = fmt.Sprintf(" %d msg → %d batches", data.messages, data.batches)
			}
			if width >= 93 {
				summary += fmt.Sprintf("  ·  %d fewer deliveries", delta)
			}
			if !data.complete && data.measured == 0 {
				summary += " (partial)"
			}
			spans = []tui.Span{tui.StyledSpan(summary, emphasis), tui.StyledSpan("   "+wakes, a.role(role))}
		} else {
			text := "No deliveries recorded for this selection."
			switch {
			case a.snapshot() == nil || !slices.Contains(a.snapshot().labelSources, "digest"):
				text = "Digest is not a configured label source."
			case report == nil && a.digest.reportNext[period].IsZero():
				text = "Reading delivery history…"
			case report == nil || report.stale:
				text = "Delivery history unavailable. Check the Digest connection."
			}
			spans = []tui.Span{tui.StyledSpan("  "+text, neutral)}
		}
		tui.PaintLeft(b, takeTop(&l.band, 1), tui.LineFromSpans(ellipsizedSpans(spans, width)...))
	}
	if !l.band.IsEmpty() {
		sum := a.activitySavings(ids)
		detail := savingsCaption(sum, period, SavingsTokens, width-3)
		if price, coverage, _ := savingsValue(sum, SavingsCost); price != nil {
			detail += "  ·  " + *price + coverage
		}
		tui.PaintLeft(b, l.band, tui.StyledLine(deckCell("  "+detail, width), neutral))
	}
	a.paintImpact(b, l.impact)
	a.paintContribution(b, &l.agents, report)
	a.paintDeliveryReasons(b, &l.agents, report)
	r := l.agents
	if r.IsEmpty() || r.Width < 28 {
		return
	}
	// A row is stable across refreshes. Never rank an unobserved route as
	// idle, nor substitute a delivery reduction for a wake reduction.
	text := a.role(clistyle.RoleText)
	nameWidth := min(25, max(10, int(r.Width)-63))
	waitWidth, contextWidth, gauge := 0, 0, 0
	if r.Width >= 49 {
		waitWidth = 10
	}
	if r.Width >= 62 {
		contextWidth = 12
	}
	total := int(r.Width) - 3
	nameWidth = min(nameWidth, total-15)
	if r.Width < 62 {
		nameWidth = min(19, max(nameWidth, total-32-waitWidth))
	}
	// With no room for the full ranking, show a zero-centred wakes
	// comparison inline. The aggregate never stretches the per-agent scale.
	var peak int64
	if l.balance.IsEmpty() && r.Width >= 58 && report != nil && !report.stale && a.orch.order != orderGrouped {
		for _, id := range ids {
			c := report.members[id]
			if c.measured == 0 {
				continue
			}
			net := int64(c.measured) - int64(c.idle)
			peak = max(peak, net, -net)
		}
	}
	if peak > 0 {
		if r.Width < 72 {
			contextWidth = 0
		}
		nameWidth = min(25, max(13, total-contextWidth-waitWidth-37))
		gauge = min(34, max(0, total-nameWidth-contextWidth-waitWidth-21))
	} else {
		gauge = min(26, max(0, total-nameWidth-32-contextWidth-waitWidth))
	}
	if gauge < 9 {
		gauge = 0
		nameWidth = min(25, max(nameWidth, total-waitWidth-contextWidth-29))
	}
	pathWidth := min(19, total-nameWidth-gauge-waitWidth-contextWidth-8)
	netWidth := total - nameWidth - pathWidth - gauge - waitWidth - contextWidth
	stripe := func(y uint16, name, path, net, wait, saved string, style, ink tui.Style, ratio float64, wake *int64) {
		cell := tui.NewRect(r.X+1, y, r.Width-2, 1)
		put := func(v string, w int, s tui.Style) {
			if w <= 0 {
				return
			}
			slot := takeLeft(&cell, uint16(w))
			tui.PaintLeft(b, slot, tui.StyledLine(deckCell(v, w-1), s))
		}
		put(name, nameWidth, style)
		put(path, pathWidth, style)
		if gauge > 0 {
			slot := takeLeft(&cell, uint16(gauge))
			if peak > 0 {
				if wake != nil {
					a.paintWakeBar(b, slot, *wake, peak)
				}
			} else if ratio >= 0 {
				n := gauge - 2
				m := min(n, int(float64(n)*ratio+.5))
				if ratio > 0 {
					m = max(1, m)
				}
				glyph := cardGlyph{ascii: a.asciiGlyphs}
				tui.PaintLeft(b, slot, tui.LineFromSpans(tui.StyledSpan(strings.Repeat(glyph.pick("━", "="), m), a.role(clistyle.RoleReview)), tui.StyledSpan(strings.Repeat(glyph.pick("─", "-"), n-m), a.role(clistyle.RoleDim))))
			}
		}
		put(net, netWidth, ink)
		put(wait, waitWidth, style)
		put(saved, contextWidth, style)
	}
	title := "MSG → BATCH"
	if pathWidth < 12 {
		title = "MSG → #"
	}
	head := takeTop(&r, 1)
	head.X++
	head.Width -= 2
	a.impactHeading(b, takeLeft(&head, uint16(nameWidth)), "AGENT", orderRoster)
	a.impactHeading(b, takeLeft(&head, uint16(pathWidth)), title, orderMessages)
	if peak > 0 {
		a.impactHeading(b, takeLeft(&head, uint16(gauge)), "−  /  +", orderFewer)
	} else {
		a.impactHeading(b, takeLeft(&head, uint16(gauge)), "GROUPED", orderGrouped)
	}
	a.impactHeading(b, takeLeft(&head, uint16(netWidth)), "WAKES", orderFewer)
	a.impactHeading(b, takeLeft(&head, uint16(waitWidth)), "P50 WAIT", orderDelay)
	a.impactHeading(b, takeLeft(&head, uint16(contextWidth)), "EST. TOK", orderSaved)
	if r.IsEmpty() {
		return
	}
	indices := a.activityVisibleRows()
	if at := slices.Index(indices, a.selectedIndex()); at >= 0 && a.follow {
		a.revealTableRange(PaneRows, at, at+1, r)
	}
	a.showTable(b, PaneRows, r, len(indices), func(body tui.Rect, off int) {
		for y := body.Y; y < body.Bottom() && off < len(indices); y++ {
			at := indices[off]
			off++
			row := rows[at]
			who := []string{row.Target.Identity}
			title := singleLine(row.Title)
			style := text
			if row.Target.Kind == TargetDigestAll {
				who = ids
				title = "All agents"
				style = emphasis
			}
			path, net, wait, saved := "—", "—", "—", "—"
			var wake *int64
			ratio := -1.0
			ink := neutral
			if c, found := report.counts(who); found {
				path = fmt.Sprintf("%d → %d", c.messages, c.batches)
				if !c.complete {
					path += "*"
				}
				if c.messages > 0 {
					ratio = float64(c.messages-c.batches) / float64(c.messages)
				}
				if c.medianMS != nil {
					wait = settledWait(*c.medianMS)
				}
				if c.measured > 0 {
					delta := int64(c.measured) - int64(c.idle)
					if peak > 0 && row.Target.Kind == TargetMember {
						wake = &delta
					}
					net = fmt.Sprintf("%+d", delta)
					if delta > 0 {
						ink = a.role(clistyle.RoleWaiting)
					} else if delta < 0 {
						ink = a.role(clistyle.RoleWorking)
					} else {
						net = "0"
					}
					if !c.complete || c.measured != c.batches {
						net += "*"
					}
				}
			}
			if contextWidth > 0 {
				s := a.activitySavings(who)
				if s.tokens != nil {
					saved = activitySaved(s, SavingsTokens)

				}
			}
			line := tui.NewRect(body.X, y, body.Width, 1)
			active := a.workspace.Selected != nil && row.Target == *a.workspace.Selected
			if active {
				style = style.WithModifier(tui.ModifierBold)
			}
			stripe(y, title, path, net, wait, saved, style, ink, ratio, wake)
			if a.pointerCue == line {
				b.SetStyle(line, a.look.focusStyle())
			}
			if active {
				fill := a.look.wash(clistyle.RoleAccent, 20)
				if !fill.HasBg {
					fill = a.look.selection()
				}
				a.look.tintRow(b, line, fill)
				b.SetString(line.X, y, cardGlyph{ascii: a.asciiGlyphs}.pick("▌", ">"), emphasis)
			}
			a.hits = append(a.hits, boardHit{area: line, kind: hitRow, row: at, target: row.Target})
		}
	})
}

func takeLeft(area *tui.Rect, width uint16) tui.Rect {
	width = min(area.Width, width)
	cell := tui.NewRect(area.X, area.Y, width, area.Height)
	area.X += width
	area.Width -= width
	return cell
}

// These are the rules that actually triggered each delivery, not the
// schedule active now. Unattributed batches must not be assigned to a
// currently visible rule just because its name looks similar.
type deliveryReason struct {
	name string
	n    uint64
}

func (r *settledReport) deliveryReasons(ids []string) ([]deliveryReason, uint64) {
	data, ok := r.counts(ids)
	if !ok || data.batches == 0 {
		return nil, 0
	}
	counts := map[string]uint64{}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		member := r.members[id]
		if len(member.reasons) == 0 {
			counts["Not recorded"] += member.batches
		}
		for key, n := range member.reasons {
			name := "Other"
			switch key {
			case "interval_deadline":
				name = "Interval elapsed"
			case "flush_count":
				name = "Batch full"
			case "auto_cap":
				name = "Auto limit"
			case "auto_idle_point":
				name = "Auto idle"
			case "auto_hold":
				name = "Auto hold"
			case "off":
				name = "Digest off"
			case "unrecorded":
				name = "Not recorded"
			}
			counts[name] += n
		}
	}
	var rows []deliveryReason
	for _, name := range sortedKeys(counts) {
		if counts[name] != 0 {
			rows = append(rows, deliveryReason{name, counts[name]})
		}
	}
	slices.SortStableFunc(rows, func(x, y deliveryReason) int { return int(y.n) - int(x.n) })
	return rows, data.batches
}

func (a *boardApp) paintDeliveryReasons(b *tui.Buffer, table *tui.Rect, r *settledReport) {
	if table.Width < 42 || r == nil || r.stale {
		return
	}
	spare := int(table.Height) - len(a.unorderedActivityRows()) - 3
	if spare < 4 {
		return
	}
	ids := a.activityData.projection.ids
	name := "All agents"
	if t := a.selectedMember(); t != nil {
		ids = []string{t.Identity}
		if m := a.snapshot().Roster.Members[t.Identity]; m != nil {
			name = singleLine(m.Name)
		}
	}
	reasons, total := r.deliveryReasons(ids)
	if total == 0 {
		return
	}
	h := min(spare, len(reasons)+3)
	box := *table
	*table = takeTop(&box, uint16(len(a.unorderedActivityRows())+2))
	takeTop(&box, 1)
	paintSectionRule(b, takeTop(&box, 1), "Delivery triggers  /  "+name, tui.RawLine(a.reportWindow().label()+" actual"), false, a.look)
	count := min(h-2, len(reasons))
	if count < len(reasons) {
		other := total
		for _, c := range reasons[:count-1] {
			other -= c.n
		}
		reasons[count-1] = deliveryReason{"Remaining", other}
	}
	width := min(48, int(box.Width)-32)
	g := cardGlyph{ascii: a.asciiGlyphs}
	muted := a.role(clistyle.RoleMuted)
	for _, item := range reasons[:count] {
		pct := float64(item.n) / float64(total)
		on := max(1, int(pct*float64(width)+.5))
		ink := a.role(clistyle.RoleAccent)
		switch item.name {
		case "Auto limit", "Batch full":
			ink = a.role(clistyle.RoleLink)
		case "Interval elapsed", "Auto hold":
			ink = a.role(clistyle.RoleWaiting)
		case "Auto idle":
			ink = a.role(clistyle.RoleWorking)
		}
		if item.name == "Not recorded" || item.name == "Remaining" {
			ink = muted
		}
		tui.PaintLeft(b, takeTop(&box, 1), tui.LineFromSpans(
			tui.StyledSpan(deckCell(" "+item.name, 20), a.role(clistyle.RoleText)),
			tui.StyledSpan(strings.Repeat(g.pick("━", "="), on), ink),
			tui.StyledSpan(strings.Repeat(g.pick("─", "-"), width-on), a.role(clistyle.RoleDim)),
			tui.StyledSpan(fmt.Sprintf(" %4.0f%%  %d", 100*pct, item.n), ink)))
	}
	if !box.IsEmpty() {
		message := "* partial history    — unknown"
		if box.Width >= 64 {
			message = "Negative wakes = fewer interruptions   ·   * partial   — unknown"
		}
		if a.orch.trialMinutes != 0 {
			message = "Actual triggers only   ·   * partial history"
		}
		tui.PaintLeft(b, takeTop(&box, 1), tui.StyledLine(message, muted))
	}
}

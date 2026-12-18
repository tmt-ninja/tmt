package ops

import (
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Only observations from the requested Digest period belong on this strip.
// The slowest member median is useful for finding outliers. It is never a
// median of the whole group, which would require the individual observations.
func (a *boardApp) paintSavingsTotals(b *tui.Buffer, r tui.Rect, report *settledReport, ids []string, c settledCounts) {
	if r.Height < 5 || r.Width < 56 {
		return
	}
	sum := a.activitySavings(ids)
	type figure struct {
		title, number, detail, command string
		role                           clistyle.Role
	}
	wake := figure{"FEWER WAKES", "", "No measurements", "by-fewer", clistyle.RoleWorking}
	if c.measured > 0 {
		net := int64(c.idle) - int64(c.measured)
		if net < 0 {
			net = -net
			wake.title, wake.role, wake.command = "EXTRA WAKES", clistyle.RoleWaiting, "by-extra"
		} else if net == 0 {
			wake.title, wake.role = "NET CHANGE", clistyle.RoleText
		}
		wake.number = liveCompact(uint64(net))
		wake.detail = fmt.Sprintf("%s idle → %s wakes", liveCompact(c.idle), liveCompact(c.measured))
		if r.Width < 112 {
			wake.detail = fmt.Sprintf("%s → %s wakes", liveCompact(c.idle), liveCompact(c.measured))
		}
		if !c.complete || c.measured != c.batches {
			wake.detail = "Partial · " + wake.detail
		}
	} else if report == nil {
		wake.detail = "Awaiting report"
	} else if report.stale {
		wake.detail = "Read failed"
	}
	saved := figure{"EST. TOK SAVED", "", "Not estimated", "by-saved", clistyle.RoleAccent}
	if sum.tokens != nil {
		saved.number = liveCompact(*sum.tokens)
		if r.Width < 112 {
			saved.number = strings.ReplaceAll(sourceTokens(*sum.tokens), "B", "G")
		}
		saved.detail = fmt.Sprintf("%d/%d agents", sum.included, sum.total)
		if pct, _, _ := savingsValue(sum, SavingsPercent); pct != nil && sum.percent.included == sum.total {
			saved.detail = *pct + " avoided"
		}
	}
	usd := figure{"EST. USD", "", "Not priced", "total-estimate", clistyle.RoleLink}
	if sum.cost.value != nil {
		usd.number = strings.TrimPrefix(strings.TrimPrefix(usdCompact(*sum.cost.value), "≈"), "$")
		usd.detail = "At list price"
		if sum.cost.included != sum.total {
			usd.detail = fmt.Sprintf("List · %d/%d agents", sum.cost.included, sum.total)
		}
	} else if sum.cost.conflict {
		usd.detail = "Prices differ"
	}
	slow := figure{"MAX P50 · SEC", "", "No wait data", "by-delay", clistyle.RoleWaiting}
	var ms *uint64
	if report != nil && !report.stale {
		for _, id := range ids {
			v := report.members[id]
			if v.medianMS == nil || ms != nil && *v.medianMS <= *ms {
				continue
			}
			ms = v.medianMS
			slow.detail = "Agent wait"
			if m := a.snapshot().Roster.Members[id]; m != nil {
				slow.detail = singleLine(m.Name)
			}
			if !v.complete {
				slow.detail = "Partial · " + slow.detail
			}
		}
		if ms != nil {
			slow.number = fmt.Sprintf("%.1f", float64(*ms)/1e3)
			if *ms >= 100000 {
				slow.title = "MAX P50 · MIN"
				slow.number = fmt.Sprintf("%.1f", float64(*ms)/60000)
			}
			if *ms < 1000 {
				slow.title = "MAX P50 · MS"
				slow.number = liveCompact(*ms)
			}
		}
	}
	figs := []figure{wake, saved, usd, slow}
	if r.Width < 75 {
		figs = []figure{wake, saved, slow}
	}
	if r.Width >= 112 {
		grouped := figure{"FEWER DELIVERIES", "", "No deliveries", "by-grouped", clistyle.RoleReview}
		if c.messages > 0 {
			grouped.number = liveCompact(c.messages - c.batches)
			grouped.detail = fmt.Sprintf("%s msg → %s batches", liveCompact(c.messages), liveCompact(c.batches))
			if r.Width < 135 {
				grouped.detail = fmt.Sprintf("%s → %s sent", liveCompact(c.messages), liveCompact(c.batches))
			}
			if !c.complete {
				grouped.detail = "Partial · " + grouped.detail
			}
		}
		figs = slices.Insert(figs, 1, grouped)
	}
	for i, v := range figs {
		if i > 0 {
			takeLeft(&r, 1)
		}
		box := takeLeft(&r, (r.Width-uint16(len(figs)-i-1))/uint16(len(figs)-i))
		area := box
		a.orch.addHit(box, orchControl{kind: controlDispatch, command: v.command})
		hover := a.pointerCue == box
		if v.number == "" {
			v.role = clistyle.RoleMuted
		}
		ink := a.role(v.role).WithModifier(tui.ModifierBold)
		if i == 0 && box.Width >= 20 {
			v.title += " / " + a.reportWindow().label()
		}
		pad := uint16(1)
		if area.Width >= 26 {
			pad++
		}
		takeLeft(&area, pad)
		area.Width--
		text := func(line tui.Rect, label string, style tui.Style) {
			tui.PaintLeft(b, line, tui.StyledLine(deckCell(label, int(line.Width)), style))
		}
		text(takeTop(&area, 1), v.title, ink)
		num := takeTop(&area, 3)
		if v.number == "" {
			v.number = "—"
		}
		if a.asciiGlyphs || len(v.number)*4-2*strings.Count(v.number, ".") > int(num.Width) || strings.Trim(v.number, "0123456789.MGk") != "" {
			text(matrixRow(num, 1), v.number, ink)
		} else {
			paintLiveNumber(b, num, v.number, a.role(v.role))
		}
		text(area, v.detail, a.role(clistyle.RoleText))
		mix := 8
		if hover {
			mix = 20
		}
		b.SetStyle(box, a.look.wash(v.role, mix))
	}
}

// The two sides share a zero and a scale. Arrival coverage controls whether
// a row has a position at all. Do not turn an unmeasured agent into a zero.
func (a *boardApp) paintWakeBalance(b *tui.Buffer, r tui.Rect, report *settledReport) {
	if r.Height < 6 || r.Width < 48 || report == nil || report.stale {
		return
	}
	type contribution struct {
		at  int
		net int64
		c   settledCounts
	}
	rows := a.rows()
	var list []contribution
	var peak, fewer, extra int64
	var wins, losses, flat, unknown int
	partial := false
	for _, at := range a.unorderedActivityRows() {
		m := rows[at]
		if m.Target.Kind != TargetMember {
			continue
		}
		c := report.members[m.Target.Identity]
		if c.measured == 0 {
			unknown++
			continue
		}
		n := int64(c.measured) - int64(c.idle)
		if n > 0 {
			extra += n
			losses++
		} else if n < 0 {
			fewer -= n
			wins++
		} else {
			flat++
		}
		peak = max(peak, n, -n)
		list = append(list, contribution{at, n, c})
		partial = partial || !c.complete || c.measured < c.batches
	}
	if len(list) == 0 {
		return
	}
	slices.SortStableFunc(list, func(x, y contribution) int {
		if x.net < y.net {
			return -1
		}
		if x.net > y.net {
			return 1
		}
		return 0
	})
	muted, good, bad := a.role(clistyle.RoleMuted), a.role(clistyle.RoleWorking), a.role(clistyle.RoleWaiting)
	strong := a.role(clistyle.RoleText).WithModifier(tui.ModifierBold)
	g := cardGlyph{ascii: a.asciiGlyphs}
	scale := fmt.Sprintf("%d agents", len(list))
	if partial || unknown > 0 {
		scale += " · partial"
	}
	takeTop(&r, 1)
	heading := takeTop(&r, 1)
	mix := []tui.Span{tui.StyledSpan(fmt.Sprintf(" %d fewer", fewer), good), tui.StyledSpan("  −  ", muted), tui.StyledSpan(fmt.Sprintf("%d extra", extra), bad), tui.StyledSpan(fmt.Sprintf("  =  %d net avoided", fewer-extra), strong)}
	if extra > fewer {
		mix[3] = tui.StyledSpan(fmt.Sprintf("  =  %d net extra", extra-fewer), strong)
	}
	tui.PaintLeft(b, takeTop(&r, 1), tui.LineFromSpans(ellipsizedSpans(mix, int(r.Width))...))
	if r.Height >= 8 && int(r.Height) >= min(len(list), 6)+4 {
		line := takeTop(&r, 1)
		den := len(list) + unknown
		offset := 0
		for _, x := range []struct {
			n    int
			ink  tui.Style
			mark string
		}{{wins, good, "━"}, {flat, muted, "━"}, {losses, bad, "━"}, {unknown, a.role(clistyle.RoleDim), "┄"}} {
			end := (offset + x.n) * (int(r.Width) - 2) / den
			start := offset * (int(r.Width) - 2) / den
			b.SetString(r.X+1+uint16(start), line.Y, strings.Repeat(g.pick(x.mark, "-"), end-start), x.ink)
			offset += x.n
		}
		title := fmt.Sprintf(" %d fewer  ·  %d even  ·  %d extra  ·  %d unknown", wins, flat, losses, unknown)
		if r.Width >= 60 {
			title = " Agents    " + title
		}
		a.deckText(b, takeTop(&r, 1), title, clistyle.RoleMuted)
		if int(r.Height) > len(list)+3 {
			takeTop(&r, 1)
		}
	}
	nameW := min(28, max(12, int(r.Width)/3))
	half := (int(r.Width) - nameW - 21) / 2
	base := r.X + uint16(nameW+half)
	head := takeTop(&r, 1)
	b.SetString(r.X+1, head.Y, "AGENT", muted)
	b.SetString(base-5, head.Y, "FEWER", good)
	b.SetString(base+1, head.Y, "EXTRA", bad)
	b.SetString(r.Right()-17, head.Y, "WAKES   P50 WAIT", muted)
	offset := 0
	if len(list) > int(r.Height) {
		i := slices.IndexFunc(list, func(e contribution) bool { return e.at == a.selectedIndex() })
		offset = min(len(list)-int(r.Height), max(0, i-int(r.Height)/2))
	}
	if len(list) > int(r.Height) {
		scale = fmt.Sprintf("%d–%d / %s", offset+1, offset+int(r.Height), scale)
	}
	paintSectionRule(b, heading, "Wake balance", tui.RawLine(scale), false, a.look)
	for _, e := range list[offset:] {
		if r.IsEmpty() {
			break
		}
		line := takeTop(&r, 1)
		row := rows[e.at]
		style := a.role(clistyle.RoleText)
		hue := muted
		n := e.net
		if n < 0 {
			hue = good
		} else if n > 0 {
			hue = bad
		}
		if e.at == a.selectedIndex() {
			style = strong
		}
		b.SetString(line.X+1, line.Y, deckCell(singleLine(row.Title), nameW-2), style)
		a.paintWakeBar(b, tui.NewRect(base-uint16(half), line.Y, uint16(half*2+2), 1), e.net, peak)
		change := fmt.Sprintf("%+d", e.net)
		if e.net == 0 {
			change = "0"
		}
		if !e.c.complete || e.c.measured != e.c.batches {
			change += "*"
		}
		b.SetString(line.Right()-17, line.Y, deckCell(change, 7), hue)
		if ms := e.c.medianMS; ms != nil {
			b.SetString(line.Right()-9, line.Y, deckCell(settledWait(*ms), 9), style)
		}
		if a.pointerCue == line {
			b.SetStyle(line, a.look.focusStyle())
		}
		if e.at == a.selectedIndex() {
			a.look.tintRow(b, line, a.look.wash(clistyle.RoleAccent, 19))
			b.SetString(line.X, line.Y, g.pick("▌", ">"), strong)
		}
		a.hits = append(a.hits, boardHit{area: line, kind: hitRow, row: e.at, target: row.Target})
	}
}

func (a *boardApp) paintCompression(b *tui.Buffer, r tui.Rect, c settledCounts) {
	if r.Width < 52 || r.IsEmpty() || c.messages == 0 {
		return
	}
	pct := float64(c.messages-c.batches) / float64(c.messages)
	g := cardGlyph{ascii: a.asciiGlyphs}
	left := fmt.Sprintf("  %d messages → %d deliveries  ", c.messages, c.batches)
	right := fmt.Sprintf("  %.1f%% fewer deliveries  ", 100*pct)
	if !c.complete {
		right += "· partial  "
	}
	n := int(r.Width) - clistyle.DisplayWidth(left) - len([]rune(right))
	if n < 6 {
		a.deckText(b, r, left+right, clistyle.RoleText)
		return
	}
	on := int(pct*float64(n) + .5)
	if pct > 0 {
		on = max(1, on)
	}
	if pct < 1 {
		on = min(n-1, on)
	}
	ink := a.role(clistyle.RoleReview)
	tui.PaintLeft(b, r, tui.LineFromSpans(
		tui.StyledSpan(left, a.role(clistyle.RoleText)),
		tui.StyledSpan(strings.Repeat(g.pick("━", "="), on), ink),
		tui.StyledSpan(strings.Repeat(g.pick("─", "-"), n-on), a.role(clistyle.RoleDim)),
		tui.StyledSpan(right, ink.WithModifier(tui.ModifierBold))))
}

// Render a breakdown of projected input, independent of actual wake history.
// The strips encode observed shares, never a synthetic time series.
func (a *boardApp) paintContribution(b *tui.Buffer, table *tui.Rect, report *settledReport) {
	indices := a.unorderedActivityRows()
	if table.Width < 52 || int(table.Height) < len(indices)+10 {
		return
	}
	rows := a.rows()
	ids := a.activityData.projection.ids
	spare := int(table.Height) - len(indices) - 3
	who := ids
	if m := a.selectedMember(); m != nil {
		who = []string{m.Identity}
	}
	if _, total := report.deliveryReasons(who); total > 0 {
		spare -= min(8, spare)
	}
	if spare < 6 {
		return
	}
	sum := a.activitySavings(ids)
	if sum.tokens == nil || *sum.tokens == 0 {
		return
	}
	type contributor struct {
		index int
		tok   uint64
		usd   string
	}
	var bars []contributor
	for _, i := range indices {
		target := rows[i].Target
		if target.Kind != TargetMember {
			continue
		}
		s := a.activitySavings([]string{target.Identity})
		if s.tokens != nil && *s.tokens > 0 {
			bars = append(bars, contributor{i, *s.tokens, activitySaved(s, SavingsCost)})
		}
	}
	if len(bars) == 0 {
		return
	}
	slices.SortStableFunc(bars, func(a, b contributor) int { return int(b.tok) - int(a.tok) })
	height := min(spare, 3+min(len(bars), 12))
	box := *table
	*table = takeTop(&box, table.Height-uint16(height))
	takeTop(&box, 1)
	g := cardGlyph{ascii: a.asciiGlyphs}
	title := "Estimated input avoided"
	tail := fmt.Sprintf("%d/%d agents · %s", sum.included, sum.total, a.reportWindow().label())
	paintSectionRule(b, takeTop(&box, 1), title, tui.RawLine(tail), false, a.look)
	nameWidth := min(25, int(box.Width)/3)
	width := int(box.Width) - nameWidth - 28
	head := takeTop(&box, 1)
	muted := a.role(clistyle.RoleMuted)
	b.SetString(head.X+1, head.Y, "AGENT", muted)
	b.SetString(head.X+uint16(nameWidth), head.Y, "SHARE", muted)
	b.SetString(head.Right()-25, head.Y, "   %    TOK       LIST", muted)
	maxRows := int(box.Height)
	rest := uint64(0)
	for i, item := range bars {
		if i >= maxRows-1 && len(bars) > maxRows {
			for _, v := range bars[i:] {
				rest += v.tok
			}
			item = contributor{-1, rest, ""}
		}
		line := takeTop(&box, 1)
		name := "Remaining"
		style := a.role(clistyle.RoleText)
		if item.index >= 0 {
			name = singleLine(rows[item.index].Title)
			if item.index == a.selectedIndex() {
				style = style.WithModifier(tui.ModifierBold)
			}
		}
		frac := float64(item.tok) / float64(*sum.tokens)
		percent := fmt.Sprintf("%4.0f%%", frac*100)
		if frac < 0.005 {
			percent = "  <1%"
		}
		on := min(width, max(1, int(frac*float64(width)+0.5)))
		ink := a.role(clistyle.RoleAccent)
		if item.index < 0 {
			ink = muted
		}
		tui.PaintLeft(b, line, tui.LineFromSpans(
			tui.StyledSpan(deckCell(" "+name, nameWidth), style),
			tui.StyledSpan(strings.Repeat(g.pick("█", "#"), on), ink),
			tui.StyledSpan(strings.Repeat(g.pick("─", "-"), width-on), a.role(clistyle.RoleDim)),
			tui.StyledSpan("   "+percent+"   ", muted),
			tui.StyledSpan(deckCell(sourceTokens(item.tok), 10), ink),
			tui.StyledSpan(deckCell(item.usd, 7), a.role(clistyle.RoleLink))))
		if item.index < 0 {
			break
		}
		if line == a.pointerCue {
			b.SetStyle(line, a.look.focusStyle())
		}
		if item.index == a.selectedIndex() {
			a.look.tintRow(b, line, a.look.wash(clistyle.RoleAccent, 19))
			b.SetString(line.X, line.Y, g.pick("▌", ">"), style)
		}
		a.hits = append(a.hits, boardHit{area: line, kind: hitRow, row: item.index, target: rows[item.index].Target})
	}
}

func (a *boardApp) paintWakeBar(b *tui.Buffer, r tui.Rect, net, peak int64) {
	if r.IsEmpty() || r.Width < 4 {
		return
	}
	g := cardGlyph{ascii: a.asciiGlyphs}
	half := (r.Width - 2) / 2
	x := r.X + half
	if net == 0 || peak == 0 {
		b.SetString(x, r.Y, g.pick("◆", "="), a.role(clistyle.RoleMuted))
		return
	}
	b.SetString(x, r.Y, g.pick("│", "|"), a.role(clistyle.RoleMuted))
	n := max(net, -net)
	width := min(half, max(1, uint16(float64(n)*float64(half)/float64(peak)+.5)))
	from, role := x+1, clistyle.RoleWaiting
	if net < 0 {
		from, role = x-width, clistyle.RoleWorking
	}
	b.SetString(from, r.Y, strings.Repeat(g.pick("█", "#"), int(width)), a.role(role))
}

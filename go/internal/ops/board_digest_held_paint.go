package ops

import (
	"fmt"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func (a *boardApp) hoverHeld(at tui.Position) {
	a.digest.hover = nil
	if a.modalOpen() || a.input != nil || a.searching {
		return
	}
	for _, cell := range a.digest.cells {
		if cell.area.Contains(at) {
			a.digest.hover = &cell.target
			return
		}
	}
}

func (a *boardApp) heldTime(ms uint64) string {
	return time.UnixMilli(int64(ms)).In(a.zone()).Format("15:04")
}

func (a *boardApp) heldHoverHint() string {
	if a.digest.hover == nil {
		return ""
	}
	for _, cell := range a.digest.painting {
		if cell.target != *a.digest.hover {
			continue
		}
		m, fresh := a.heldStatus(cell.target)
		if !fresh {
			return "Click to view " + cell.name + "'s held messages · Digest status unavailable"
		}
		text := fmt.Sprintf("Click to view %d held for %s", *m.heldCount, cell.name)
		if m.oldestHeldAgeMS != nil && m.statsObservedAtMS != nil {
			age := *m.oldestHeldAgeMS
			age += min(^uint64(0)-age, satSub64(a.nowMS, *m.statsObservedAtMS))
			a.clock.since(a.nowMS, a.nowMS-min(age, a.nowMS), ageUnit(age))
			text += " · oldest " + requestAge(age, 0) + " ago"
		}
		if m.nextSendAtMS != nil {
			text += " · batch due " + a.heldTime(*m.nextSendAtMS)
		}
		if !a.heldOffline(cell.target) && m.delivery.state == "unknown" {
			text += " · delivery unknown: " + a.heldUnknown(m.delivery)
		}
		return text
	}
	return ""
}

// heldUnknown is why nobody can say when the held messages go out.
func (a *boardApp) heldUnknown(d digestDelivery) string {
	if d.reason != "no_tick" {
		return "missing data"
	}
	if status, _, ok := a.labels.digest(); ok && status.tick != nil && status.tick.lastAtMS != nil {
		at := *status.tick.lastAtMS
		a.clock.since(a.nowMS, at, 60000)
		return fmt.Sprintf("no Digest tick for %d min", satSub64(a.nowMS, at)/60000)
	}
	return "no Digest tick recorded"
}

func heldInterval(ms uint64) string {
	switch {
	case ms >= 86400000:
		return fmt.Sprintf("%d d", ms/86400000)
	case ms >= 3600000:
		return fmt.Sprintf("%d h", ms/3600000)
	case ms >= 60000:
		return fmt.Sprintf("%d min", ms/60000)
	case ms >= 1000:
		return fmt.Sprintf("%d s", ms/1000)
	default:
		return "under 1 s"
	}
}

// Preserve custom intervals such as 90s rather than rounding the threshold down.
func heldLimit(ms uint64) string {
	if ms%60000 != 0 {
		return fmt.Sprintf("%ds", ms/1000)
	}
	if ms%3600000 != 0 {
		return fmt.Sprintf("%dm", ms/60000)
	}
	return requestAge(ms, 0)
}

func (a *boardApp) heldPolicy(p *heldPanel) (string, string, clistyle.Role) {
	status, stale, ok := a.labels.digest()
	if !ok {
		return " Digest status unavailable", "", clistyle.RoleWaiting
	}
	m, found := status.members[p.target.Identity]
	if !found {
		return " Digest status unavailable", "", clistyle.RoleWaiting
	}
	mode, source := "auto", "default"
	if m.memberSetting {
		source = "member setting"
	}
	if m.mode == digestOff {
		mode = "off"
	} else if m.mode == digestInterval && m.intervalMS != nil {
		mode = "batch " + heldInterval(*m.intervalMS)
	}
	policy := " ◷ " + mode + " ← " + source
	if r := p.receiving; r != nil {
		policy = " ◷ " + r.mode + " ← " + r.source
		if r.mode == "hold all" || r.mode == "urgent only" {
			if r.nextChange != nil {
				policy += " · changes " + a.heldTime(*r.nextChange)
			}
		} else if m.nextEligibleAtMS != nil {
			policy += " · eligible " + a.heldTime(*m.nextEligibleAtMS)
		} else if m.nextSendAtMS != nil {
			policy += " · eligible " + a.heldTime(*m.nextSendAtMS)
		}
	} else if m.nextSendAtMS != nil {
		policy += " · due " + a.heldTime(*m.nextSendAtMS)
	}
	switch {
	case p.reloading:
		return policy, " Refreshing held messages…", clistyle.RoleWaiting
	case p.busy && len(p.page.items) > 0:
		return policy, " Offering delivery…", clistyle.RoleWaiting
	case stale || m.heldCount == nil:
		if m.heldCount != nil && m.statsObservedAtMS != nil {
			return policy, fmt.Sprintf(" Digest unreadable · %d held at %s", *m.heldCount, a.heldTime(*m.statsObservedAtMS)), clistyle.RoleWaiting
		}
		return policy, " Digest status unavailable", clistyle.RoleWaiting
	case status.global != nil && !status.global.enabled:
		return policy, " Digest off · existing holds remain", clistyle.RoleWaiting
	}
	offline := a.heldOffline(p.target)
	mark, role := a.heldMark(offline, m.delivery)
	d := m.delivery
	switch {
	case offline:
		return policy, " " + mark + " Waiting: agent is offline.", role
	case d.state == "late":
		elapsed := satSub64(a.nowMS, d.since)
		a.clock.since(a.nowMS, d.since, min(ageUnit(elapsed), 60000))
		duration := requestAge(elapsed, 0)
		if elapsed >= 3600000 {
			duration = limitDuration(elapsed, true)
		}
		return policy, fmt.Sprintf(" ! Late: failing for %s, limit %s. %s.", duration, heldLimit(d.limit), d.explanation()), role
	case d.state == "unknown":
		return policy, " " + mark + " Delivery unknown: " + a.heldUnknown(d) + ".", role
	}
	return policy, "", role
}

// Each bin counts actual pending requests by arrival. Equal times share
// the rightmost bin. The sender names themselves are not stable ids.
func (a *boardApp) paintHeldArrivals(b *tui.Buffer, r tui.Rect, p *heldPanel) {
	items := p.page.items
	oldest := items[0].at
	for _, item := range items[1:] {
		oldest = min(oldest, item.at)
	}
	age := max(uint64(1), satSub(a.nowMS, oldest))
	label := "  Oldest " + a.clock.age(a.nowMS, oldest)
	if p.page.more {
		label = "  Oldest shown " + a.clock.age(a.nowMS, oldest)
	}
	tail := "  now  "
	n := int(r.Width) - clistyle.DisplayWidth(label) - len(tail) - 2
	muted := a.role(clistyle.RoleMuted)
	if n < 8 {
		tui.PaintLeft(b, r, tui.StyledLine(label, muted))
		return
	}
	n = min(n, 42)
	bins := make([]int, n)
	peak, selected := 1, 0
	positions := make([]int, len(items))
	for i, item := range items {
		idx := n - 1 - int(float64(n-1)*float64(satSub(a.nowMS, item.at))/float64(age))
		bins[idx]++
		positions[i] = idx
		peak = max(peak, bins[idx])
		if i == p.selected {
			selected = idx
		}
	}
	for _, pos := range positions {
		p.arrivals = append(p.arrivals, tui.NewRect(r.X+uint16(clistyle.DisplayWidth(label)+2+pos), r.Y, 1, 1))
	}
	glyphs := []rune("▁▂▃▄▅▆▇█")
	dim, bar := a.role(clistyle.RoleDim), a.role(clistyle.RoleWaiting)
	var spans []tui.Span
	spans = append(spans, tui.StyledSpan(label+"  ", muted))
	for i, count := range bins {
		glyph, ink := "─", dim
		if a.asciiGlyphs {
			glyph = "-"
		}
		if count > 0 {
			glyph, ink = string(glyphs[(count*8-1)/peak]), bar
			if peak == 1 {
				glyph = "▪"
			}
			if a.asciiGlyphs {
				glyph = "+"
			}
			if i == selected {
				glyph = "◆"
				ink = a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold | tui.ModifierUnderlined)
				if a.asciiGlyphs {
					glyph = "*"
				}
			}
		}
		if a.pointerCue.Y == r.Y && a.pointerCue.Width == 1 && int(a.pointerCue.X-r.X) == clistyle.DisplayWidth(label)+2+i {
			ink = a.look.focusStyle()
		}
		spans = append(spans, tui.StyledSpan(glyph, ink))
	}
	spans = append(spans, tui.StyledSpan(tail, muted))
	tui.PaintLeft(b, r, tui.LineFromSpans(spans...))
}

// The queue has its own fixed reading surface. A roster refresh or scroll
// must not move a delivery button out from under the pointer.
func (a *boardApp) paintHeld(buffer *tui.Buffer, body tui.Rect) {
	p := a.digest.held
	n := len(p.page.items)
	// Keep a preview even for a single message and anchor the footer
	// as the queue drains. The viewport may still shrink on resize.
	p.height = max(p.height, uint16(14+min(n, 12)))
	w, h := min(body.Width, 90), min(body.Height, p.height)
	area := tui.NewRect(body.X+(body.Width-w)/2, body.Y+(body.Height-h)/2, w, h)
	if pane := a.conversation.pane; a.tab == TabAgents && pane != nil && pane.X > body.X && pane.Width >= 56 && pane.Height >= 14 {
		bounds := pane.Intersect(body)
		w, h = bounds.Width, min(bounds.Height, p.height)
		area = tui.NewRect(bounds.X, bounds.Y, w, h)
	}
	p.areas = tui.ModalAreas{Outer: area}
	p.controls = nil
	p.arrivals = p.arrivals[:0]
	if w < 6 || h < 5 {
		return
	}
	text, muted, accent := a.role(clistyle.RoleText), a.role(clistyle.RoleMuted), a.role(clistyle.RoleAccent)
	warm := a.role(clistyle.RoleWaiting)
	bg := a.look.wash(clistyle.RoleAccent, 4)
	buffer.Clear(area)
	outline := tui.Outline{Border: accent}
	outline.PaintRounded(area, buffer)
	inner := outline.Inner(area)
	if w >= 38 {
		inner = inner.Inner(1, 0)
	}
	row := func(y uint16) tui.Rect { return tui.NewRect(inner.X, y, inner.Width, 1) }
	label := "Held"
	if p.page.problem == "" && (!p.busy || n > 0) {
		count := itoa(n)
		if p.page.more {
			count += "+"
		}
		label = count + " held"
	}
	icon := cardGlyph{ascii: a.asciiGlyphs}
	title := tui.LineFromSpans(tui.StyledSpan(" "+icon.pick("◷", "~")+" "+label+" ", warm.WithModifier(tui.ModifierBold)), tui.StyledSpan(" / "+singleLine(p.name)+" ", text.WithModifier(tui.ModifierBold)))
	tui.PaintLeft(buffer, row(area.Y), title)
	first := inner.Y
	policy, state, stateRole := a.heldPolicy(p)
	if inner.Height >= 13 {
		source := "Receiving policy"
		paintSectionRule(buffer, row(first), source, tui.RawLine("Digest"), false, a.look)
		first++
	}
	tui.PaintLeft(buffer, row(first), tui.StyledLine(fit(policy, int(inner.Width)), muted))
	first++
	footer := row(inner.Bottom() - 1)
	if state != "" && first+1 < footer.Y {
		tui.PaintLeft(buffer, row(first), tui.StyledLine(strings.TrimRight(fit(state, int(inner.Width)), " "), a.role(stateRole)))
		first++
	}
	if n > 0 && footer.Y-first >= 9 && inner.Width >= 39 {
		a.paintHeldArrivals(buffer, row(first), p)
		first++
		if footer.Y-first >= 11 {
			first++
		}
	}
	wide := inner.Width >= 39
	senderWidth := min(int(inner.Width)/3, 18)
	if wide && n > 0 && footer.Y-first >= 4 {
		tui.PaintLeft(buffer, row(first), tui.StyledLine("   "+fit("FROM", senderWidth)+"  MESSAGE", muted))
		tui.PaintRight(buffer, row(first), tui.StyledLine(" AGE ", muted))
		first++
	}
	end := footer.Y
	preview := n > 0 && end-first >= 6 && wide
	if preview {
		room := int(end - first)
		end -= uint16(min(7, max(5, room-min(n, 12))))
	}
	p.areas.Footer = footer
	p.areas.Content = tui.NewRect(inner.X, first, inner.Width, end-first)
	visible := min(n, int(p.areas.Content.Height))
	p.offset = min(n-visible, max(min(p.offset, p.selected), p.selected+1-visible))
	for i := 0; i < visible; i++ {
		index := p.offset + i
		item := p.page.items[index]
		r := row(first + uint16(i))
		age := a.clock.age(a.nowMS, item.at)
		style := text
		marker := "   "
		if index == p.selected {
			style = a.look.selection().WithModifier(tui.ModifierBold)
			marker = " › "
		}
		content := singleLine(item.sender) + "  " + singleLine(item.preview)
		if wide {
			content = fit(singleLine(item.sender), senderWidth) + "  " + singleLine(item.preview)
		}
		line := tui.StyledLine(fit(marker+content, int(r.Width)), style)
		if wide {
			room := max(int(r.Width)-11, 0)
			who := muted
			if index == p.selected {
				who = style
			}
			line = tui.LineFromSpans(tui.StyledSpan(fit(marker+content, room), style), tui.StyledSpan(" "+tui.FitLine(age, 9, tui.TruncateFlow(), clistyle.AlignRight)+" ", who))
		}
		tui.PaintLeft(buffer, r, line)
		if index != p.selected {
			buffer.SetStyle(tui.NewRect(r.X, r.Y, min(uint16(senderWidth+3), r.Width), 1), accent)
		}
	}
	if preview {
		item := p.page.items[p.selected]
		head := " " + singleLine(item.sender) + "  " + icon.pick("→", "->") + "  " + singleLine(p.name) + "  ·  " + a.heldTime(item.at)
		place := fmt.Sprintf(" %d / %d ", p.selected+1, n)
		if p.page.more {
			place = place[:len(place)-1] + "+ "
		}
		tui.PaintLeft(buffer, row(end+1), tui.StyledLine(fit(head, int(inner.Width)-len(place)), accent.WithModifier(tui.ModifierBold)))
		tui.PaintRight(buffer, row(end+1), tui.StyledLine(place, muted))
		rows := int(footer.Y-end) - 2
		lines := noteWrap(singleLine(item.preview), int(inner.Width)-4)
		for i, line := range lines[:min(len(lines), rows)] {
			if i == rows-1 && len(lines) > rows {
				line = strings.TrimSpace(fit(line, int(inner.Width)-4)) + "…"
			}
			tui.PaintLeft(buffer, row(end+2+uint16(i)), tui.StyledLine("  "+line, text))
		}
		box := tui.NewRect(inner.X, end+1, inner.Width, uint16(1+rows))
		buffer.SetStyle(box, bg)
		for y := end + 2; y < box.Bottom(); y++ {
			buffer.SetString(inner.X, y, icon.pick("▏", "|"), accent.Patch(bg))
		}
	}
	if n == 0 && first < footer.Y {
		label := " No unclaimed held messages remain."
		style := a.role(clistyle.RoleWorking)
		switch {
		case p.busy:
			label, style = " Reading held messages…", muted
		case p.page.problem != "":
			label, style = " Cannot read held messages: "+singleLine(p.page.problem), a.role(clistyle.RoleBlocked)
		case p.page.more:
			label, style = " More held messages exist beyond this preview.", muted
		}
		for i, line := range noteWrap(label, int(inner.Width)) {
			if first+uint16(i) >= footer.Y {
				break
			}
			tui.PaintLeft(buffer, row(first+uint16(i)), tui.StyledLine(line, style))
		}
	}
	var chips []tui.ChipSpec
	add := func(label string, key tui.KeyCode, style tui.Style) {
		chips = append(chips, tui.ChipSpec{Label: label, Style: style})
		p.controls = append(p.controls, heldControl{key: key})
	}
	add("⏎ Talk", tui.KeyCode{Kind: tui.KeyEnter}, a.look.keycap(false))
	if a.canDeliverHeld(p) {
		if n > 0 {
			add("s Send", tui.CharKey('s'), roleChip("", clistyle.RoleAccent, a.look).Style)
		}
		if n > 0 || p.page.more {
			add("S Send all", tui.CharKey('S'), warm.Patch(a.look.wash(clistyle.RoleWaiting, 17)))
		}
	}
	if !p.busy && a.digestPanels().Shown(DigestList) && footer.Width >= 52 {
		add("d Delivery", tui.CharKey('d'), a.look.keycap(false))
	}
	if !p.busy && (footer.Width >= 64 || !a.canDeliverHeld(p)) {
		add("r Refresh", tui.CharKey('r'), a.look.keycap(false))
	}
	closeText := "Esc Close"
	if footer.Width < 65 {
		closeText = "Esc"
	}
	add(closeText, tui.KeyCode{Kind: tui.KeyEsc}, a.look.keycap(false))
	used := footer.X
	for i, hit := range tui.PaintChips(buffer, footer, chips, clistyle.AlignLeft) {
		if hit != nil {
			p.controls[i].area = *hit
			if a.pointerCue == *hit || p.pressed != nil && p.pressed.control == p.controls[i] {
				buffer.SetStyle(*hit, a.look.focusStyle())
			}
			used = hit.Right()
		}
	}
	if n > 1 && satSub16(footer.Right(), used) > 11 {
		tui.PaintRight(buffer, footer, tui.StyledLine("↑↓ browse ", muted))
	}
}

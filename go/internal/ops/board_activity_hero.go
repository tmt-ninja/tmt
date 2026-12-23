package ops

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Keep a partial valuation distinct from a team-wide zero.
func activityPrice(sum savingsSummary) (string, string, clistyle.Role) {
	if sum.cost.conflict {
		return "Unavailable", "Prices differ between agents", clistyle.RoleDim
	}
	if sum.tokens != nil && sum.unpricedTokens > 0 {
		detail := liveCompact(sum.unpricedTokens) + " tokens unpriced"
		if sum.cost.value == nil || *sum.cost.value == 0 {
			return "Unavailable", detail, clistyle.RoleMuted
		}
		return usdCompact(*sum.cost.value) + " partial", detail, clistyle.RoleWorking
	}
	if sum.cost.value == nil {
		return "Unavailable", "No estimate yet", clistyle.RoleDim
	}
	if sum.cost.included < sum.total {
		detail := fmt.Sprintf("%d of %d agents priced", sum.cost.included, sum.total)
		if *sum.cost.value == 0 {
			return "Unavailable", detail, clistyle.RoleMuted
		}
		return usdCompact(*sum.cost.value) + " partial", detail, clistyle.RoleWorking
	}
	return usdCompact(*sum.cost.value), "List price estimate", clistyle.RoleWorking
}

const (
	heroTall  = 7
	heroShort = 6
)

// heroHeight is the rows the head takes, or zero for the row of tiles.
func (a *boardApp) heroHeight(area tui.Rect) uint16 {
	policy := a.digestPanels()
	switch {
	case !policy.Shown(DigestChart) || !policy.Shown(DigestList) || area.Width < 84:
		return 0
	case a.screen.Height >= 44 && area.Width >= 120:
		return heroTall
	case a.screen.Height >= 34:
		return heroShort
	}
	return 0
}

func (a *boardApp) paintActivityHero(b *tui.Buffer, r tui.Rect) {
	ids := a.activityData.projection.ids
	report := a.labels.settledReport(a.reportWindow())
	counts, ok := report.counts(ids)
	sum := a.activitySavings(ids)
	period := strings.ToUpper(a.reportWindow().label())
	muted, dim := a.role(clistyle.RoleMuted), a.role(clistyle.RoleDim)
	bold := func(role clistyle.Role) tui.Style { return a.role(role).WithModifier(tui.ModifierBold) }

	cell := func(width uint16, label, page string, role clistyle.Role) tui.Rect {
		box := takeLeft(&r, width)
		takeLeft(&r, 1)
		a.orch.addHit(box, orchControl{kind: controlDispatch, command: page})
		mix := 8
		if page == "Savings" {
			mix = 14
		}
		if box == a.pointerCue {
			mix = 25
		}
		b.SetStyle(box, a.look.wash(role, mix))
		b.SetStyle(matrixRow(box, 0), a.look.wash(role, mix+10))
		b.SetString(box.X, box.Y, cardGlyph{ascii: a.asciiGlyphs}.pick("▌", "|"), bold(role))
		takeLeft(&box, 1)
		box.Width--
		b.SetString(box.X, box.Y, fitCaption(label, int(box.Width)), bold(role))
		takeTop(&box, 1)
		return box
	}
	// Use the same three-row figures as Savings. Keep units and status
	// messages in the terminal font, and never drop a decimal to fit.
	figure := func(box tui.Rect, value, suffix string, role clistyle.Role) uint16 {
		w := 4*len(value) - 2*strings.Count(value, ".")
		if a.asciiGlyphs || w+len(suffix) > int(box.Width) || strings.Trim(value, "0123456789.kMG") != "" {
			b.SetString(box.X, box.Y+1, fitCaption(value+suffix, int(box.Width)), bold(role))
			return uint16(clistyle.DisplayWidth(value + suffix))
		}
		width := int(box.Width) - len(suffix)
		wide := 7*len(value) - 5*strings.Count(value, ".")
		if width >= 30 && wide <= width-2 {
			w = wide
		} else {
			width = w
		}
		paintLiveNumber(b, tui.NewRect(box.X, box.Y, uint16(width), 3), value, a.role(role))
		if suffix != "" {
			b.SetString(box.X+uint16(w), box.Y+1, suffix, bold(role))
		}
		return uint16(w + len(suffix))
	}

	// The share, from the same measurements as the Savings page: wakes
	// against one wake per message, else deliveries against messages.
	share, before, after, unit, role := "--%", uint64(0), uint64(0), "", clistyle.RoleAccent
	label := "INTERRUPTIONS · " + period
	switch {
	case ok && counts.measured > 0 && counts.idle > 0:
		before, after, unit = counts.idle, counts.measured, "wakes"
		if !counts.complete || counts.measured != counts.batches {
			label += " · partial"
		}
	case ok && counts.messages > 0:
		before, after, unit = counts.messages, counts.batches, "deliveries"
		label = "DELIVERIES · " + period
	}
	if before > 0 {
		if after <= before {
			share = fmt.Sprintf("%d%% fewer", ((before-after)*100+before/2)/before)
		} else {
			role = clistyle.RoleWaiting
			share = fmt.Sprintf("%d%% more", ((after-before)*100+before/2)/before)
		}
	} else {
		role = clistyle.RoleDim
	}
	total := r.Width
	first, second, third := total*30/100, total*24/100, total*18/100
	diagram := !a.asciiGlyphs && before > 0
	if diagram {
		first, second, third = total*44/100, max(19, total*17/100), max(15, total*18/100)
		if total < 100 {
			first = total * 40 / 100
		}
	}
	box := cell(first, label, "Savings", role)
	num, suffix, _ := strings.Cut(share, "%")
	used := figure(box, num, "%"+suffix, role)
	if diagram {
		stream := box
		takeLeft(&stream, used+2)
		if stream.Width >= 14 {
			stream.Height = 3
			a.pulse.activity.batch = a.drawBatchDiagram(b, stream, before, after)
		}
	}
	foot := box.Y + 3
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	if before == 0 {
		why := "Measured when Digest has sent its first batch"
		switch {
		case report == nil:
			why = "Awaiting report"
		case report.stale:
			why = "Read failed"
		}
		b.SetString(box.X, foot, fitCaption(why, int(box.Width)), muted)
	} else {
		top := max(before, after)
		if before != after {
			delta := glyph.pick("↓", "-")
			if after > before {
				delta = glyph.pick("↑", "+")
			}
			badge := " " + delta + " " + liveCompact(top-min(before, after)) + " " + unit + " "
			if n := clistyle.DisplayWidth(badge); diagram && int(box.Width) > clistyle.DisplayWidth(label)+n {
				b.SetString(box.Right()-uint16(n), box.Y-1, badge, roleChip("", role, a.look).Style.WithModifier(tui.ModifierBold))
			} else if !diagram && int(box.Width) >= n+7*len(num)+len(suffix)+3 {
				b.SetString(box.Right()-uint16(n), box.Y+1, badge, roleChip("", role, a.look).Style.WithModifier(tui.ModifierBold))
			}
		}
		countWidth := max(len(liveCompact(before)), len(liveCompact(after)))
		for i, bar := range []struct {
			name string
			n    uint64
			ink  clistyle.Role
		}{{"without", before, clistyle.RoleDim}, {"with TMT", after, role}} {
			y := box.Bottom() - 2 + uint16(i)
			if y >= box.Bottom() {
				break
			}
			count := " " + liveCompact(bar.n) + " " + unit
			room := int(box.Width) - 9 - (2 + countWidth + len(unit))
			if room < 2 {
				count = " " + liveCompact(bar.n)
				room = max(1, int(box.Width)-10-countWidth)
			}
			a.pulse.activity.bars = tui.NewRect(box.X+9, box.Bottom()-2, uint16(room), 2)
			lit := 0
			if bar.n > 0 {
				lit = max(1, int(bar.n*uint64(room)/top))
			}
			b.SetString(box.X, y, deckCell(bar.name, 9), muted)
			b.SetString(box.X+9, y, strings.Repeat(glyph.pick("█", "#"), lit), a.role(bar.ink))
			b.SetString(box.X+9+uint16(lit), y, strings.Repeat(glyph.pick("░", "."), room-lit), dim)
			b.SetString(box.Right()-uint16(len(count)), y, count, bold(clistyle.RoleText))
		}
	}

	box = cell(second, "EST. USD · "+period, "total-estimate", clistyle.RoleWorking)
	money, detail, ink := activityPrice(sum)
	if sum.unpricedTokens > 0 && clistyle.DisplayWidth(detail) > int(box.Width) && !sum.cost.conflict {
		detail = liveCompact(sum.unpricedTokens) + " unpriced"
	}
	figure(box, strings.Replace(strings.TrimPrefix(money, "≈"), "$", "", 1), "", ink)
	b.SetString(box.X, foot, fitCaption(detail, int(box.Width)), muted)

	if sum.cost.value != nil && sum.total > 0 && !sum.cost.conflict {
		key := fmt.Sprintf(" %d/%d priced", sum.cost.included, sum.total)
		if n := int(box.Width) - len(key); n >= 3 {
			lit := n * sum.cost.included / sum.total
			y := box.Bottom() - 1
			b.SetString(box.X, y, strings.Repeat(glyph.pick("▰", "#"), lit), a.role(clistyle.RoleWorking))
			b.SetString(box.X+uint16(lit), y, strings.Repeat(glyph.pick("▱", "."), n-lit), dim)
			b.SetString(box.X+uint16(n), y, key, muted)
		}
	}

	tokenTitle := "TOKENS SAVED · " + period
	if int(third)-2 < clistyle.DisplayWidth(tokenTitle) {
		tokenTitle = "TOKENS · " + period
	}
	box = cell(third, tokenTitle, "by-saved", clistyle.RoleLink)
	tokens, tink, spread := "--", clistyle.RoleDim, "No estimate yet"
	if sum.tokens != nil {
		tokens, tink = liveCompact(*sum.tokens), clistyle.RoleLink
		spread = fmt.Sprintf("%d of %d agents", sum.included, sum.total)
	}
	figure(box, tokens, "", tink)
	b.SetString(box.X, foot, fitCaption(spread, int(box.Width)), muted)
	a.pulse.activity.skyline = tui.NewRect(box.X, foot+1, box.Width, box.Bottom()-foot-1)
	a.paintSavedSkyline(b, a.pulse.activity.skyline, ids)

	held := a.heldNow()
	var waiting uint64
	for _, each := range held {
		waiting += each.count
	}
	hink := clistyle.RoleWaiting
	if waiting == 0 {
		hink = clistyle.RoleMuted
	}
	box = cell(r.Width, "HELD NOW", "held", hink)
	figure(box, liveCompact(waiting), "", hink)
	note := "No known holds"
	if waiting > 0 {
		note = orchPlural(len(held), "receiver")
	}
	b.SetString(box.X, foot, fitCaption(note, int(box.Width)), muted)
	{
		n := int(box.Bottom() - foot - 1)
		for i, each := range held[:min(len(held), n)] {
			count := liveCompact(each.count)
			y := box.Bottom() - uint16(n) + uint16(i)
			space := int(box.Width) - len(count) - 2
			if space >= 20 {
				n := space / 3
				lit := max(1, int(each.count*uint64(n)/held[0].count))
				space -= n + 1
				b.SetString(box.X+uint16(space+1), y, strings.Repeat(glyph.pick("━", "#"), lit), a.role(each.role))
			}
			b.SetString(box.X, y, fitCaption(each.name, space), muted)
			b.SetString(box.Right()-uint16(len(count))-1, y, count, bold(each.role))
		}
	}
}

// paintSavedSkyline is when the savings came, one column group per slot.
func (a *boardApp) paintSavedSkyline(b *tui.Buffer, r tui.Rect, ids []string) {
	status, stale, live := a.labels.digest()
	if status == nil || stale || !live || r.Height == 0 {
		return
	}
	var slots []uint64
	known := false
	for _, id := range ids {
		member, ok := status.members[id]
		if !ok || member.savings == nil || member.savings.window != a.reportWindow() {
			continue
		}
		for i, each := range member.savings.series {
			for len(slots) <= i {
				slots = append(slots, 0)
			}
			if each.tokens != nil {
				slots[i] += *each.tokens
				known = true
			}
		}
	}
	if !known || len(slots) == 0 || r.Width == 0 {
		return
	}
	// Preserve peaks when several time slots share one terminal column.
	if len(slots) > int(r.Width) {
		condensed := make([]uint64, r.Width)
		for i, v := range slots {
			at := i * len(condensed) / len(slots)
			condensed[at] = max(condensed[at], v)
		}
		slots = condensed
	}
	peak := max(1, slices.Max(slots))
	levels := []rune(" ▁▂▃▄▅▆▇█")
	if a.asciiGlyphs {
		levels = []rune(" .:-=+*##")
	}
	each := max(1, int(r.Width-1)/len(slots))
	for i, n := range slots {
		level := int(n * uint64(int(r.Height)*8) / peak)
		if n > 0 {
			level = max(1, level)
		}
		for row := range int(r.Height) {
			part := min(8, max(0, level-(int(r.Height)-1-row)*8))
			ink := clistyle.RoleLink
			if n == peak {
				ink = clistyle.RoleAccent
			}
			b.SetString(r.X+uint16(i*each), r.Y+uint16(row), strings.Repeat(string(levels[part]), max(1, each-1)), a.role(ink))
		}
	}
}

// paintTalkHeat is who talks to whom in the last hour. The colour and the
// shade both carry the volume, so it reads without colour too.
func (a *boardApp) paintTalkHeat(b *tui.Buffer, r tui.Rect) {
	head := takeTop(&r, 1)
	paintSectionRule(b, head, "Who talks to whom", tui.RawLine("delivered in the last hour · v ranking"), false, a.look)
	a.orch.addHit(head, orchControl{kind: controlDispatch, command: "pairs"})
	group, pairs, _ := a.hotPairs()
	if len(pairs) == 0 {
		a.deckText(b, r, "  No talks in the last hour. Cells fill up here when agents talk.", clistyle.RoleMuted)
		return
	}
	volume := map[int]uint64{}
	counts := map[[2]int]activityPair{}
	for _, pair := range pairs {
		volume[pair.left] += pair.talk.count
		volume[pair.right] += pair.talk.count
		counts[[2]int{pair.left, pair.right}] = pair
		counts[[2]int{pair.right, pair.left}] = pair
	}
	var order []int
	for at := range volume {
		order = append(order, at)
	}
	slices.SortFunc(order, func(x, y int) int {
		return cmp.Or(cmp.Compare(volume[y], volume[x]), cmp.Compare(group[x].name, group[y].name))
	})
	name := min(22, int(r.Width)/4)
	rows := int(r.Height) - 2
	hidden := len(order)
	order = order[:max(0, min(len(order), rows))]
	hidden -= len(order)
	if len(order) == 0 {
		return
	}
	cell := min(10, (int(r.Width)-name-5)/len(order))
	if cell < 3 {
		cell = 3
		order = order[:max(1, min(len(order), (int(r.Width)-name-5)/cell))]
	}
	// A few talks are not a hot spot, even when they are the most.
	peak := max(6, pairs[0].talk.count)
	shade := []string{" ", "░", "▒", "▓", "█"}
	if a.asciiGlyphs {
		shade = []string{" ", ".", "+", "x", "#"}
	}
	paint := func(at tui.Rect, n uint64, held bool) {
		if n == 0 && !held {
			b.SetString(at.X, at.Y, deckCell(strings.Repeat(" ", (cell-1)/2)+"·", cell), a.role(clistyle.RoleDim))
			return
		}
		level := min(4, 1+int(n*3/peak))
		// Heat goes from cool to hot over the palette's own colours.
		ink := []clistyle.Role{clistyle.RoleDim, clistyle.RoleLink, clistyle.RoleReview, clistyle.RoleWaiting, clistyle.RoleBlocked}[level]
		text := fmt.Sprint(min(n, 999))
		if held {
			text = cardGlyph{ascii: a.asciiGlyphs}.pick("◷", "@") + text
		}
		fill := a.look.wash(ink, 45+level*13)
		if !fill.HasBg {
			b.SetString(at.X, at.Y, strings.Repeat(shade[level], cell), a.role(ink))
			b.SetString(at.X+uint16((cell-clistyle.DisplayWidth(text))/2), at.Y, text, a.role(clistyle.RoleText).WithModifier(tui.ModifierBold))
			return
		}
		pad := max(0, cell-clistyle.DisplayWidth(text)) / 2
		b.SetString(at.X, at.Y, deckCell(strings.Repeat(" ", pad)+text, cell), fill.WithFg(heatInk(fill.Bg)).WithModifier(tui.ModifierBold))
	}
	letter := func(i int) string { return string(rune('A' + i%26)) }
	line := takeTop(&r, 1)
	for i := range order {
		b.SetString(line.X+uint16(name+5+i*cell), line.Y, deckCell(strings.Repeat(" ", (cell-1)/2)+letter(i), cell), a.role(clistyle.RoleMuted).WithModifier(tui.ModifierBold))
	}
	for i, from := range order {
		row := takeTop(&r, 1)
		b.SetString(row.X+1, row.Y, letter(i), a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold))
		b.SetString(row.X+3, row.Y, fitCaption(group[from].name, name), a.role(clistyle.RoleText))
		for j, to := range order {
			at := tui.NewRect(row.X+uint16(name+5+j*cell), row.Y, uint16(cell), 1)
			if i == j {
				b.SetString(at.X, at.Y, deckCell(strings.Repeat(" ", (cell-1)/2)+cardGlyph{ascii: a.asciiGlyphs}.pick("╲", "\\"), cell), a.role(clistyle.RoleDim))
				continue
			}
			pair, ok := counts[[2]int{from, to}]
			if !ok {
				paint(at, 0, false)
				continue
			}
			paint(at, pair.talk.count, pair.talk.held)
			if at == a.pointerCue {
				b.SetStyle(at, a.look.focusStyle())
				a.say(fmt.Sprintf("%s ↔ %s · %d talks in the last hour", group[from].name, group[to].name, pair.talk.count))
			}
			a.orch.addHit(at, orchControl{kind: controlInspectRoute, row: from, col: to, command: group[from].identityID + "/" + group[to].identityID})
		}
	}
	if r.Height == 0 {
		return
	}
	hot := pairs[0]
	left, right := group[hot.left].name, group[hot.right].name
	x := r.X + 1
	put := func(text string, style tui.Style) {
		text = fitCaption(text, int(satSub16(r.Right(), x)))
		b.SetString(x, r.Y, text, style)
		x += uint16(clistyle.DisplayWidth(text))
	}
	put(" HOTTEST ", roleChip("HOTTEST", clistyle.RoleBlocked, a.look).Style)
	put(" "+left+" ↔ "+right, a.role(clistyle.RoleText).WithModifier(tui.ModifierBold))
	put("  "+orchPlural(int(min(hot.talk.count, 1<<30)), "talk"), a.role(clistyle.RoleMuted))
	if hidden > 0 {
		put("   ·   "+orchPlural(hidden, "quieter agent")+" not shown", a.role(clistyle.RoleDim))
	}
}

// heatInk is black or white, whichever reads better on a heated cell.
func heatInk(on tui.Color) tui.Color {
	if paletteLuma(uint32(on.R)<<16|uint32(on.G)<<8|uint32(on.B)) > 0.18 {
		return tui.RGBColor(0x10, 0x12, 0x14)
	}
	return tui.RGBColor(0xff, 0xfe, 0xf8)
}

// ruleMeanings is every setting of a rule in plain words.
func ruleMeanings(sets string) string {
	settings := strings.Split(sets, " · ")
	for i := range settings {
		settings[i] = ruleMeaning(settings[i])
	}
	return strings.Join(settings, " · ")
}

// ruleMeaning says what one setting of a rule does to the people in it.
func ruleMeaning(setting string) string {
	key, value, _ := strings.Cut(setting, " ")
	switch key {
	case "receiving":
		return "Messages to them: " + deliveryMeaning(value)
	case "sending":
		switch value {
		case "anyone", "all":
			return "They may message anyone"
		case "leads only":
			return "They may message only squad leads"
		case "none", "nobody":
			return "They may not start talks"
		}
		return "They may message: " + value
	case "talk":
		limit := strings.TrimPrefix(value, "limit ")
		if limit == "unlimited" {
			return "No limit on talks"
		}
		return "At most " + strings.TrimSuffix(limit, "/h") + " talks an hour between two agents"
	case "routine":
		return "Routine jobs: " + value
	case "state":
		return "The board shows them as " + value
	}
	return setting
}

// deliveryMeaning says in one line what a delivery mode does.
func deliveryMeaning(mode string) string {
	switch {
	case mode == "direct":
		return "every message goes in at once, even while it works"
	case mode == "auto":
		return "at once when idle; gathered while it works"
	case strings.HasPrefix(mode, "batch"):
		return "gathered, then sent together every " + strings.TrimSpace(strings.TrimPrefix(mode, "batch"))
	case strings.HasPrefix(mode, "urgent"):
		return "only urgent messages go in; the rest wait"
	case mode == "unavailable":
		return "not reported"
	}
	return "nothing goes in until this ends"
}

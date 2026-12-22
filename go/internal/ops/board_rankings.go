package ops

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Rankings lists held usage by provider and by agent. Two columns share one
// scroll from this width; narrower boards stack the two sections.
const rankingsTwoColumns = 110

type rankingRow func(tui.Rect)

func (a *boardApp) paintRankings(b *tui.Buffer, body, footer tui.Rect, u liveUsage) {
	area := body
	muted := a.role(clistyle.RoleMuted)
	note := a.liveWindowLabel() + " ▾ · " + fmt.Sprintf("%d/%d reporting", len(u.rows), u.expected)
	if u.partial {
		note += " · partial"
	}
	head := func(row tui.Rect, title string, window bool) {
		line := tui.Line{}
		if window {
			line = tui.StyledLine(note, muted)
		}
		focused := window && !a.modalOpen()
		paintSectionRule(b, row, title, line, focused, a.look)
		// The note sits before the rule's closing " ──". A narrow rule drops it.
		width := clistyle.DisplayWidth(note)
		if window && sectionNeeded(title, width) <= int(row.Width) {
			chip := tui.NewRect(row.Right()-uint16(width+3), row.Y, uint16(clistyle.DisplayWidth(a.liveWindowLabel())+2), 1)
			a.leaderboard.window = append(a.leaderboard.window, chip)
		}
	}
	providers, agents := a.providerRanking(b, u), a.agentRanking(b, u)
	// Column names leave before they push a ranking row out of view.
	headings := 2 + max(len(providers), len(agents))
	if area.Width < rankingsTwoColumns {
		headings = 4 + len(providers) + len(agents)
	}
	if u.partial {
		headings++
	}
	if headings <= int(area.Height) {
		if len(u.providers) > 0 {
			providers = append([]rankingRow{a.rankingHeading(b, "PROVIDER", false)}, providers...)
		}
		if len(u.leaders) > 0 {
			agents = append([]rankingRow{a.rankingHeading(b, "AGENT", true)}, agents...)
		}
	}
	partial := ""
	if u.partial {
		partial = " ~ lower bound: some usage has not been reported"
	}
	var lines []rankingRow
	left, right := providers, []rankingRow(nil)
	var divider, second tui.Rect
	if area.Width >= rankingsTwoColumns {
		width := (area.Width - 3) / 2
		heading := takeTop(&area, 1)
		head(tui.NewRect(heading.X, heading.Y, width, heading.Height), "Providers", true)
		head(tui.NewRect(heading.X+width+3, heading.Y, heading.Width-width-3, heading.Height), "Agents", false)
		divider = tui.NewRect(area.X+width+1, heading.Y, 1, heading.Height+area.Height)
		second = tui.NewRect(area.X+width+3, area.Y, area.Width-width-3, area.Height)
		left, right = providers, agents
		for i := range max(len(left), len(right)) {
			lines = append(lines, func(row tui.Rect) {
				if i < len(left) {
					left[i](tui.NewRect(row.X, row.Y, width, 1))
				}
				if i < len(right) {
					right[i](tui.NewRect(second.X, row.Y, second.Width, 1))
				}
			})
		}
	} else {
		lines = append(lines, func(row tui.Rect) { head(row, "Providers", true) })
		lines = append(lines, providers...)
		lines = append(lines, func(row tui.Rect) { head(row, "Agents", false) })
		lines = append(lines, agents...)
	}
	if partial != "" {
		lines = append(lines, func(row tui.Rect) {
			if !divider.IsEmpty() {
				row.Width = min(row.Width, divider.X-row.X)
			}
			tui.PaintLeft(b, row, tui.StyledLine(fit(partial, int(row.Width)), a.role(clistyle.RoleDim)))
		})
	}
	a.rankings.Update(area, len(lines), nil)
	for y := divider.Y; y < divider.Bottom(); y++ {
		b.SetString(divider.X, y, "│", a.role(clistyle.RoleDim))
	}
	for _, line := range lines[a.rankings.Offset():] {
		if area.IsEmpty() {
			break
		}
		line(takeTop(&area, 1))
	}
	if a.modalOpen() {
		a.renderBoardOverlays(b, body)
		return
	}
	if a.notice != nil {
		footer = a.notice.paint(b, footer, a.look)
	}
	hints := []keyHint{}
	if pos, ok := a.rankings.OverflowPosition(); ok {
		hints = append(hints, keyHint{"↑↓", pos})
	}
	if a.liveKey("W") != nil {
		hints = append(hints, keyHint{"W", "window"})
	}
	tui.PaintLeft(b, footer, paintHints(fitHints(hints, []keyHint{{"?", "help"}, {"Esc", "back"}}, int(footer.Width)), a.look, clistyle.RoleAccent))
}

func (a *boardApp) rankingEmpty(b *tui.Buffer, u liveUsage) []rankingRow {
	text := "No observed consumption"
	if len(u.rows) == 0 {
		text = "Waiting for token data"
	}
	return []rankingRow{func(row tui.Rect) {
		tui.PaintLeft(b, row, tui.StyledLine(" "+text, a.role(clistyle.RoleMuted)))
	}}
}

// rankingColumns are the cells of one ranking row. Optional columns leave
// first, so the name, bar and tokens stay readable.
type rankingColumns struct {
	name, bar, tokens, share, driver, trend uint16
}

func rankingLayout(width uint16, drivers bool) rankingColumns {
	c := rankingColumns{tokens: 9, name: max(8, min(19, width/4))}
	if width >= 48 {
		c.share = 8
	}
	if width >= 56 {
		c.trend = 14
	}
	if drivers && width >= 70 {
		c.driver = 9
	}
	// Rank, a space after the name and a right margin use five cells.
	c.bar = satSub16(width, 5+c.name+c.tokens+c.share+c.driver+c.trend)
	return c
}

type rankingEntry struct {
	name, driver, amount, share, trend string
	tokens, peak                       uint64
	hue                                tui.Style
	latest, burn                       uint64
}

func (a *boardApp) rankingEntryRow(b *tui.Buffer, rank int, e rankingEntry, drivers bool) rankingRow {
	return func(row tui.Rect) {
		c := rankingLayout(row.Width, drivers)
		x := row.X
		put := func(width uint16, text string, style tui.Style) {
			b.SetString(x, row.Y, fit(text, int(width)), style)
			x += width
		}
		put(4, fmt.Sprintf("%3d ", rank), a.role(clistyle.RoleMuted))
		put(c.name, e.name, e.hue)
		x++
		if c.driver > 0 {
			put(c.driver, e.driver, e.hue)
		}
		if c.bar > 0 {
			paintBurnBar(b, x, row.Y, c.bar, e.tokens, e.peak, a.ageInk(e.hue, e.latest), a.role(clistyle.RoleDim))
			a.addSweep(b, tui.NewRect(x, row.Y, c.bar, 1), e.burn)
			x += c.bar
		}
		put(c.tokens, fmt.Sprintf("%9s", e.amount), e.hue)
		if c.share > 0 {
			put(c.share, fmt.Sprintf("%8s", e.share), e.hue)
		}
		if c.trend > 0 {
			b.SetString(x+2, row.Y, e.trend, e.hue)
			a.addSweep(b, tui.NewRect(x+2, row.Y, uint16(clistyle.DisplayWidth(e.trend)), 1), e.burn)
		}
	}
}

// rankingHeading names the columns a row of this width shows.
func (a *boardApp) rankingHeading(b *tui.Buffer, name string, drivers bool) rankingRow {
	return func(row tui.Rect) {
		c := rankingLayout(row.Width, drivers)
		muted := a.role(clistyle.RoleMuted)
		b.SetString(row.X+4, row.Y, name, muted)
		x := row.X + 5 + c.name
		if c.driver > 0 {
			b.SetString(x, row.Y, "APP", muted)
		}
		x += c.driver + c.bar
		b.SetString(x, row.Y, fmt.Sprintf("%9s", "TOK"), muted)
		x += c.tokens
		if c.share > 0 {
			b.SetString(x, row.Y, fmt.Sprintf("%8s", "TEAM %"), muted)
		}
		if c.trend > 0 {
			b.SetString(x+c.share+2, row.Y, "12×"+liveCellTime(a.liveWindow(), 1), muted)
		}
	}
}

func (a *boardApp) providerRanking(b *tui.Buffer, u liveUsage) []rankingRow {
	if len(u.providers) == 0 {
		return a.rankingEmpty(b, u)
	}
	var peak uint64
	for _, p := range u.providers {
		peak = max(peak, p.tokens)
	}
	rows := make([]rankingRow, 0, len(u.providers))
	for i, p := range u.providers {
		driver, _, _ := strings.Cut(p.id, ".")
		hue := a.role(clistyle.RoleText)
		if driver != "" {
			hue = a.providerInk(driver)
		}
		name := singleLine(p.label())
		if p.members > 0 {
			name += fmt.Sprintf(" ×%d", p.members)
		}
		e := rankingEntry{name: name, amount: u.providerAmount(p), tokens: p.tokens, peak: peak,
			hue: hue, latest: p.latest, burn: p.burn, share: rankingShare(p.tokens, u.total), trend: p.trend.spark(12)}
		rows = append(rows, a.rankingEntryRow(b, i+1, e, false))
	}
	return rows
}

func (a *boardApp) agentRanking(b *tui.Buffer, u liveUsage) []rankingRow {
	if len(u.leaders) == 0 {
		return a.rankingEmpty(b, u)
	}
	rows := make([]rankingRow, 0, len(u.leaders))
	for i, id := range u.leaders {
		reading := u.rows[id]
		driver := ""
		if a.history.meter != nil {
			driver, _ = a.history.meter.rate.currentDriverOf(id)
		}
		e := rankingEntry{name: singleLine(a.snapshot().Roster.Members[id].Name), driver: driver,
			amount: rankedAmount(reading.tokens, reading.partial), tokens: reading.tokens, peak: u.peak,
			hue: a.harnessStyle(id), latest: u.latest[id], burn: a.burnTime(id),
			share: rankingShare(reading.tokens, u.total), trend: u.trends[id].spark(12)}
		rows = append(rows, a.rankingEntryRow(b, i+1, e, true))
	}
	return rows
}

func rankingShare(tokens, total uint64) string {
	if tokens == 0 || total == 0 {
		return ""
	}
	return fmt.Sprintf("%.1f%%", 100*float64(tokens)/float64(total))
}

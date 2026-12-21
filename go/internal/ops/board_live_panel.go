package ops

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func liveCellTime(w TokenWindow, count int) string {
	s := int(w/12000) * count
	if s%3600 == 0 {
		return strconv.Itoa(s/3600) + "h"
	}
	if s%60 == 0 {
		return strconv.Itoa(s/60) + "m"
	}
	return strconv.Itoa(s) + "s"
}

func paintBurnBar(b *tui.Buffer, x, y, width uint16, n, peak uint64, hue, dim tui.Style) {
	used := int(math.Ceil(float64(n) * float64(width) / float64(max(peak, 1))))
	b.SetString(x, y, strings.Repeat("▰", used), hue)
	b.SetString(x+uint16(used), y, strings.Repeat("╌", int(width)-used), dim)
}

// Partial coverage proves a lower bound, but cannot establish zero usage.
func (u liveUsage) providerMeasured(g *liveProvider) bool {
	return len(u.rows) > 0 && (!u.partial || g.tokens > 0)
}

func (u liveUsage) providerAmount(g *liveProvider) string {
	if !u.providerMeasured(g) {
		return "—"
	}
	return rankedAmount(g.tokens, u.partial)
}

func rankedAmount(tokens uint64, partial bool) string {
	label := liveCompact(tokens)
	if partial {
		return "~" + label
	}
	return label
}

func (g *liveProvider) label() string {
	if g.limit != nil {
		return g.limit.provider.label()
	}
	driver, _, _ := strings.Cut(g.id, ".")
	if driver == "" {
		return "Unknown"
	}
	return boardProviderNamed(driver).label()
}

func (a *boardApp) paintProviderPanel(b *tui.Buffer, r tui.Rect, u liveUsage, first int, tabs bool) {
	muted, dim := a.role(clistyle.RoleMuted), a.role(clistyle.RoleDim)
	w, x, y := r.Width, r.X, r.Y
	col := func(at, width uint16) uint16 {
		if w >= at {
			return width
		}
		return 0
	}
	reset, trend, share, short := col(105, 11), col(74, 14), col(87, 9), col(48, 6)
	forecast := r.Right() - 13 - reset
	balance := forecast - 7
	gauge := col(60, min(w/8, 16))
	quota := balance - gauge
	spark := quota - short - trend
	tok := spark - share - 9
	name := 8 + col(48, 5)
	start := x + name
	if !tabs {
		b.SetString(x, y, "NEXT / "+a.liveWindowLabel(), muted)
	}
	if tok+9 >= x+23 {
		b.SetString(tok+6, y, "TOK", muted)
	}
	if share > 0 {
		b.SetString(tok+9, y, "   TEAM %", muted)
	}
	if trend > 0 {
		b.SetString(spark, y, "  12×"+liveCellTime(a.liveWindow(), 1), muted)
	}
	if short > 0 {
		b.SetString(quota-short, y, "  5h", muted)
	}
	if gauge >= 7 {
		b.SetString(quota+1, y, "LEFT", muted)
	}
	b.SetString(balance+2, y, "7d", muted)
	b.SetString(forecast, y, "FORECAST", muted)
	if reset > 0 {
		b.SetString(forecast+13, y, "  RESET", muted)
	}
	spent := a.providerSpent(a.nowMS)
	for i := first; i < min(first+3, len(u.providers)); i++ {
		g := u.providers[i]
		row := y + 1 + uint16(i-first)
		driver, _, _ := strings.Cut(g.id, ".")
		hue := a.providerInk(driver)
		title := g.label()
		if driver == "" {
			hue = a.role(clistyle.RoleText)
		}
		var week, five *limitWindow
		if g.limit != nil {
			week = g.limit.window(quotaWeekly, a.nowMS)
			five = g.limit.window(quotaShort, a.nowMS)
		}
		if name >= 13 && g.members > 0 {
			title += fmt.Sprintf(" ×%d", g.members)
		}
		b.SetString(x, row, fit(title, int(name)-1), hue)
		paintBurnBar(b, start, row, tok-start, g.tokens, u.providers[0].tokens, a.ageInk(hue, g.latest), dim)
		a.addSweep(b, tui.NewRect(start, row, tok-start, 1), g.burn)
		b.SetString(tok, row, fmt.Sprintf("%9s", u.providerAmount(g)), hue)
		if share > 0 && u.total > 0 {
			b.SetString(tok+9, row, fmt.Sprintf("%8.1f%%", 100*float64(g.tokens)/float64(u.total)), hue)
		}
		if trend > 0 {
			b.SetString(spark+1, row, g.trend.spark(12), hue)
			a.addSweep(b, tui.NewRect(spark+1, row, 12, 1), g.burn)
		}
		if short > 0 {
			label := "   —"
			if five != nil {
				label = fmt.Sprintf("%4.0f%%", five.left)
			}
			b.SetString(quota-short, row, label, a.role(clistyle.RoleText))
		}
		// The forecast's outcome colours the balance it projects; its label
		// ("Out Mo 14:05") and the reset clock fit their 12 and 9 cells.
		outlook, projected, resets := muted, "—", ""
		if week != nil && g.limit != nil {
			if weekly := g.limit.weeklyForecast(a.nowMS, spent); weekly != nil {
				resets = a.providerClock(weekly.resetsAtMs)
				switch weekly.worst.kind {
				case outcomeRunsOut:
					outlook, projected = a.role(clistyle.RoleBlocked), "Out "+a.providerClock(weekly.worst.runsOutAt)
				case outcomeLasts:
					outlook, projected = a.role(clistyle.RoleWorking), "Past reset"
				}
			}
		}
		if week != nil {
			used := uint16(math.Round(min(max(week.left, 0), 100) * float64(gauge) / 100))
			b.SetString(quota, row, strings.Repeat("▰", int(used)), outlook)
			b.SetString(quota+used, row, strings.Repeat("▱", int(gauge-used)), dim)
			b.SetString(balance, row, fmt.Sprintf("%4.0f%%", week.left), outlook)
		} else {
			b.SetString(balance, row, "   —", muted)
		}
		b.SetString(forecast, row, projected, outlook)
		if reset > 0 && resets != "" {
			b.SetString(forecast+15, row, resets, muted)
		}
	}
}

func (a *boardApp) paintAgentPanel(b *tui.Buffer, r tui.Rect, u liveUsage, first int, tabs bool) {
	muted := a.role(clistyle.RoleMuted)
	width := int(r.Width)
	col := func(minWidth, n int) int {
		if width >= minWidth {
			return n
		}
		return 0
	}
	trend := max(col(36, 6), col(46, 12))
	share, last, delta, driver := col(56, 8), col(78, 10), col(67, 10), col(92, 9)
	room := width - 10 - share - delta - last - driver - trend - col(36, 2)
	name := min(max(room/2+3, 15), 19, room-4)
	left := r.X + uint16(name+driver)
	tok := r.X + uint16(driver+room)
	spark := tok + 10 + uint16(share)
	prev := spark + uint16(trend+col(36, 2))
	if !tabs {
		b.SetString(r.X, r.Y, "NEXT / "+a.liveWindowLabel(), muted)
	} else {
		if driver > 0 {
			b.SetString(r.X+20, r.Y, "APP", muted)
		}
		if tok-r.X >= 30 {
			b.SetString(max(left, r.X+24), r.Y, "vs #1", muted)
		}
	}
	b.SetString(tok, r.Y, "       TOK", muted)
	if share > 0 {
		b.SetString(tok+10, r.Y, "  TEAM %", muted)
	}
	if trend > 0 {
		b.SetString(spark+2, r.Y, fmt.Sprintf("%d×%s", trend, liveCellTime(a.liveWindow(), 1)), muted)
	}
	period := liveCellTime(a.liveWindow(), 3)
	if last > 0 {
		b.SetString(prev, r.Y, fmt.Sprintf("%10s", "LAST "+period), muted)
	}
	if delta > 0 {
		b.SetString(prev+uint16(last), r.Y, fmt.Sprintf("%10s", "Δ"+period), muted)
	}
	if len(u.leaders) == 0 {
		label := "No observed consumption"
		if len(u.rows) == 0 {
			label = "Waiting for token data"
		}
		b.SetString(r.X, r.Y+2, label, muted)
	}
	for i := first; i < min(first+3, len(u.leaders)); i++ {
		id := u.leaders[i]
		row := r.Y + 1 + uint16(i-first)
		m := a.snapshot().Roster.Members[id]
		d := ""
		if a.history.meter != nil {
			d, _ = a.history.meter.rate.currentDriverOf(id)
		}
		hue := a.harnessStyle(id)
		rank := fmt.Sprintf("%d ", i+1)
		b.SetString(r.X, row, rank, muted)
		b.SetString(r.X+uint16(len(rank)), row, fit(singleLine(m.Name), name-len(rank)-1), hue)
		if driver > 0 {
			b.SetString(r.X+uint16(name), row, fit(d, driver-1), hue)
		}
		reading := u.rows[id]
		paintBurnBar(b, left, row, tok-left, reading.tokens, u.peak, a.ageInk(hue, u.latest[id]), a.role(clistyle.RoleDim))
		a.addSweep(b, tui.NewRect(left, row, tok-left, 1), a.burnTime(id))
		label := rankedAmount(reading.tokens, reading.partial)
		b.SetString(tok, row, fmt.Sprintf("%10s", label), hue)
		if share > 0 {
			b.SetString(tok+10, row, fmt.Sprintf("%7.1f%%", 100*float64(reading.tokens)/float64(u.total)), hue)
		}
		if trend > 0 {
			b.SetString(spark+1, row, u.trends[id].spark(trend), hue)
			a.memberBar(b, tui.NewRect(spark+1, row, uint16(trend), 1), id, false)
		}
		n, diff := u.trends[id].closed()
		if last > 0 {
			value := "—"
			if n != nil {
				value = liveCompact(*n)
			}
			b.SetString(prev, row, fmt.Sprintf("%10s", value), muted)
		}
		if delta > 0 {
			value := "—"
			if diff != nil {
				value = fmt.Sprintf("%+d", *diff)
			}
			b.SetString(prev+uint16(last), row, fmt.Sprintf("%10s", value), muted)
		}
	}
}

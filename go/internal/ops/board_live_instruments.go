package ops

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type burnPanel struct {
	pending        *ActivityWindow
	window         []tui.Rect
	area, rankings tui.Rect
	agents         bool
	page, pages    int
}

func (a *boardApp) providerInk(driver string) tui.Style {
	return a.role(clistyle.RoleText).Patch(a.groupStyle(driver))
}

// A provider group may include historical accounts. Resolve the bare runtime
// against the full listing, including identities outside the current squad.
func (a *boardApp) groupStyle(driver string) tui.Style {
	if driver == "" {
		return tui.NewStyle()
	}
	return providerStyle(a.look, a.groupHue(driver))
}

func (a *boardApp) groupHue(driver string) string {
	if driver == "" {
		return ""
	}
	// Pick the first published hue in identity order without sorting on each paint.
	var first, hue string
	for id, member := range a.references.agents {
		if member.runtime != nil && *member.runtime == driver && member.hue != "" && (hue == "" || id < first) {
			first, hue = id, member.hue
		}
	}
	return hue
}

func (p *burnPanel) toggle() { p.agents = !p.agents; p.page = 0 }
func (p *burnPanel) mouse(e tui.MouseEvent) bool {
	r := p.area
	if !r.Contains(tui.Position{X: e.Column, Y: e.Row}) {
		return false
	}
	x := e.Column - r.X
	switch {
	case left(e, tui.MouseDown) && e.Row == r.Y && x < 19:
		if p.agents != (x >= 11) {
			p.toggle()
		}
	case e.Kind == tui.MouseScrollDown || left(e, tui.MouseDown) && e.Row == r.Bottom()-1 && x >= r.Width-6:
		p.page = min(p.page+1, p.pages-1)
	case e.Kind == tui.MouseScrollUp || left(e, tui.MouseDown) && e.Row == r.Bottom()-1 && x >= r.Width-12:
		p.page = max(0, p.page-1)
	default:
		return false
	}
	return true
}

func liveCompact(n uint64) string {
	for i, d := range []uint64{1000000000, 1000000, 1000} {
		if n >= d {
			return fmt.Sprintf("%d.%d%c", n/d, n%d*10/d, "GMk"[i])
		}
	}
	return strconv.FormatUint(n, 10)
}

var liveDigits = [...][6]byte{
	{7, 5, 5, 5, 7}, {2, 6, 2, 2, 7}, {7, 1, 7, 4, 7}, {7, 1, 7, 1, 7}, {5, 5, 7, 1, 1},
	{7, 4, 7, 1, 7}, {7, 4, 7, 5, 7}, {7, 1, 2, 2, 2}, {7, 5, 7, 5, 7}, {7, 5, 7, 1, 7},
	{4, 5, 6, 5, 5}, {5, 7, 7, 5, 5}, {7, 4, 5, 5, 7}, {0, 0, 7},
}

func paintLiveNumber(b *tui.Buffer, r tui.Rect, label string, style tui.Style) {
	width := func(scale int) int {
		n := len(label) * (3*scale + 1)
		if strings.Contains(label, ".") {
			n -= 3*scale - 1
		}
		return n
	}
	if width(1) > int(r.Width) {
		if i := strings.IndexByte(label, '.'); i >= 0 {
			label = label[:i] + label[i+2:]
		}
	}
	scale := 1
	if r.Width >= 30 && width(2) <= int(r.Width) {
		scale = 2
	}
	for row := range 3 {
		var line strings.Builder
		if width(1) > int(r.Width) {
			if row == 1 {
				line.WriteString(fit(label, int(r.Width)-1))
			}
		} else {
			for _, c := range label {
				if c == '.' {
					if row == 2 {
						line.WriteString("▀ ")
					} else {
						line.WriteString("  ")
					}
					continue
				}
				bits := liveDigits[strings.IndexRune("0123456789kMG-", c)]
				for col := 2; col >= 0; col-- {
					pixel := bits[row*2]>>col&1 + (bits[row*2+1]>>col&1)*2
					for range scale {
						line.WriteRune([]rune(" ▀▄█")[pixel])
					}
				}
				line.WriteByte(' ')
			}
		}
		b.SetString(r.X, r.Y+uint16(row), fit(line.String(), int(r.Width)), style)
	}
}

func (a *boardApp) activityUsageOpen() bool {
	return a.tab == TabActivity && !a.flow.open && !a.activityViewOpen() && a.orch.section == sectionChart && !a.showImpact()
}

func (a *boardApp) instruments(screen tui.Rect) bool {
	return (a.flow.open || a.tab != TabActivity || a.activityUsageOpen()) && a.instrumentSpace(screen)
}

func (a *boardApp) instrumentSpace(screen tui.Rect) bool {
	return screen.Width >= 88 && screen.Height >= 26 && a.liveBoard() && !a.isFramed()
}

func (a *boardApp) paintCompactUsage(b *tui.Buffer, r tui.Rect, u liveUsage) {
	mark := ""
	if u.partial {
		mark = "~"
	}
	total, agents := "-", "-"
	if len(u.rows) > 0 {
		total = liveCompact(u.total)
		agents = strconv.Itoa(len(u.leaders))
	}
	label := a.liveWindowLabel()
	a.leaderboard.window = append(a.leaderboard.window, tui.NewRect(r.X, r.Y, min(r.Width, uint16(len(mark+total+label)+10)), 1))
	b.SetString(r.X, r.Y, strings.TrimRight(fit(" "+mark+total+" TOK / "+label+" ▾   "+agents+" consuming", int(r.Width)), " "), a.role(clistyle.RoleWorking))
}

func (a *boardApp) paintInstruments(b *tui.Buffer, r tui.Rect, u liveUsage) {
	muted := a.role(clistyle.RoleMuted)
	label := a.liveWindowLabel()
	mark := ""
	if u.partial {
		mark = "~"
	}
	var total, agents, value *uint64
	if len(u.rows) > 0 {
		total, agents = &u.total, ptr(uint64(len(u.leaders)))
	}
	third := "ONLINE"
	s := a.snapshot()
	switch {
	case a.flow.open:
		third = "MESSAGES  /  " + a.flowLabel()
		if a.flow.traffic != nil && !a.flow.failed {
			value = ptr(a.flow.total)
		}
	case a.tab == TabActivity:
		third = "PEAK TOK  /  " + label
		if len(u.rows) > 0 {
			value = &u.peak
		}
	case s != nil && s.ShellCounts.Complete && s.Roster.complete() && a.err == nil:
		value = ptr(uint64(s.ShellCounts.Online))
	}
	col := min(max(r.Width/6, 17), 30)
	first := max(min(2*col-15, 20), col)
	x := r.X
	for index, metric := range []struct {
		title string
		value *uint64
		width uint16
		role  clistyle.Role
	}{
		{mark + "TOK  /  " + label + " ▾", total, first, clistyle.RoleLink}, {"AGENTS  /  " + label, agents, 2*col - first, clistyle.RoleText}, {third, value, col, clistyle.RoleReview},
	} {
		if x == r.X {
			a.leaderboard.window = append(a.leaderboard.window, tui.NewRect(x, r.Y, metric.width, 1))
		}
		b.SetString(x, r.Y, strings.TrimRight(fit(metric.title, int(metric.width)), " "), muted)
		area := tui.NewRect(x, r.Y+1, metric.width, 3)
		number := &a.pulse.numbers[index]
		number.sample(area, metric.title, metric.value, index == 0 || index == 2 && third != "ONLINE", a.role(metric.role).WithModifier(tui.ModifierBold), a.nowMS, a.motionEnabled())
		number.paint(b, metric.value)
		x += metric.width
	}
	names := map[string]bool{}
	for _, g := range u.providers {
		if id, _, _ := strings.Cut(g.id, "."); id != "" {
			names[id] = true
		}
	}
	at := r.X
	for _, id := range sortedKeys(names) {
		name := boardProviderNamed(id).label()
		if at+9 > x {
			break
		}
		b.SetString(at, r.Y+4, strings.TrimRight(fit("◆ "+name, 9), " "), a.providerInk(id))
		at += uint16(min(len(name), 7) + 4)
	}
	a.paintBurn(b, tui.NewRect(x, r.Y, r.Right()-x, 5), u)
}

func (a *boardApp) paintBurn(b *tui.Buffer, r tui.Rect, u liveUsage) {
	p := &a.leaderboard
	p.area = r
	n := len(u.providers)
	if p.agents {
		n = len(u.leaders)
	}
	capacity := 3
	if r.Width >= 144 && n > 3 {
		capacity = 6
	}
	p.pages = max(1, (n+capacity-1)/capacity)
	p.page = min(p.page, p.pages-1)
	first := p.page * capacity
	muted := a.role(clistyle.RoleMuted)
	for i := 0; i < capacity; i += 3 {
		panel := r
		if capacity == 6 {
			panel.Width = (r.Width - 3) / 2
			if i > 0 {
				for y := r.Y; y < r.Y+4; y++ {
					b.SetString(r.X+panel.Width+1, y, "│", a.role(clistyle.RoleDim))
				}
				panel.X += panel.Width + 3
				panel.Width = r.Right() - panel.X
			}
		}
		if !p.agents && len(u.providers) > 0 {
			a.paintProviderPanel(b, panel, u, first+i, i == 0)
		} else {
			a.paintAgentPanel(b, panel, u, first+i, i == 0)
		}
	}
	chosen := a.look.selection().WithModifier(tui.ModifierBold)
	left, right := chosen, muted
	if p.agents {
		left, right = right, left
	}
	b.SetString(r.X, r.Y, " Providers ", left)
	b.SetString(r.X+11, r.Y, " Agents ", right)
	x := min(r.X+5, r.Right()-31)
	w := int(r.Right() - 12 - x)
	label := fmt.Sprintf("BURN / %s ▾ %d/%d reporting", a.liveWindowLabel(), len(u.rows), u.expected)
	switch {
	case w >= 45 && !p.agents:
		label += "  ·  5h/7d left"
	case w >= 48 && p.pages > 1 && a.liveKey("4") != nil:
		label += "  ·  "
		if offset := clistyle.DisplayWidth(label); offset+10 <= w {
			p.rankings = tui.NewRect(x+uint16(offset), r.Y+4, 10, 1)
			label += "4 Rankings"
		}
	case w < 30:
		label = fmt.Sprintf("BURN / %s ▾ %d/%d", a.liveWindowLabel(), len(u.rows), u.expected)
	}
	b.SetString(x, r.Y+4, strings.TrimRight(fit(label, w), " "), muted)
	p.window = append(p.window, tui.NewRect(x, r.Y+4, min(uint16(w), uint16(9+len(a.liveWindowLabel()))), 1))
	if p.pages > 1 {
		b.SetString(r.Right()-12, r.Y+4, fmt.Sprintf(" ‹ %s/%s › ", clistyle.Fit(strconv.Itoa(p.page+1), 3, clistyle.AlignCenter, clistyle.TruncateEnd), clistyle.Fit(strconv.Itoa(p.pages), 3, clistyle.AlignCenter, clistyle.TruncateEnd)), a.role(clistyle.RoleLink))
	} else if a.liveKey("4") != nil {
		p.rankings = tui.NewRect(r.Right()-10, r.Y+4, 10, 1)
		b.SetString(p.rankings.X, p.rankings.Y, "4 Rankings", muted)
	}
}

package ops

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type flowEdge struct {
	flowRoute
	count, latest uint64
}

func (a *boardApp) flowName(id string) string {
	if m := a.snapshot().Roster.Members[id]; m != nil {
		return singleLine(m.Name)
	}
	return "#" + singleLine(id[:min(8, len(id))])
}
func (a *boardApp) harnessStyle(id string) tui.Style {
	member, listed := a.references.agents[id]
	if !listed {
		return a.role(clistyle.RoleText)
	}
	return a.role(clistyle.RoleText).Patch(providerStyle(a.look, member.hue))
}

func (f *liveFlow) rangeFor(n, cap int) (int, int) {
	f.pages = max(1, (n+cap-1)/cap)
	f.page = min(f.page, f.pages-1)
	return f.page * cap, min(n, (f.page+1)*cap)
}

type flowRoutes struct {
	globe          *globeLayout
	heat           heatLayout
	traffic        *exchangeTraffic
	history, live  []flowEdge
	sent, received map[string]uint64
	unknown        uint64
}

// Both modes use one traffic sample. Animation changes only the paint phase.
func (f *liveFlow) projectRoutes() *flowRoutes {
	if f.routes != nil && f.routes.traffic == f.traffic {
		return f.routes
	}
	unknown := uint64(0)
	var edges []flowEdge
	sent, received := map[string]uint64{}, map[string]uint64{}
	if data := f.traffic; data != nil {
		for _, e := range data.flows {
			if e.count == 0 {
				continue
			}
			if e.sender == nil || e.recipient == nil {
				unknown += e.count
				continue
			}
			key := flowRoute{*e.sender, *e.recipient}
			edges = append(edges, flowEdge{key, e.count, data.latest[key]})
			sent[key.from] += e.count
			received[key.to] += e.count
		}
	}
	slices.SortStableFunc(edges, func(a, b flowEdge) int { return cmp.Compare(b.count, a.count) })
	eligible := slices.Clone(edges)
	// Live sorts the same measured routes by freshness. Gains only drive motion.

	for i, e := range eligible {
		if bins := f.gains[e.flowRoute]; len(bins) > 0 {
			eligible[i].latest = max(e.latest, bins[len(bins)-1].at)
		}
	}
	slices.SortStableFunc(eligible, func(a, b flowEdge) int { return cmp.Or(cmp.Compare(b.latest, a.latest), cmp.Compare(b.count, a.count)) })
	f.routes = &flowRoutes{traffic: f.traffic, history: edges, live: eligible, sent: sent, received: received, unknown: unknown}
	return f.routes
}

func (a *boardApp) paintFlow(b *tui.Buffer, r, footer tui.Rect, u liveUsage) {
	f := &a.flow
	f.heat.hits = map[tui.Rect]flowRoute{}
	f.captionHit = tui.Rect{}
	f.members = f.members[:0]
	f.onScreen = f.onScreen[:0]
	f.heat.area = tui.Rect{}
	muted := a.role(clistyle.RoleMuted)
	title := a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	line := func(r tui.Rect, y uint16, s string, style tui.Style) {
		if !r.IsEmpty() && y < r.Bottom() {
			tui.PaintLeft(b, tui.NewRect(r.X, y, r.Width, 1), tui.StyledLine(s, style))
		}
	}
	controls := " H Live / History   ← → Page   Esc Back   q Quit"
	if a.bindings()["W"] == nil {
		controls = " W Range  " + controls
	}
	if f.view == flowGlobe {
		caption := "c Hide text"
		if a.hideFlowText {
			caption = "c Show text"
		}
		if footer.Width >= 13 && footer.Height > 0 {
			f.captionHit = tui.NewRect(footer.X+1, footer.Y, uint16(len(caption)), 1)
		}
		if footer.Width < 100 {
			controls = " " + caption + "   W Range   H History   ↑↓ Turn   ←→ Page   Esc Back"
			if a.bindings()["W"] != nil {
				controls = strings.Replace(controls, "   W Range", "", 1)
			}
		} else {
			controls = " " + caption + "  " + controls + "    ↑↓ Rotate   Traffic · newest →"
		}
	}
	for _, part := range []string{"    ● New   › Volume", "   1 Agents   2 Activity", "   ▰ TOK / " + a.liveWindowLabel() + "   ━ Messages / " + a.flowLabel() + "   ~ Partial"} {
		if clistyle.DisplayWidth(controls+part) <= int(footer.Width) {
			controls += part
		}
	}
	line(footer, footer.Y, tui.FitFooter(controls, "   ", int(footer.Width)), muted)
	if !f.captionHit.IsEmpty() {
		b.At(f.captionHit.X, f.captionHit.Y).SetStyle(a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold))
	}
	if r.IsEmpty() {
		return
	}
	// What Digest holds shows before, and without, any traffic.
	f.held = a.heldNow()
	branches := f.view == flowLines && len(f.held) > 0 && r.Width >= 72 && r.Height >= 12 && f.traffic != nil && len(f.projectRoutes().history) > 0
	if !branches && len(f.held) > 0 && r.Height >= 5 && r.Width >= 24 {
		a.paintFlowBay(b, takeTop(&r, 1), f.held)
	}
	if f.traffic == nil {
		label := " Reading exchange traffic…"
		if f.failed {
			label = " Flow unavailable · retrying"
		}
		line(r, r.Y, label, a.role(clistyle.RoleWaiting))
		return
	}
	routes := f.projectRoutes()
	total, unknown := f.total, routes.unknown
	edges, sent, received := routes.history, routes.sent, routes.received
	mode := "HISTORY " + a.flowLabel()
	live := !f.history
	if live {
		mode = "LIVE " + a.flowLabel()
	}
	extra, status := "", ""
	if a.liveWindow() > liveHourMS {
		status = "rounded to 30m · "
	}
	if f.failed {
		status = "STALE · retrying · "
		title = a.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold)
	}
	if unknown > 0 {
		extra = fmt.Sprintf(" (%d unnamed)", unknown)
	}
	stamp := time.UnixMilli(int64(f.traffic.observedAtMS)).In(a.zone()).Format("15:04:05 MST")
	summary := fmt.Sprintf(" %s   ╱   %s%d %s%s · %d %s", mode, status, total, plural(int(min(total, 2)), "message", "messages"), extra, len(edges), plural(len(edges), "route", "routes"))
	summaryWidth := int(r.Width)
	if branches {
		var held uint64
		for _, h := range f.held {
			held += h.count
		}
		hint := fmt.Sprintf("◷ %d held", held)
		if a.bindings()["h"] == nil {
			hint += " · h open"
		}
		summaryWidth -= clistyle.DisplayWidth(hint) + 2
		b.SetString(r.Right()-uint16(clistyle.DisplayWidth(hint))-1, r.Y, hint, a.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold))
		summary = fitCaption(summary, summaryWidth)
	}
	for _, part := range []string{fmt.Sprintf("   ╱   %d %s → %d %s", len(sent), plural(len(sent), "sender", "senders"), len(received), plural(len(received), "receiver", "receivers")), "   ╱   " + stamp} {
		if clistyle.DisplayWidth(summary+part) <= summaryWidth {
			summary += part
		}
	}
	line(r, r.Y, summary, title)
	if r.Height < 4 {
		return
	}
	if len(edges) == 0 {
		if f.view == flowGlobe && r.Height >= 10 && r.Width >= 40 {
			a.paintFlowGlobe(b, r, sent, received, live, u)
			return
		}
		line(r, r.Y+2, " No identified routes in this window.", muted)
		if r.Height >= 8 && r.Width >= 45 {
			a.paintAgentPanel(b, tui.NewRect(r.X, r.Y+4, r.Width, 4), u, 0, false)
		}
		return
	}
	eligible := edges
	if live {
		eligible = routes.live
	}
	bottom := r.Height - 2
	if r.Height >= 16 && r.Width >= 56 {
		minimum := uint16(3)
		if r.Width >= 88 {
			minimum = 5
		}
		bottom = min(7, max(minimum, r.Height/5))
	}
	table := tui.NewRect(r.X, r.Bottom()-bottom, r.Width, bottom)
	r.Height -= bottom
	compact := r.Height <= 3 || r.Width < 40
	if !compact {
		if f.view == flowGlobe && r.Height >= 10 {
			a.paintFlowGlobe(b, r, sent, received, live, u)
		} else {
			a.paintFlowGraph(b, r, eligible, sent, received, live, u)
		}
		if table.Width >= 88 && bottom >= 5 {
			a.paintHeat(b, table, routes, total-unknown)
			return
		}
	} else {
		edges = eligible
	}
	label := " HOT ROUTES   /   messages in " + a.flowLabel()
	limit := max(1, int(bottom)-1)
	start, end := 0, min(len(edges), limit)
	if compact {
		start, end = f.rangeFor(len(edges), limit)
		label = fmt.Sprintf(" %s · %d/%d · %d %s", mode, f.page+1, f.pages, len(edges), plural(len(edges), "route", "routes"))
	}
	line(table, table.Y, label, title)
	var peak uint64
	for _, edge := range edges {
		peak = max(peak, edge.count)
	}
	for i, e := range edges[start:end] {
		y := table.Y + 1 + uint16(i)
		row := table
		if r.Width >= 56 {
			bar := r.Width / 3
			paintBurnBar(b, r.X, y, bar, e.count, peak, a.harnessStyle(e.from), a.role(clistyle.RoleDim))
			row.X += bar
			row.Width -= bar
		}
		count := fmt.Sprintf("  %d", e.count)
		from, to := fitPair(a.flowName(e.from), a.flowName(e.to), int(row.Width)-4-len(count))
		line(row, y, " "+from+" → "+to+count, a.role(clistyle.RoleText))
		x := row.X + 1
		for i, id := range []string{e.from, e.to} {
			w := clistyle.DisplayWidth([]string{from, to}[i])
			if int(x)+w > int(row.Right()) {
				break
			}
			a.flowMember(b, tui.NewRect(x, y, uint16(w), 1), id)
			x += uint16(w) + 3
		}
	}
}

func (a *boardApp) paintFlowGraph(b *tui.Buffer, r tui.Rect, edges []flowEdge, sent, received map[string]uint64, live bool, u liveUsage) {
	rows := int(r.Height) - 3
	start, end := a.flow.rangeFor(len(edges), min(14, max(2, rows/2)))
	shown := edges[start:end]
	pick := a.flow.heat.selected()
	traced := slices.IndexFunc(shown, func(e flowEdge) bool { return e.flowRoute == pick })
	tracing := traced >= 0
	if tracing {
		span, pin := a.flowLabel(), ""
		if a.flow.heat.pinned == pick {
			pin = "◆ "
		}
		count := fmt.Sprintf("   ·   %d msgs / %s", shown[traced].count, span)
		from, to := fitPair(a.flowName(pick.from), a.flowName(pick.to), int(r.Width)-5-clistyle.DisplayWidth(pin+count))
		label := pin + from + " ━━▸ " + to + count
		b.SetString(r.X, r.Y+1, clistyle.Fit(label, int(r.Width), clistyle.AlignCenter, clistyle.TruncateEnd), a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold))
	}
	wide := r.Width >= 108
	side := min(r.Width/4, 23)
	if wide {
		side = min(r.Width/4, 38)
	}
	x, right := r.X+side, r.Right()-side-1
	// All incoming curves meet before the receiver. A stopped queue
	// belongs to that receiver, never to an arbitrary sender.
	fork := right
	if a.flow.view == flowLines && r.Width >= 72 && len(a.flow.held) > 0 && rows >= 2*len(shown) {
		for _, e := range shown {
			if slices.ContainsFunc(a.flow.held, func(h flowHeld) bool { return h.target.Identity == e.to }) {
				fork -= min(14, r.Width/7)
				break
			}
		}
	}
	axis := fmt.Sprintf(" %d/%d %s  ‹ %d/%d › ", len(shown), len(edges), plural(len(edges), "route", "routes"), a.flow.page+1, a.flow.pages)
	mid := x + satSub16(right-x, uint16(utf8.RuneCountInString(axis)))/2
	b.SetString(mid, r.Y+2, axis, a.role(clistyle.RoleMuted))
	positions := [2]map[string]uint16{{}, {}}
	for k, counts := range []map[string]uint64{sent, received} {
		var ids []string
		for _, e := range shown {
			id := e.from
			if k == 1 {
				id = e.to
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		slices.SortStableFunc(ids, func(i, j string) int { return cmp.Compare(counts[j], counts[i]) })
		col, heading, volume, arrow, at := r.X, "SENDER", " OUT ", "◆", x-1
		if k == 1 {
			col, heading, volume, arrow, at = right+3, "RECEIVER", "  IN ", "▶", right+1
		}
		volume += a.flowLabel()
		width := side - 9
		if wide {
			width -= 8
			b.SetString(col+width, r.Y+2, " TOK "+a.liveWindowLabel(), a.role(clistyle.RoleMuted))
		}
		strong := a.role(clistyle.RoleText).WithModifier(tui.ModifierBold)
		b.SetString(col, r.Y+2, heading, strong)
		if len(volume) > 7 {
			volume = strings.Replace(volume, "  IN ", " IN ", 1)
		}
		b.SetString(min(col+side-9, r.Right()-uint16(len(volume))), r.Y+2, volume, strong)
		for j, id := range ids {
			y := r.Y + 3 + uint16((2*j+1)*rows/(2*len(ids)))
			positions[k][id] = y
			hue := a.harnessStyle(id)
			if tracing {
				hue = a.role(clistyle.RoleDim)
				if k == 0 && id == pick.from || k == 1 && id == pick.to {
					hue = a.role(clistyle.RoleAccent)
				}
			}
			strong := hue.WithModifier(tui.ModifierBold)
			b.SetString(col, y, fit(a.flowName(id), int(width)), strong)
			b.SetString(col+side-9, y, fmt.Sprintf("%7s", liveCompact(counts[id])), strong)
			b.SetString(at, y, arrow, strong)
			nameArea := tui.NewRect(col, y, width, 1)
			if fork == right {
				a.flowMember(b, nameArea, id)
			} else {
				a.flowEndpoint(b, nameArea, id, false)
				if k == 1 {
					b.SetString(fork+1, y, strings.Repeat("─", int(right-fork)), hue)
					a.paintLineQueue(b, tui.NewRect(fork+1, y-1, right-fork, 1), id)
				}
			}
			a.flowMember(b, tui.NewRect(at, y, 1, 1), id)
			reading, known := u.rows[id]
			if wide {
				tok := "·"
				ink := a.role(clistyle.RoleMuted)
				if known {
					tok = liveCompact(reading.tokens)
					if reading.partial {
						tok = "~" + tok
					}
					if reading.tokens > 0 {
						ink = strong
					}
				}
				b.SetString(col+width, y, fmt.Sprintf("%8s", tok), ink)
			}
			if rows >= len(ids)*2 && y+1 < r.Bottom() {
				length, left := side-3, col
				dim := a.role(clistyle.RoleDim)
				if wide {
					length = (side - 4) / 2
					left += length + 1
					if known {
						paintBurnBar(b, col, y+1, length, reading.tokens, u.peak, a.ageInk(a.harnessStyle(id), u.latest[id]), dim)
						a.addSweep(b, tui.NewRect(col, y+1, length, 1), a.burnTime(id))
					} else {
						b.SetString(col, y+1, strings.Repeat("·", int(length)), dim)
					}
				}
				used := int(math.Ceil(float64(counts[id]) * float64(length) / float64(counts[ids[0]])))
				b.SetString(left, y+1, strings.Repeat("━", used), hue)
				b.SetString(left+uint16(used), y+1, strings.Repeat("─", int(length)-used), dim)
			}
		}
	}
	// A traced route stays on top even when a busier path crosses it.
	if traced > 0 {
		shown = slices.Clone(shown)
		copy(shown[1:traced+1], shown[:traced])
		shown[0] = edges[start+traced]
	}
	for _, e := range slices.Backward(shown) {
		hue := a.harnessStyle(e.from)
		if live {
			hue = a.ageInk(hue, e.latest)
		}
		if tracing {
			hue = a.role(clistyle.RoleDim)
			if e.flowRoute == pick {
				hue = a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
			}
		}
		path := drawFlowPath(b, x, fork, r.Y, positions[0][e.from], positions[1][e.to], hue)
		for col := fork + 1; col <= right; col++ {
			if at, ok := b.IndexOf(col, positions[1][e.to]); ok {
				path = append(path, at)
			}
		}
		if len(path) > 0 {
			a.addFlowRoute(path, e, live, tracing && e.flowRoute != pick)
		}
	}
}

// Each cell carries a 2×4 braille grid. Combine dots where routes cross.
func drawFlowPath(b *tui.Buffer, x, end, top, from, to uint16, hue tui.Style) []int {
	span := int(end - x)
	path := make([]int, 0, span+1)
	steps := max(span*2, int(math.Abs(float64(from)-float64(to)))*6)
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		bend := t * t * (3 - 2*t)
		arch := 0.0
		if from == to && from > top+4 {
			arch = 1.4 * 4 * t * (1 - t)
		}
		py := int(math.Round((float64(from)+(float64(to)-float64(from))*bend-arch)*4 + 1.5))
		px := i * (2*span + 1) / steps
		at, ok := b.IndexOf(x+uint16(px/2), uint16(py/4))
		if !ok {
			continue
		}
		if len(path) == 0 || path[len(path)-1] != at {
			path = append(path, at)
		}
		flowDot(&b.Content[at], px, py, hue)
	}
	return path
}

// Share the finite braille alphabet across chart strokes and moving crests.
var flowBraille = func() [256]string {
	var glyphs [256]string
	for i := range glyphs {
		glyphs[i] = string(rune(0x2800 + i))
	}
	return glyphs
}()

func flowDot(cell *tui.BufferCell, px, py int, hue tui.Style) {
	prev, _ := utf8.DecodeRuneInString(cell.Symbol)
	if prev < 0x2800 || prev >= 0x2900 {
		prev = 0x2800
	}
	bit := [...]rune{1, 2, 4, 64, 8, 16, 32, 128}[px%2*4+py%4]
	cell.SetSymbol(flowBraille[(prev-0x2800)|bit])
	cell.SetStyle(hue)
}

func (a *boardApp) paintLineQueue(b *tui.Buffer, r tui.Rect, id string) {
	for _, h := range a.flow.held {
		if h.target.Identity != id {
			continue
		}
		ink := a.role(h.role).WithModifier(tui.ModifierBold)
		if a.digest.hover != nil && *a.digest.hover == h.target {
			ink = ink.WithModifier(tui.ModifierUnderlined)
		}
		count := fmt.Sprint(h.count)
		if len(count) > int(r.Width)-5 {
			count = liveCompact(h.count)
		}
		// Each stationary envelope represents one message. Overflow keeps
		// the numeric total visible even on a crowded graph.
		capacity := min(6, int(r.Width)-4-len(count))
		if capacity < 1 {
			return
		}
		n := int(min(h.count, uint64(capacity)))
		packets := strings.Repeat("◇", n)
		if h.count > uint64(n) {
			packets = strings.Repeat("◇", n-1) + "…"
		}
		label := "╭─" + packets + " " + h.mark + count
		b.SetString(r.X, r.Y, label, ink)
		b.SetString(r.X, r.Y+1, "┴", ink)
		r.Width = uint16(clistyle.DisplayWidth(label))
		a.digest.painting = append(a.digest.painting, heldCell{r, r, h.target, h.name})
		a.pulse.queues = append(a.pulse.queues, tui.NewRect(r.X+2, r.Y, uint16(n), 1))
		return
	}
}

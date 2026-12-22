package ops

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type flowHeat struct {
	area            tui.Rect
	hits            map[tui.Rect]flowRoute
	page, pages     int
	hovered, pinned flowRoute
}

func (h *flowHeat) selected() flowRoute {
	// Hover is a paint cue only. It never takes ownership of the scene.
	return h.pinned
}

func (a *boardApp) flowMouse(e tui.MouseEvent) {
	h := &a.flow.heat
	at := tui.Position{X: e.Column, Y: e.Row}
	if m, ok := a.flow.memberAt(at); ok {
		h.hovered = flowRoute{}
		if left(e, tui.MouseDown) {
			a.flowTalk(m)
		}
		return
	}
	var hit flowRoute
	for r, key := range h.hits {
		if r.Contains(at) {
			hit = key
			break
		}
	}
	// The topmost visible curve wins at crossings. Use the same geometry
	// as replay so the moving chevron is also a target.
	if hit == (flowRoute{}) && a.screen.Contains(at) {
		index := int(at.Y-a.screen.Y)*int(a.screen.Width) + int(at.X-a.screen.X)
		for _, r := range slices.Backward(a.pulse.routes) {
			if slices.Contains(r.path, index) {
				hit = r.key
				break
			}
		}
	}
	if e.Kind == tui.MouseMoved {
		h.hovered = hit
		return
	}
	if !h.area.Contains(at) && (hit == (flowRoute{}) || e.Kind != tui.MouseDown) {
		return
	}
	switch {
	case left(e, tui.MouseDown):
		if !h.area.Contains(at) && a.flowRouteMenu(hit, at) {
			return
		}
		h.hovered = flowRoute{}
		if h.pinned == hit {
			hit = flowRoute{}
		}
		h.pinned = hit
	case e.Kind == tui.MouseDown && e.Button == tui.MouseRight:
		h.pinned, h.hovered = flowRoute{}, flowRoute{}
	case e.Kind == tui.MouseScrollDown:
		h.page = (h.page + 1) % h.pages
	case e.Kind == tui.MouseScrollUp:
		h.page = (h.page + h.pages - 1) % h.pages
	}
}

type flowBins [24]uint64

func (cells *flowBins) add(bins []flowGain, now uint64, window TokenWindow) {
	for _, g := range bins {
		age := satSub64(now, g.at) / (uint64(window) / 24)
		if age >= 24 {
			continue
		}
		cells[23-age] += g.n
	}
}

func flowSpark(bins []flowGain, now uint64, window TokenWindow) (string, uint64) {
	var cells flowBins
	cells.add(bins, now, window)
	return cells.spark()
}

func (cells flowBins) spark() (string, uint64) {
	var total, peak uint64
	for _, v := range cells {
		total += v
		peak = max(v, peak)
	}
	var s strings.Builder
	for _, v := range cells {
		if v == 0 {
			s.WriteRune('·')
		} else {
			s.WriteRune([]rune(" ▁▂▃▄▅▆▇█")[ceilDiv(v*8, peak)])
		}
	}
	return s.String(), total
}

// observedSpark is the observed gain in the live window, as of a.nowMS.
func (a *boardApp) observedSpark() (string, uint64) {
	var cells flowBins
	for _, bins := range a.flow.gains {
		cells.add(bins, a.nowMS, a.liveWindow())
	}
	return cells.spark()
}

// The separator below the live panel keeps the same position on every tab.
func (a *boardApp) paintObserved(b *tui.Buffer, y uint16) {
	spark, observed := a.observedSpark()
	a.markAt(spark+fmt.Sprint(observed), func() string { spark, observed := a.observedSpark(); return spark + fmt.Sprint(observed) })
	label := "OBS  ·  " + a.liveWindowLabel()
	if observed > 0 {
		label = "OBS +" + liveCompact(observed) + "  /  " + a.liveWindowLabel()
	}
	ink := a.role(clistyle.RoleLink)
	if a.flow.failed {
		label = "OBS  ·  stale"
		ink = a.role(clistyle.RoleDim)
	}
	x := b.Area.Right() - 48
	// History and observed gains overlap. Never add them or spread a
	// half-hour count over the finer live bins. Prefer history to a blank
	// strip, and show both on a wide panel as soon as a gain arrives.
	if len(a.flow.buckets) > 0 && (observed == 0 || b.Area.Width >= 120) {
		a.paintMessageHistory(b, x, y, ink)
		if observed == 0 {
			a.pulse.rail.area.Width = x - b.Area.X
			return
		}
		x -= 48
	}
	a.pulse.rail.area.Width = x - b.Area.X
	b.SetString(x, y, fit(" "+label, 24), a.role(clistyle.RoleMuted))
	b.SetString(x+24, y, spark, ink)
}

func (a *boardApp) paintMessageHistory(b *tui.Buffer, x, y uint16, ink tui.Style) {
	f := &a.flow
	label := " MSG " + a.flowLabel() + " " + liveCompact(f.total)
	if f.failed {
		label = " MSG " + a.flowLabel() + " · stale"
	}
	b.SetString(x, y, fit(label, 24), a.role(clistyle.RoleMuted))
	// Assign each UTC bucket exactly once, including both partial edges.
	var bins flowBins
	for i, n := range f.buckets {
		bins[i*len(bins)/len(f.buckets)] += n
	}
	spark, _ := bins.spark()
	b.SetString(x+24, y, spark, ink)
}

// One traffic projection owns the heat bands for the last viewport.
// Live and history share these rows, independently of the graph mode.
type heatLayout struct {
	columns, height, pages int
	rows                   []string
	targets                [][]string
}

func (routes *flowRoutes) heatBands(cap, height int) *heatLayout {
	h := &routes.heat
	if h.columns == cap && h.height == height {
		return h
	}
	edges := routes.history
	var rows []string
	var targets [][]string
	bands := map[string]int{}
	seen := map[struct {
		band int
		id   string
	}]bool{}
	for _, e := range edges {
		band, ok := bands[e.from]
		if !ok {
			band = len(rows) / height
			bands[e.from] = band
			rows = append(rows, e.from)
			if band == len(targets) {
				targets = append(targets, nil)
			}
		}
		key := struct {
			band int
			id   string
		}{band, e.to}
		if !seen[key] {
			seen[key] = true
			targets[band] = append(targets[band], e.to)
		}
	}
	h.pages = 0
	for _, cols := range targets {
		h.pages += (len(cols) + cap - 1) / cap
	}
	h.columns, h.height, h.rows, h.targets = cap, height, rows, targets
	return h
}

func (a *boardApp) paintHeat(b *tui.Buffer, r tui.Rect, routes *flowRoutes, total uint64) {
	edges := routes.history
	h := &a.flow.heat
	h.area = r
	if h.hits == nil {
		h.hits = map[tui.Rect]flowRoute{}
	}
	detail := min(52, max(30, int(r.Width)/3))
	available := int(r.Width) - 18 - detail
	cap, height := max(1, available/11), int(r.Height)-1
	layout := routes.heatBands(cap, height)
	h.pages = layout.pages
	rows, targets := layout.rows, layout.targets
	h.page = min(h.page, h.pages-1)
	band, page := 0, h.page
	for page >= (len(targets[band])+cap-1)/cap {
		page -= (len(targets[band]) + cap - 1) / cap
		band++
	}
	rows = rows[band*height : min((band+1)*height, len(rows))]
	cols := targets[band][page*cap : min((page+1)*cap, len(targets[band]))]
	data := a.flow.traffic
	if n, _ := data.count(h.pinned.from, h.pinned.to); n == 0 {
		h.pinned = flowRoute{}
	}
	if n, _ := data.count(h.hovered.from, h.hovered.to); n == 0 {
		h.hovered = flowRoute{}
	}
	active := h.selected()
	if active == (flowRoute{}) {
		for _, edge := range edges {
			if slices.Contains(rows, edge.from) && slices.Contains(cols, edge.to) {
				active = edge.flowRoute
				break
			}
		}
	}
	title := a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	muted, dim := a.role(clistyle.RoleMuted), a.role(clistyle.RoleDim)
	b.SetString(r.X, r.Y, "HOT ROUTES "+a.flowLabel(), title)
	for j, id := range rows {
		b.SetString(r.X, r.Y+1+uint16(j), fit(a.flowName(id), 15), a.harnessStyle(id))
		a.flowMember(b, tui.NewRect(r.X, r.Y+1+uint16(j), 15, 1), id)
	}
	peak := edges[0].count
	for i, to := range cols {
		x := r.X + 16 + uint16(i*available/len(cols))
		w := (i+1)*available/len(cols) - i*available/len(cols) - 1
		style := muted
		if active.to == to {
			style = title
		}
		b.SetString(x, r.Y, fit(a.flowName(to), w), style)
		a.flowMember(b, tui.NewRect(x, r.Y, uint16(w), 1), to)
		for j, from := range rows {
			y := r.Y + 1 + uint16(j)
			n, _ := data.count(from, to)
			if n == 0 {
				b.SetString(x, y, "·", dim)
				continue
			}
			v := strconv.FormatUint(n, 10)
			if n >= 10000 {
				v = liveCompact(n)
			}
			space := w - min(max(4, len(v)), w-2) - 1
			ratio := float64(n) / float64(peak)
			heat := int(math.Ceil(math.Sqrt(ratio) * float64(space)))
			key := flowRoute{from, to}
			color := a.harnessStyle(from)
			if key == h.hovered {
				color = color.WithModifier(tui.ModifierUnderlined | tui.ModifierBold)
			}
			if key == active {
				color = a.look.selection().WithModifier(tui.ModifierBold)
			}
			glyph := []rune("░▒▓█")[min(3, int(ratio*4))]
			b.SetString(x, y, fit(strings.Repeat(string(glyph), heat)+strings.Repeat(" ", space-heat)+fmt.Sprintf(" %4s", v), w), color)
			h.hits[tui.NewRect(x, y, uint16(w), 1)] = key
		}
	}
	x := r.Right() - uint16(detail)
	for y := r.Y; y < r.Bottom(); y++ {
		b.SetString(x-2, y, "│", dim)
	}
	line := func(row uint16, text string, style tui.Style) { b.SetString(x, r.Y+row, fit(text, detail), style) }
	pin, hint := "", "Click cell to pin"
	if h.pinned != (flowRoute{}) {
		pin, hint = "◆ ", "Click to unpin"
	}
	from, to := fitPair(a.flowName(active.from), a.flowName(active.to), detail-3-clistyle.DisplayWidth(pin))
	line(0, pin+from+" → "+to, title)
	n, _ := data.count(active.from, active.to)
	line(1, fmt.Sprintf("%d msgs · %.1f%% of volume", n, 100*float64(n)/float64(total)), a.role(clistyle.RoleText))
	spark, gain := flowSpark(a.flow.gains[active], a.nowMS, a.liveWindow())
	a.markAt(spark+fmt.Sprint(gain), func() string {
		spark, gain := flowSpark(a.flow.gains[active], a.nowMS, a.liveWindow())
		return spark + fmt.Sprint(gain)
	})
	status := fmt.Sprintf("+%d observed · %s", gain, a.liveWindowLabel())
	if gain == 0 || a.flow.failed {
		status = "No observed gain · " + a.liveWindowLabel()
		spark = strings.Repeat("╌", 24)
	}
	if a.flow.failed {
		status = "Stale · retrying"
	}
	line(2, status, muted)
	line(3, spark, a.role(clistyle.RoleWorking))
	if r.Height >= 6 {
		line(4, "░ low   ▒   ▓   █ peak", muted)
	}
	line(r.Height-1, fmt.Sprintf("%s · wheel %d/%d", hint, h.page+1, h.pages), muted)
}

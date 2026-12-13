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

func (h *flowHeat) mouse(e tui.MouseEvent) {
	at := tui.Position{X: e.Column, Y: e.Row}
	var hit flowRoute
	for r, key := range h.hits {
		if r.Contains(at) {
			hit = key
			break
		}
	}
	if e.Kind == tui.MouseMoved {
		if h.pinned == (flowRoute{}) {
			h.hovered = hit
		}
		return
	}
	if !h.area.Contains(at) {
		return
	}
	switch {
	case left(e, tui.MouseDown):
		h.hovered = hit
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

func flowSpark(bins []flowGain, now uint64) (string, uint64) {
	var cells [24]uint64
	var total, peak uint64
	for _, g := range bins {
		age := satSub64(now, g.at) / 5000
		if age >= 24 {
			continue
		}
		cells[23-age] += g.n
		peak = max(peak, cells[23-age])
		total += g.n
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

func (a *boardApp) paintHeat(b *tui.Buffer, r tui.Rect, edges []flowEdge, total uint64) {
	h := &a.flow.heat
	h.area = r
	h.hits = map[tui.Rect]flowRoute{}
	detail := min(52, max(30, int(r.Width)/3))
	available := int(r.Width) - 18 - detail
	cap, height := max(1, available/11), int(r.Height)-1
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
	active := h.pinned
	if active == (flowRoute{}) {
		for _, edge := range edges {
			if slices.Contains(rows, edge.from) && slices.Contains(cols, edge.to) {
				if active == (flowRoute{}) || edge.flowRoute == h.hovered {
					active = edge.flowRoute
				}
			}
		}
	}
	title := a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	muted, dim := a.role(clistyle.RoleMuted), a.role(clistyle.RoleDim)
	b.SetString(r.X, r.Y, "HOT ROUTES 1h →", title)
	for j, id := range rows {
		b.SetString(r.X, r.Y+1+uint16(j), fit(a.flowName(id), 15), a.harnessStyle(id))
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
	pin, hint := "", "Hover / click pin"
	if h.pinned != (flowRoute{}) {
		pin, hint = "◆ ", "Click to unpin"
	}
	line(0, pin+a.flowName(active.from)+" → "+a.flowName(active.to), title)
	n, _ := data.count(active.from, active.to)
	line(1, fmt.Sprintf("%d msgs · %.1f%% of volume", n, 100*float64(n)/float64(total)), a.role(clistyle.RoleText))
	spark, gain := flowSpark(a.flow.gains[active], a.nowMS)
	status := fmt.Sprintf("+%d observed · 2m", gain)
	if gain == 0 || a.flow.failed {
		status = "No observed gain · 2m"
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

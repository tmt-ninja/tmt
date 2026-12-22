package ops

import (
	"fmt"
	"math"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type globePosition struct{ x, y, z float64 }

func (p globePosition) pixel(r tui.Rect) (int, int) {
	scale := 3 / (3 - p.z)
	axis := func(v float64, width int) int {
		return int(math.Round(max(0, min(1, 0.5+0.46*v*scale)) * float64(width-1)))
	}
	return axis(p.x, 2*int(r.Width)), axis(p.y, 4*int(r.Height))
}

func (p globePosition) project(r tui.Rect) tui.Position {
	x, y := p.pixel(r)
	return tui.Position{X: r.X + uint16(x/2), Y: r.Y + uint16(y/4)}
}

func globePoint(latitude, longitude float64) globePosition {
	return globePosition{math.Cos(latitude) * math.Sin(longitude), math.Sin(latitude), math.Cos(latitude) * math.Cos(longitude)}
}

const globeLabels = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+="

// Pack whole routes so a boundary can never separate a sender from its
// receiver. Most workspaces fit on a single globe, even with many routes.
func (f *liveFlow) globePage(edges []flowEdge, height uint16) ([]flowEdge, []string) {
	limit := max(2, min(len(globeLabels), 2*int(height)))
	var page []flowEdge
	var ids []string
	f.pages = 0
	for len(edges) > 0 {
		members := make(map[string]bool)
		n := 0
		for _, e := range edges {
			size := len(members)
			if !members[e.from] {
				size++
			}
			if !members[e.to] && e.to != e.from {
				size++
			}
			if size > limit {
				break
			}
			members[e.from], members[e.to] = true, true
			n++
		}
		if f.pages == f.page || n == len(edges) && f.pages < f.page {
			page, ids = edges[:n], sortedKeys(members)
		}
		f.pages++
		edges = edges[n:]
	}
	f.pages = max(1, f.pages)
	f.page = min(f.page, f.pages-1)
	return page, ids
}

// Only the node geometry is stable. Age, trace, labels and flights are
// painted from the current frame even when the camera has not moved.
type globeLayout struct {
	plot                  tui.Rect
	live                  bool
	page, pages, rotation int
	edges                 []flowEdge
	points                map[string]globePosition
	node                  map[string]tui.Position
	occupied              map[tui.Position]bool
	names                 [2][]string
	letters               map[string]string
}

func (f *liveFlow) globeLayout(plot tui.Rect, live bool) *globeLayout {
	routes := f.projectRoutes()
	g := routes.globe
	if g != nil && g.plot == plot && g.live == live && g.page == f.page && g.rotation == f.rotation {
		f.pages = g.pages
		return g
	}
	edges := routes.history
	if live {
		edges = routes.live
	}
	edges, ids := f.globePage(edges, plot.Height)
	angle := float64(f.rotation) * math.Pi / 12
	points := map[string]globePosition{}
	node := map[string]tui.Position{}
	occupied := map[tui.Position]bool{}
	// The golden angle spreads sorted identities over equal-area bands.
	for i, id := range ids {
		lat := math.Asin(2*(float64(i)+0.5)/float64(len(ids)) - 1)
		p := globePoint(lat, float64(i)*math.Pi*(3-math.Sqrt(5))+angle)
		points[id] = p
		at := p.project(plot)
		// Keep a two-cell node and its identity marker together.
		at.X = min(at.X, plot.Right()-2)
		for shift := uint16(0); shift < plot.Width; shift++ {
			x := plot.X + (at.X-plot.X+shift)%plot.Width
			if x+1 < plot.Right() && !occupied[tui.Position{X: x, Y: at.Y}] && !occupied[tui.Position{X: x + 1, Y: at.Y}] {
				at.X = x
				break
			}
		}
		node[id] = at
		occupied[at], occupied[tui.Position{X: at.X + 1, Y: at.Y}] = true, true
	}
	// Divide by projected x before sorting vertically. The two legends
	// stay balanced even when a rotation moves several nodes across x=0.
	order := slices.Clone(ids)
	slices.SortStableFunc(order, func(l, r string) int { return int(node[l].X) - int(node[r].X) })
	names := [2][]string{order[:len(order)/2], order[len(order)/2:]}
	for _, half := range names {
		slices.SortStableFunc(half, func(l, r string) int { return int(node[l].Y) - int(node[r].Y) })
	}
	letters := make(map[string]string, len(ids))
	for i, id := range ids {
		letters[id] = string(globeLabels[i])
	}
	routes.globe = &globeLayout{plot: plot, live: live, page: f.page, pages: f.pages, rotation: f.rotation, edges: edges, points: points, node: node, occupied: occupied, names: names, letters: letters}
	return routes.globe
}

func (a *boardApp) paintFlowGlobe(b *tui.Buffer, r tui.Rect, sent, received map[string]uint64, live bool, usage liveUsage) {
	takeTop(&r, 1)
	title := takeTop(&r, 1)
	if r.Height >= 20 && r.Width >= 100 {
		a.paintTrafficMeter(b, takeTop(&r, 1), live)
	}
	f := &a.flow
	side := min(uint16(25), r.Width/4)
	plot := tui.NewRect(r.X+side, r.Y, r.Width-2*side, r.Height)
	if diameter := min(int(plot.Height)*11/5, max(20, int(plot.Width)-8)); int(plot.Width) > diameter {
		plot.X += (plot.Width - uint16(diameter)) / 2
		plot.Width = uint16(diameter)
	}
	// Keep the sphere round in tall panes. The legends and the traffic
	// field still use the full height.
	if h := uint16(int(plot.Width) * 5 / 11); plot.Height > h {
		plot.Y += (plot.Height - h) / 2
		plot.Height = h
	}
	layout := f.globeLayout(plot, live)
	edges := layout.edges
	pick := f.heat.selected()
	tracing := false
	hint := fmt.Sprintf("%d %s   ·   %d %s   ‹ %d/%d ›", len(layout.node), plural(len(layout.node), "agent", "agents"), len(edges), plural(len(edges), "route", "routes"), f.page+1, f.pages)
	if a.flowCanEcho() {
		for _, e := range edges {
			if text := a.echoText(e); text != "" {
				hint = fmt.Sprintf("‹ %d/%d ›   %s → %s   %s", f.page+1, f.pages, a.flowName(e.from), a.flowName(e.to), text)
				break
			}
		}
	}
	if len(edges) == 0 {
		hint = "No identified routes in this window."
	}
	for _, e := range edges {
		if e.flowRoute == pick {
			tracing = true
			mark, count := "", fmt.Sprintf("   ·   %d msgs", e.count)
			if pick == f.heat.pinned {
				mark = "◆ "
			}
			from, to := fitPair(a.flowName(e.from), a.flowName(e.to), int(title.Width)-3-clistyle.DisplayWidth(mark+count))
			hint = mark + from + " ▸ " + to + count
			break
		}
	}
	b.SetString(title.X, title.Y, clistyle.Fit(hint, int(title.Width), clistyle.AlignCenter, clistyle.TruncateEnd), a.role(clistyle.RoleMuted))
	angle := float64(a.flow.rotation) * math.Pi / 12
	dim := a.role(clistyle.RoleDim).WithModifier(tui.ModifierDim)
	dot := func(p globePosition, ink tui.Style) {
		x, y := p.pixel(plot)
		flowDot(b.At(plot.X+uint16(x/2), plot.Y+uint16(y/4)), x, y, ink)
	}
	// The visible cap ends at z=1/3 for a camera three radii away.
	radius := 3 / math.Sqrt(8)
	for i := range 120 {
		t := float64(i-60) * math.Pi / 120
		for j := -2; j <= 2; j++ {
			if p := globePoint(float64(j)*math.Pi/6, t); p.z >= 1.0/3 {
				dot(p, dim)
			}
		}
		for j := range 12 {
			if p := globePoint(t, float64(j)*math.Pi/6+angle); p.z >= 1.0/3 {
				dot(p, dim)
			}
		}
	}
	rim := a.role(clistyle.RoleLink).WithModifier(tui.ModifierDim)
	steps := 4 * (int(plot.Width) + 2*int(plot.Height))
	for i := range steps {
		t := 2 * math.Pi * float64(i) / float64(steps)
		dot(globePosition{radius * math.Cos(t), radius * math.Sin(t), 0}, rim)
	}
	points, node, occupied := layout.points, layout.node, layout.occupied
	// Reserve only the actual legend columns. On narrow screens the
	// projection's full margin would leave no text near the pointer.
	if len(f.traffic.signals) > 0 {
		legend := 10
		for _, names := range layout.names {
			for _, id := range names {
				legend = max(legend, 3+clistyle.DisplayWidth(a.flowName(id)))
				if int(r.Height) >= len(names)*2 {
					legend = max(legend, 1+clistyle.DisplayWidth(fmt.Sprintf("  ↑%d ↓%d", sent[id], received[id])))
				}
			}
		}
		side = uint16(min(int(side), legend))
	}
	for sideIndex, names := range layout.names {
		x := r.X
		if sideIndex == 1 {
			x = r.Right() - side
		}
		for j, id := range names {
			y := r.Y + uint16((2*j+1)*int(r.Height)/(2*len(names)))
			letter := layout.letters[id]
			style := a.harnessStyle(id)
			mark := "◆"
			nodeStyle := style.WithoutModifier(tui.ModifierDim)
			if points[id].z < 1.0/3 {
				mark = "◇"
				nodeStyle = style.WithModifier(tui.ModifierDim)
			}
			at := node[id]
			if tracing && pick.from != id && pick.to != id {
				style, nodeStyle = dim, dim
			}
			b.SetString(at.X, at.Y, mark+letter, nodeStyle.WithModifier(tui.ModifierBold))
			b.SetString(x, y, fit(letter+" "+a.flowName(id), int(side)-1), style.WithModifier(tui.ModifierBold))
			a.flowMember(b, tui.NewRect(at.X, at.Y, 2, 1), id)
			a.flowMember(b, tui.NewRect(x, y, side-1, 1), id)
			if int(r.Height) >= len(names)*2 && y+1 < r.Bottom() {
				b.SetString(x, y+1, fit(fmt.Sprintf("  ↑%d ↓%d", sent[id], received[id]), int(side)-1), style)
			}
		}
	}
	a.paintFlowEchoes(b, r, plot, layout, side, usage, tracing)
	moving := a.motionEnabled()
	for _, edge := range slices.Backward(edges) {
		from, to := points[edge.from], points[edge.to]
		path := make([]int, 0, plot.Width)
		back := make([]bool, 0, plot.Width)
		steps := int(plot.Width) * 2
		subdued := tracing && edge.flowRoute != pick
		ink := a.harnessStyle(edge.from)
		if live {
			ink = a.ageInk(ink, edge.latest)
		}
		for i := 1; i < steps; i++ {
			t := float64(i) / float64(steps)
			wave := math.Sin(t * math.Pi)
			p := globePosition{from.x + (to.x-from.x)*t, from.y + (to.y-from.y)*t, from.z + (to.z-from.z)*t}
			if edge.from == edge.to {
				// Loop inward so a self-message still has a visible path.
				p.x += 0.14*math.Sin(t*2*math.Pi) - 0.32*from.x*wave
				p.y += math.Copysign(0.3*wave, -from.y)
			} else {
				p.x += wave * (to.y - from.y) * 0.14
				p.y -= wave * (to.x - from.x) * 0.14
				p.z += wave * 0.5
			}
			pos := p.project(plot)
			at, ok := b.IndexOf(pos.X, pos.Y)
			if !ok || occupied[pos] || len(path) > 0 && path[len(path)-1] == at {
				continue
			}
			path = append(path, at)
			far := p.z < 1.0/3
			back = append(back, far)
			if !subdued && (tracing || !moving || i%7 == 0) {
				stroke := ink
				if far {
					stroke = ink.WithModifier(tui.ModifierDim)
				}
				b.SetString(pos.X, pos.Y, "·", stroke)
			}
		}
		// Two distinct points can line up with the camera. Keep a
		// selectable delivery beside the receiver even at that angle.
		if len(path) == 0 {
			dst := node[edge.to]
			for d := 1; d < int(plot.Width) && len(path) == 0; d++ {
				for _, x := range []int{int(dst.X) - d, int(dst.X) + d} {
					pos := tui.Position{X: uint16(x), Y: dst.Y}
					if plot.Contains(pos) && !occupied[pos] {
						at, _ := b.IndexOf(pos.X, pos.Y)
						path = append(path, at)
						back = append(back, to.z < 1.0/3)
						break
					}
				}
			}
			if len(path) == 0 {
				continue
			}
		}
		a.addFlowRoute(path, edge, live, subdued)
		route := &a.pulse.routes[len(a.pulse.routes)-1]
		route.back = back
		route.ports[0], _ = b.IndexOf(node[edge.from].X, node[edge.from].Y)
		route.ports[1], _ = b.IndexOf(node[edge.to].X, node[edge.to].Y)
		if !subdued {
			head := &b.Content[path[len(path)-1]]
			head.Symbol = "›"
			if node[edge.to].X < node[edge.from].X {
				head.Symbol = "‹"
			}
			head.SetStyle(route.depthInk(len(path)-1, ink))
		}
	}
}

// Depth is sampled once with the geometry. Both volume and actual
// deliveries cross the same transparent surface on replay.
func (r *pulseRoute) depthInk(i int, style tui.Style) tui.Style {
	if r.back != nil && r.back[i] {
		return style.WithModifier(tui.ModifierDim)
	}
	return style
}

func (r *pulseRoute) lightPort(b *tui.Buffer, end int, bright tui.Style) {
	c := &b.Content[r.ports[end]]
	if c.Modifier.Contains(tui.ModifierDim) {
		bright = bright.WithModifier(tui.ModifierDim)
	}
	c.Symbol = "◉"
	c.SetStyle(bright)
}

func (r *pulseRoute) paintComets(b *tui.Buffer, now uint64, bright tui.Style) {
	period := uint64(4200 - 300*r.level)
	n := len(r.path)
	elapsed := (now + r.offset) % period
	phase := int(elapsed) * (n + 7) / int(period)
	if elapsed < 160 {
		r.lightPort(b, 0, bright)
	} else if phase >= n && phase < n+3 {
		r.lightPort(b, 1, bright)
	}
	for d, glyph := range [...]string{"✦", "•", "•", "∙", "·", "·", "·"} {
		i := phase - d
		if i < 0 || i >= n {
			continue
		}
		c := &b.Content[r.path[i]]
		c.Symbol = glyph
		c.Modifier &^= tui.ModifierDim
		style := r.color(i)
		if d == 0 {
			style = bright
		} else if d >= 5 {
			style = style.WithModifier(tui.ModifierDim)
		}
		c.SetStyle(r.depthInk(i, style))
	}
}

// Keep bucket history in a thin time strip above the globe. Each group
// represents whole buckets, oldest on the left, newest on the right.
type flowMeter struct {
	sample, flash uint64
	light         bool
	points        []meterPoint
}

type meterPoint struct {
	at  int
	age uint8
}

func (a *boardApp) paintTrafficMeter(b *tui.Buffer, area tui.Rect, live bool) {
	f := &a.flow
	if len(f.buckets) == 0 || f.failed || f.span != uint64(a.liveWindow()) || area.Width < 16 {
		return
	}
	n := min(len(f.buckets), int(area.Width)/8)
	bins := make([]uint64, n)
	var peak uint64
	for i, v := range f.buckets {
		j := i * n / len(f.buckets)
		bins[j] += v
		peak = max(peak, bins[j])
	}
	if peak == 0 {
		return
	}
	m := &a.pulse.meter
	if a.motionEnabled() && satSub64(a.nowMS, f.sampled) < 5000 && len(f.routes.history) > 0 {
		m.sample = f.sampled
		m.light = a.look.Theme.Base == clistyle.ThemeLight
		if live && len(f.flights) > 0 {
			m.flash = f.sampled
		}
	}
	for i, v := range bins {
		if v == 0 {
			continue
		}
		ink := a.role(clistyle.RoleDim)
		level := math.Log1p(float64(v)) / math.Log1p(float64(peak))
		symbol := [...]string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}[min(4, int(level*4))]
		for x := i * int(area.Width) / n; x < (i+1)*int(area.Width)/n; x++ {
			at, _ := b.IndexOf(area.X+uint16(x), area.Y)
			b.Content[at].SetSymbol(symbol)
			b.Content[at].SetStyle(ink.WithModifier(tui.ModifierDim))
			if m.sample != 0 {
				m.points = append(m.points, meterPoint{at, uint8((n - 1 - i) * 255 / max(1, n-1))})
			}
		}
	}
}
func (m *flowMeter) paint(b *tui.Buffer, now uint64) {
	if m.flash == 0 || satSub64(now, m.sample) >= 5000 {
		return
	}
	front := int(min(uint64(700), satSub64(now, m.flash))) * 300 / 700
	for _, p := range m.points {
		if delta := front - int(p.age); delta >= 0 && delta < 40 {
			c := &b.Content[p.at]
			c.Modifier &^= tui.ModifierDim
			c.Fg = highlightInk(c.Fg, 1-float64(delta)/40, m.light)
		}
	}
}

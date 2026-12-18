package ops

import (
	"hash/fnv"
	"math/bits"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A path is shared by hit testing, the volume current and real deliveries.
// Only the frame that measured the geometry prepares its color stops.
type pulseRoute struct {
	key                    flowRoute
	back                   []bool
	ports                  [2]int
	path                   []int
	sample, flight, offset uint64
	level                  int
	ink                    [3]tui.Style
}

// Keep a route's color and phase stable as names move up the rankings.
// The text behind the globe and the route use the same direction key.
func (key flowRoute) phaseSeed() uint64 {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(key.from))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(key.to))
	return uint64(hash.Sum32())
}

func (a *boardApp) addFlowRoute(path []int, edge flowEdge, live, subdued bool) {
	r := pulseRoute{key: edge.flowRoute, path: path}
	if !a.flow.failed && !subdued && satSub64(a.nowMS, a.flow.sampled) < 5000 {
		// The route's motion ends five seconds after the sample.
		a.clock.changesAt(a.flow.sampled + 5000)
		r.sample, r.flight = a.flow.sampled, a.flow.flights[edge.flowRoute]
		r.level = min(8, bits.Len64(edge.count)-1)
		r.offset = edge.phaseSeed()
		palette := [...]clistyle.Role{clistyle.RoleLink, clistyle.RoleReview, clistyle.RoleWorking, clistyle.RoleAccent, clistyle.RoleWaiting}
		r.ink = [3]tui.Style{a.harnessStyle(edge.from), a.role(palette[r.offset%uint64(len(palette))]), a.harnessStyle(edge.to)}
		if live {
			for i, ink := range r.ink {
				r.ink[i] = a.ageInk(ink, edge.latest)
			}
		}
	}
	a.pulse.routes = append(a.pulse.routes, r)
}

// The middle color separates paths between agents with the same hue.
func (r *pulseRoute) color(i int) tui.Style {
	width := max(1, len(r.path)-1)
	half := min(1, 2*i/width)
	start, end := r.ink[half], r.ink[half+1]
	x := 2*i - half*width
	if start.Fg.Kind != tui.ColorRGB || end.Fg.Kind != tui.ColorRGB {
		if 2*x < width {
			return start
		}
		return end
	}
	mix := func(left, right uint8) uint8 { return uint8((int(left)*(width-x) + int(right)*x) / width) }
	return start.WithFg(tui.RGBColor(mix(start.Fg.R, end.Fg.R), mix(start.Fg.G, end.Fg.G), mix(start.Fg.B, end.Fg.B)))
}

// Expand a braille stroke toward the center of its own cell. No halo can
// cross the chart boundary or obscure a neighboring name or number.
func flowRibbon(symbol string) string {
	ch, _ := utf8.DecodeRuneInString(symbol)
	if ch < 0x2800 || ch >= 0x2900 {
		return symbol
	}
	dots := ch - 0x2800
	return flowBraille[dots|(dots&0x1b)<<1|(dots&0x24)>>1|(dots&0x40)>>4|(dots&0x80)>>2]
}

func (a *boardApp) paintFlowMotion(out *tui.Buffer, bright tui.Style) {
	light := a.look.Theme.Base == clistyle.ThemeLight
	a.pulse.meter.paint(out, a.nowMS)
	for _, r := range a.pulse.echoes {
		r.sweep(out, a.nowMS, a.flow.lamp)
	}
	for i := range a.pulse.routes {
		r := &a.pulse.routes[i]
		if r.sample == 0 || satSub64(a.nowMS, r.sample) >= 5000 {
			continue
		}
		if r.back != nil {
			r.paintComets(out, a.nowMS, bright)
			continue
		}
		n := len(r.path)
		period := uint64(5200 - 450*r.level)
		count := min(1+r.level/2, max(1, n/14))
		phase := int((a.nowMS+r.offset)%period) * n / int(period)
		trail := min(n/count-1, 7+2*r.level)
		for j, at := range r.path {
			c := &out.Content[at]
			ink := r.color(j)
			// A crest brightens and thickens toward the head. Wrap the
			// timing, never the tail, from receiver back to sender.
			distance := ((phase + n - j) * count % n) / count
			if j+distance >= n {
				distance = trail + 1
			}
			if distance <= trail {
				strength := float64(trail+1-distance) / float64(trail+1)
				if ink.HasFg {
					ink.Fg = highlightInk(ink.Fg, strength, light)
				}
				if distance <= trail/2 {
					ink = ink.WithoutModifier(tui.ModifierDim).WithModifier(tui.ModifierBold)
					c.Symbol = flowRibbon(c.Symbol)
				}
				if distance == 0 {
					c.Symbol = "›"
				}
			}
			c.SetStyle(ink)
		}
	}
	// A new delivery always rides above the volume currents at crossings.
	for _, r := range a.pulse.routes {
		age := satSub64(a.nowMS, r.flight)
		if r.flight == 0 || age >= 600 {
			continue
		}
		head := min(len(r.path)-1, int(age)*len(r.path)/567)
		if age < 100 || age >= 500 {
			end := 0
			if age >= 500 {
				end = 1
			}
			if r.back != nil {
				r.lightPort(out, end, bright)
			} else {
				at := [2]int{r.path[0] - 1, r.path[len(r.path)-1] + 1}
				out.Content[at[end]].SetStyle(bright)
			}
		}
		for j := max(0, head-8); j < head; j++ {
			c := &out.Content[r.path[j]]
			if r.back != nil {
				c.Symbol = "•"
			} else {
				c.Symbol = flowRibbon(c.Symbol)
			}
			ink := r.color(j)
			if ink.HasFg {
				ink.Fg = highlightInk(ink.Fg, 1-float64(head-j)/10, light)
			}
			c.SetStyle(r.depthInk(j, ink.WithModifier(tui.ModifierBold)))
		}
		c := &out.Content[r.path[head]]
		c.Symbol = "●"
		c.SetStyle(r.depthInk(head, bright))
	}
}

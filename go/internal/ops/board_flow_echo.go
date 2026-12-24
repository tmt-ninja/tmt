package ops

import (
	"math"
	"math/bits"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// board.flow is content-free. A caption may only use a listing preview
// that matches this directed pair, kind and UTC bucket. Never fetch a body.
type flowSignal struct {
	at, step, n uint64
	reply       bool
}

type flowEcho struct {
	signal      flowSignal
	text        string
	at, expires uint64
}
type flowEchoFeed struct {
	samples map[flowRoute]flowEcho
	reading bool
	next    time.Time
}

func (s flowSignal) query(route flowRoute) *Object {
	if s.reply {
		return Obj("view", "results", "originatorId", route.to, "recipientId", route.from, "limit", Num(4))
	}
	return Obj("recipientId", route.to, "limit", Num(8))
}

func echoFragment(value any) string {
	raw, ok := Str(value)
	if !ok || len(raw) > 4096 {
		return ""
	}
	lower := strings.ToLower(raw)
	for _, word := range []string{"--receipt", "<tmt-", "v2_", "password", "passwd", "secret", "token=", "bearer ", "api_key", "api-key", "authorization:", "-----begin", "://", "sk-", "ghp_", "github_pat_"} {
		if strings.Contains(lower, word) {
			return ""
		}
	}
	text := strings.Join(strings.Fields(singleLine(raw)), " ")
	if len(text) == 0 || strings.HasPrefix(text, "!") || strings.HasPrefix(text, "\x60\x60\x60") {
		return ""
	}
	return strings.Clone(strings.TrimSpace(fit(text, 64)))
}

func (s flowSignal) match(doc any, route flowRoute, start, end uint64) flowEcho {
	out := flowEcho{signal: s}
	items, err := requestsPage(doc)
	if err != nil {
		return out
	}
	for _, row := range items {
		if row == nil {
			continue
		}
		from, _ := Str(Path(row, "sender", "identityId"))
		to, _ := Str(row.Get("recipientId"))
		at, _ := U64(row.Get("preparedAtMs"))
		var expires uint64
		preview := row.Get("preview")
		if s.reply {
			if !Equal(Path(row, "final", "status"), "retained") {
				continue
			}
			from, to = to, from
			at, _ = U64(Path(row, "final", "submittedAtMs"))
			expires, _ = U64(Path(row, "final", "expiresAtMs"))
			if expires <= end {
				continue
			}
			preview = row.Get("responsePreview")
		}
		if from != route.from || to != route.to || at < start || at > end || at < s.at || at-s.at >= s.step || at <= out.at {
			continue
		}
		out.at, out.expires, out.text = at, expires, echoFragment(preview)
	}
	return out
}

func (a *boardApp) toggleFlowText() {
	a.hideFlowText = !a.hideFlowText
	a.flow.echo = nil
}

func (a *boardApp) flowCanEcho() bool {
	f := &a.flow
	return f.open && f.view == flowGlobe && !a.hideFlowText && !f.failed && f.traffic != nil && f.span == uint64(a.liveWindow()) && a.snapshot() != nil
}

// Budget one small read per tick on the existing serial lane. Skip idle
// routes, reject late results and discard all text on hide/exit/range change.
func (a *boardApp) flowEchoJob(now time.Time) (LaneJob, bool) {
	f := &a.flow
	if !a.flowCanEcho() {
		f.echo = nil
		return LaneJob{}, false
	}
	if f.echo == nil {
		f.echo = &flowEchoFeed{samples: map[flowRoute]flowEcho{}}
	}
	feed := f.echo
	if feed.reading || now.Before(feed.next) || a.modalOpen() {
		return LaneJob{}, false
	}
	data := f.traffic
	roster := a.snapshot().Roster.Members
	for key, sample := range feed.samples {
		if data.signals[key] != sample.signal || roster[key.from] == nil || roster[key.to] == nil {
			delete(feed.samples, key)
		}
	}
	for _, key := range f.onScreen {
		signal, ok := data.signals[key]
		if !ok || roster[key.from] == nil || roster[key.to] == nil || feed.samples[key].signal == signal {
			continue
		}
		feed.reading = true
		feed.next = now.Add(time.Second)
		start, end := satSub64(data.observedAtMS, f.span), data.observedAtMS
		return LaneJob{work: func(c *Core) func(*boardApp) {
			doc, err := c.BoardAPI().APIWithin("requests.list", signal.query(key), 500*time.Millisecond)
			sample := flowEcho{signal: signal}
			if err == nil {
				sample = signal.match(doc, key, start, end)
			}
			return func(a *boardApp) {
				if a.flow.echo != feed {
					return
				}
				feed.reading = false
				if !a.flowCanEcho() || a.flow.traffic.signals[key] != signal {
					return
				}
				if len(feed.samples) >= 24 {
					for route := range feed.samples {
						if !slices.Contains(a.flow.onScreen, route) {
							delete(feed.samples, route)
							break
						}
					}
				}
				feed.samples[key] = sample
			}
		}}, true
	}
	return LaneJob{}, false
}

// Shape the preview once, then clip it against the globe and the labels.
// Each pass can expose another part of a long conversation.
type flowCaption struct {
	at, width, offset int
	cells             []tui.BufferCell
	sample, speed     uint64
	reverse           bool
	phase, flight     uint64
	stride            int
	depth             int
	paper             tui.Color
	tip               tui.Style
}

func (r flowCaption) paint(b *tui.Buffer, now uint64) {
	n := len(r.cells)
	start := r.offset
	if r.speed != 0 {
		if satSub64(now, r.sample) >= 5000 {
			return
		}
		step := int(((now+r.phase)/r.speed)%uint64(n)) * max(1, r.stride) % n
		if r.reverse {
			step = n - step
		}
		start += step
	}
	dst := b.Content[r.at : r.at+r.width]
	for i := range dst {
		j := (start + i) % n
		bg := dst[i].Bg
		dst[i] = r.cells[j]
		// Clip whole graphemes at the viewport, label and sphere edges.
		if (i == 0 && dst[i].Symbol == "") || (i == len(dst)-1 && r.cells[(j+1)%n].Symbol == "") {
			dst[i].Reset()
		}
		dst[i].Bg = bg
	}
}

// The pointer catches one phrase. Nearby captions reflect shorter, displaced
// fragments with gaps between them. Anchor each glint to the caption's own
// phase so it follows the pointer without flickering as the text advances.
type echoLight struct{ x, left, right, peak int }

func (r flowCaption) lightAt(b *tui.Buffer, lamp tui.Rect) echoLight {
	if lamp.IsEmpty() || b.Area.Width == 0 {
		return echoLight{}
	}
	w := int(b.Area.Width)
	x := int(lamp.X) - int(b.Area.X) - r.at%w
	y := int(lamp.Y) - int(b.Area.Y) - r.at/w
	reach := min(18, max(6, r.width/3))
	if x < -reach || x >= r.width+reach {
		return echoLight{}
	}
	seed := int(r.phase%7) + r.offset%5
	side := 1
	if y < 0 {
		side = -1
	}
	left, right, peak := reach*3/2, reach, 100
	switch max(y, -y) {
	case 0:
	case 1:
		x += side * (reach/3 + seed%4)
		left, right, peak = reach, reach/2, 53+6*r.depth
	case 2:
		x -= side * (reach*2/3 + seed%5)
		left, right, peak = reach/2, reach/3, 32+5*r.depth
	case 4, 5:
		if (seed+y)%2 == 0 {
			return echoLight{}
		}
		x += side * (reach + seed%6)
		left, right, peak = reach/3, reach/2, 17+4*r.depth
	default:
		return echoLight{}
	}
	if r.reverse {
		left, right = right, left
	}
	// Half cells keep both columns of a wide grapheme at the same intensity.
	return echoLight{2 * x, 2 * left, 2 * right, peak}
}

func (l echoLight) intensity(i int, wide bool) int {
	dx, span := 2*i-l.x, l.right
	if wide {
		dx++
	}
	if dx < 0 {
		dx, span = -dx, l.left
	}
	if dx >= span {
		return 0
	}
	// A bright tip and a long, soft taper along the direction of travel.
	remaining := span - dx
	return (l.peak*remaining*remaining + span*span - 1) / (span * span)
}

// Preserve the preview's hue in the halo, then approach the theme's
// reading ink at the centre. Light themes gain contrast by darkening.
func (r flowCaption) illuminate(c *tui.BufferCell, amount int) {
	if c.Fg.Kind == tui.ColorRGB {
		reflect := amount * (46 + 14*r.depth) / 100
		if r.paper.G > 128 {
			scale := 100 - reflect
			c.Fg = tui.RGBColor(uint8(int(c.Fg.R)*scale/100), uint8(int(c.Fg.G)*scale/100), uint8(int(c.Fg.B)*scale/100))
		} else {
			c.Fg = highlightInk(c.Fg, float64(reflect)/100, false)
		}
	} else if amount < 30 {
		c.Modifier |= tui.ModifierDim
	}
	if amount >= 38 {
		c.Modifier &^= tui.ModifierDim
	}
	if amount >= 81 {
		c.Modifier |= tui.ModifierBold
	}
}

// Light travels faster than the message. Each sweep crosses the visible
// opening exactly once and runs off the edge before the next one begins.
// The tail is fixed to the opening, so a clipped preview cannot flash
// back onto the other side.
func (r flowCaption) sweep(b *tui.Buffer, now uint64, lamp tui.Rect) {
	moving := r.speed != 0
	if moving && satSub64(now, r.sample) >= 5000 {
		return
	}
	r.paint(b, now)
	light := r.lightAt(b, lamp)
	if !moving && light.peak == 0 {
		return
	}
	trail := min(14+3*r.depth, max(6, r.width*3/4))
	head := -1
	fresh := r.flight != 0 && satSub64(now, r.flight) < 600
	if moving {
		// Change the excerpt only between passes, even under the light.
		age := (now + r.phase) % r.speed
		head = int(age*uint64((r.width+trail+5)*8)/r.speed) - 16
		if fresh {
			head = int(satSub64(now, r.flight)) * r.width * 8 / 600
		}
	}
	dst := b.Content[r.at : r.at+r.width]
	for i := range dst {
		c := &dst[i]
		if c.Symbol == "" {
			if i > 0 {
				c.Fg, c.Modifier = dst[i-1].Fg, dst[i-1].Modifier
			}
			continue
		}
		x := i
		if r.reverse {
			x = r.width - 1 - i
		}
		d := head - x*8
		if d < 0 {
			d = trail * 8
		}
		// Quantized falloff avoids dirtying the whole field every frame.
		power := max(0, 16-2*d/trail)
		glow := light.intensity(i, i+1 < len(dst) && dst[i+1].Symbol == "")
		if !moving {
			if glow > 0 && c.Symbol != " " {
				r.illuminate(c, glow)
			}
			continue
		}
		if (power == 0 && glow == 0) || c.Symbol == " " {
			bg := c.Bg
			c.Reset()
			c.Bg = bg
			if i+1 < len(dst) && dst[i+1].Symbol == "" {
				bg = dst[i+1].Bg
				dst[i+1].Reset()
				dst[i+1].Bg = bg
			}
			continue
		}
		if c.Fg.Kind == tui.ColorRGB && r.paper.Kind == tui.ColorRGB {
			base := 3 + r.depth*2
			level := max(glow, base+(100-base)*power/16)
			mix := func(p, v uint8) uint8 { return uint8((int(p)*(100-level) + int(v)*level) / 100) }
			c.Fg = tui.RGBColor(mix(r.paper.R, c.Fg.R), mix(r.paper.G, c.Fg.G), mix(r.paper.B, c.Fg.B))
			if power >= 8 {
				strength := float64(power-7) * float64(2+r.depth) / 59
				if fresh {
					strength = float64(power-7) / 10
				}
				if r.paper.G > 128 {
					scale := 1 - .65*strength
					c.Fg = tui.RGBColor(uint8(float64(c.Fg.R)*scale), uint8(float64(c.Fg.G)*scale), uint8(float64(c.Fg.B)*scale))
				} else {
					c.Fg = highlightInk(c.Fg, strength, false)
				}
			}
		} else if power < 4 {
			c.Modifier &^= tui.ModifierBold
			c.Modifier |= tui.ModifierDim
		}
		if glow > 0 {
			r.illuminate(c, glow)
		}
		if power >= 15 {
			c.Modifier &^= tui.ModifierDim
			c.Modifier |= tui.ModifierBold
		}
	}
	// Keep the leading point visible across spaces. Place it just ahead
	// of the revealed glyph, clearing both halves when it covers a wide one.
	if head < 0 || head >= r.width*8 {
		return
	}
	at := head / 8
	if r.reverse {
		at = r.width - 1 - at
	}
	if dst[at].Symbol == "" && at > 0 {
		at--
	}
	if at+1 < len(dst) && dst[at+1].Symbol == "" {
		bg := dst[at+1].Bg
		dst[at+1].Reset()
		dst[at+1].Bg = bg
	}
	c := &dst[at]
	bg := c.Bg
	c.Reset()
	c.Bg = bg
	c.SetStyle(r.tip)
	c.Symbol = [...]string{"·", "∙", "•", "•"}[r.depth]
	if fresh {
		c.Symbol = "✦"
	}
}

func (a *boardApp) echoText(e flowEdge) string {
	f := &a.flow
	if f.echo == nil || !a.flowCanEcho() {
		return ""
	}
	p := f.echo.samples[e.flowRoute]
	if a.snapshot().Roster.Members[e.from] == nil || a.snapshot().Roster.Members[e.to] == nil || p.text == "" || p.signal != f.traffic.signals[e.flowRoute] || p.at < satSub64(max(a.nowMS, f.traffic.observedAtMS), f.span) || (p.expires != 0 && a.nowMS >= p.expires) {
		return ""
	}
	a.clock.changesAt(p.at + f.span + 1)
	if p.expires != 0 {
		a.clock.changesAt(p.expires)
	}
	return p.text
}

func (l Look) echoPaper() tui.Color {
	if paper, ok := l.canvas(); ok {
		return paper
	}
	if l.Theme.Base == clistyle.ThemeLight {
		return tui.RGBColor(255, 255, 255)
	}
	return tui.RGBColor(0, 0, 0)
}

// Four planes move at different speeds. Blend against the actual canvas
// rather than the brighter control track. Keep terminals with no RGB
// support on their own palette, using weight for the depth cue.
func (l Look) echoInk(role clistyle.Role, strength int) tui.Style {
	ink := l.role(role)
	if l.Depth == clistyle.TrueColor && ink.Fg.Kind == tui.ColorRGB {
		paper := l.echoPaper()
		mix := func(bg, fg uint8) uint8 { return uint8((int(bg)*(100-strength) + int(fg)*strength) / 100) }
		return tui.NewStyle().WithFg(tui.RGBColor(mix(paper.R, ink.Fg.R), mix(paper.G, ink.Fg.G), mix(paper.B, ink.Fg.B)))
	}
	if strength < 25 {
		return tui.NewStyle().WithModifier(tui.ModifierDim)
	}
	if strength < 52 {
		return ink.WithModifier(tui.ModifierDim)
	}
	if strength >= 78 {
		return ink.WithModifier(tui.ModifierBold)
	}
	return ink
}

// Shape light and shade into the run. The highlights travel with the
// glyphs rather than flickering at fixed screen coordinates. A wide
// glyph and its continuation cells always share the same ink.
func (l Look) echoLine(pair, text string, reply bool, depth, boost, gap int, subdued bool) []tui.BufferCell {
	names, body := clistyle.RoleAccent, clistyle.RoleWorking
	if reply {
		names, body = clistyle.RoleReview, clistyle.RoleLink
	}
	if depth < 2 {
		// The distant planes stay cooler, even with a single active pair.
		names, body = clistyle.RoleLink, clistyle.RoleReview
		if reply {
			names, body = clistyle.RoleWorking, clistyle.RoleAccent
		}
	}
	strength := [...]int{12, 26, 48, 72}[depth] + boost
	ink := func(role clistyle.Role, level int) tui.Style {
		if subdued {
			level = level / 3
		}
		return l.echoInk(role, level)
	}
	width := clistyle.DisplayWidth(text)
	pos := clistyle.DisplayWidth(pair)
	line := tui.EmptyBuffer(tui.NewRect(0, 0, uint16(pos+width+gap), 1))
	line.SetString(0, 0, pair, tui.NewStyle())
	line.SetString(uint16(pos), 0, text, tui.NewStyle())
	// Stagger the two crests so adjacent words do not repeat the same
	// pattern. The arrow is the warm point between two cooler names.
	light := [...]int{100, 79, 54, 40, 52, 68, 87, 71, 46, 35, 51, 86, 100, 82, 59, 49, 73}
	shade := func(run []tui.BufferCell, role clistyle.Role, peak int, fade bool) {
		var style tui.Style
		phase := 0
		for i := range run {
			c := &run[i]
			if c.Symbol != "" {
				level := peak
				if fade {
					level -= peak * i / (2 * len(run))
				}
				level = level * light[phase%len(light)] / 100
				style = ink(role, level)
				if !fade && c.Symbol == "→" {
					style = ink(clistyle.RoleWaiting, peak)
				}
				phase++
			}
			c.SetStyle(style)
		}
	}
	shade(line.Content[:pos], names, strength+[...]int{5, 10, 14, 15}[depth], false)
	shade(line.Content[pos:pos+width], body, min(93, strength*5/4), true)
	return line.Content
}

func (a *boardApp) paintFlowEchoes(b *tui.Buffer, r, plot tui.Rect, g *globeLayout, side uint16, u liveUsage, tracing bool) {
	f := &a.flow
	if f.failed || f.span != uint64(a.liveWindow()) || f.traffic == nil || len(f.traffic.signals) == 0 || plot.Height == 0 {
		return
	}
	type thread struct {
		edge       flowEdge
		pair, text string
	}
	var threads []thread
	for _, e := range g.edges {
		sig := f.traffic.signals[e.flowRoute]
		if sig.n == 0 {
			continue
		}
		if len(f.onScreen) >= 24 {
			break
		}
		f.onScreen = append(f.onScreen, e.flowRoute)
		body := a.echoText(e)
		if body == "" {
			body = time.UnixMilli(int64(sig.at)).In(a.zone()).Format("15:04:05 MST") + "  ×" + liveCompact(sig.n)
		}
		threads = append(threads, thread{e, strings.TrimSpace(fit(a.flowName(e.from), 24)) + " → " + strings.TrimSpace(fit(a.flowName(e.to), 24)), body})
	}
	if len(threads) == 0 {
		return
	}
	f.sky = r
	// The rate drives drift, the sender's consumption drives contrast.
	// Sparse traffic leaves more space between lines.
	h := int(r.Height)
	lanes := min(h, 5+4*len(threads))
	for i := 0; i < lanes; i++ {
		y := r.Y + uint16((2*i+1)*h/(2*lanes))
		left, right := int(r.X), int(r.Right())
		for si, names := range g.names {
			for j := range names {
				row := r.Y + uint16((2*j+1)*h/(2*len(names)))
				if y == row || y == row+1 {
					if si == 0 {
						left += int(side) + 1
					} else {
						right -= int(side) + 2
					}
					break
				}
			}
		}
		t := threads[i%len(threads)]
		e := t.edge
		depth := (i*7 + i/4) % 4
		rate := min(10, bits.Len64(e.count/max(1, f.span/60000)))
		boost := 0
		if u.peak > 0 {
			boost = int(8 * min(1.0, float64(u.rows[e.from].tokens)/float64(u.peak)))
		}
		subdued := tracing && f.heat.selected() != e.flowRoute
		line := a.look.echoLine(t.pair+"  ", t.text, f.traffic.signals[e.flowRoute].reply, depth, boost, 3, subdued)
		tipRole := clistyle.RoleAccent
		if f.traffic.signals[e.flowRoute].reply {
			tipRole = clistyle.RoleReview
		}
		tip := a.look.echoInk(tipRole, [...]int{37, 57, 77, 98}[depth])
		seed := e.phaseSeed()
		period := uint64((6400 - depth*860) * 10 / (10 + rate))
		draw := func(x, end int) {
			if end-x < 4 {
				return
			}
			at, _ := b.IndexOf(uint16(x), y)
			c := flowCaption{at: at, width: end - x, offset: i*37 + i*i + x - int(r.X), cells: line, sample: f.sampled, reverse: depth == 0 || depth == 2}
			c.depth, c.paper, c.tip = depth, a.look.echoPaper(), tip
			if a.motionEnabled() && satSub64(a.nowMS, f.sampled) < 5000 && !subdued {
				c.speed, c.phase, c.stride = period, seed+uint64(i*1193+x*37), max(1, c.width/2)
				if i < len(threads) && !f.history {
					c.flight = f.flights[e.flowRoute]
				}
				if c.flight != 0 && satSub64(a.nowMS, c.flight) < 600 {
					c.tip = a.role(clistyle.RoleText)
				}
				a.pulse.echoes = append(a.pulse.echoes, c)
			}
			lamp := f.lamp
			if subdued {
				lamp = tui.Rect{}
			}
			c.sweep(b, a.nowMS, lamp)
		}
		dy := 2*(float64(y)-float64(plot.Y)+.5)/float64(plot.Height) - 1
		if math.Abs(dy) > 1 {
			draw(left, right)
			continue
		}
		cx := int(plot.X) + int(plot.Width)/2
		radius := int(math.Ceil(math.Sqrt(1-dy*dy)*float64(plot.Width)/2)) + 3
		draw(left, min(right, cx-radius))
		draw(max(left, cx+radius), right)
	}
}

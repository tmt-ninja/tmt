package ops

import (
	"math"
	"math/bits"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Each content frame supplies its own geometry. Replay always starts from
// untouched cells, so overlays, resize and expired trails leave no residue.
type boardPulse struct {
	activity activityPulse
	queues   []tui.Rect
	spinner  workingPulse
	numbers  [3]pulseNumber
	rail     pulseRail
	base     *tui.Buffer
	outputs  [2]*tui.Buffer
	bars     []pulseBar
	routes   []pulseRoute
	meter    flowMeter
	echoes   []flowCaption
}

// Keep the exact target in the base frame. Sample from the number currently
// on screen when another reading arrives in the middle of a count.
type pulseNumber struct {
	area    tui.Rect
	title   string
	target  *uint64
	compact bool
	style   tui.Style
	tween   counterAnimation
}

func (n pulseNumber) running(now uint64) bool {
	return n.tween.duration > 0 && satSub64(now, n.tween.start) < n.tween.duration
}

func (n pulseNumber) value(now uint64) uint64 {
	if n.running(now) {
		return uint64(math.Round(n.tween.value(now)))
	}
	return *n.target
}

func (n *pulseNumber) sample(area tui.Rect, title string, target *uint64, compact bool, style tui.Style, now uint64, motion bool) {
	old := *n
	*n = pulseNumber{area: area, title: title, target: target, compact: compact, style: style}
	if !motion || old.target == nil || target == nil || old.area != area || old.title != title {
		return
	}
	if *old.target == *target {
		n.tween = old.tween
		return
	}
	start := old.value(now)
	delta := max(start, *target) - min(start, *target)
	if delta > 0 {
		duration := uint64(180 + 18*min(20, bits.Len64(delta)-1))
		n.tween = counterAnimation{from: float64(start), to: float64(*target), start: now, duration: duration}
	}
}

func (n pulseNumber) paint(b *tui.Buffer, value *uint64) {
	label := "-"
	if value != nil {
		label = strconv.FormatUint(*value, 10)
		if n.compact {
			label = liveCompact(*value)
		}
	}
	paintLiveNumber(b, n.area, label, n.style)
}

type pulseBar struct {
	area tui.Rect
	at   uint64
}

// One pass per measured token gain. Preserve the original speed curve
// and skip junctions and labels along the separator.
type pulseRail struct {
	start, duration uint64
	area            tui.Rect
}

func newPulseRail(now, gained uint64) pulseRail {
	return pulseRail{start: now, duration: uint64(1200 - 70*min(12, bits.Len64(gained)-1))}
}

func (r pulseRail) running(now uint64) bool {
	return !r.area.IsEmpty() && satSub64(now, r.start) < r.duration
}

func (r pulseRail) paint(b *tui.Buffer, now uint64, head, tail tui.Style) {
	if !r.running(now) {
		return
	}
	x := r.area.X + uint16(uint64(r.area.Width)*satSub64(now, r.start)/r.duration)
	for i := max(r.area.X, satSub16(x, 7)); i <= x; i++ {
		c := b.At(i, r.area.Y)
		if c.Symbol != "─" && c.Symbol != " " {
			continue
		}
		c.Modifier &^= tui.ModifierDim
		if i == x {
			c.Symbol = "▸"
			c.SetStyle(head)
		} else {
			c.Symbol = "━"
			c.SetStyle(tail)
		}
	}
}

const (
	sweepMS   = 6000
	burnCueMS = 30_000
)

func (a *boardApp) addSweep(b *tui.Buffer, area tui.Rect, at uint64) {
	if at == 0 || satSub64(a.nowMS, at) >= sweepMS {
		return
	}
	area = area.Intersect(b.Area)
	if area.IsEmpty() {
		return
	}
	// Short bars should get the same travel time as long ones. Skip the
	// empty track, without changing the horizontal scale of sparse trends.
	for area.Width > 0 && !filledBar(b.At(area.Right()-1, area.Y).Symbol) {
		area.Width--
	}
	for area.Width > 0 && !filledBar(b.At(area.X, area.Y).Symbol) {
		area.X++
		area.Width--
	}
	if !area.IsEmpty() {
		a.pulse.bars = append(a.pulse.bars, pulseBar{area: area, at: at})
	}
}

// A session can be working long before its provider reports a completed
// turn. Keep the highlight alive only as long as observations stay fresh.
func (a *boardApp) activityAt(ids ...string) uint64 {
	var at uint64
	for _, id := range ids {
		at = max(at, a.burnTime(id), a.flow.recent[id])
		m := a.snapshot().Roster.Members[id]
		if m == nil || a.activityStale() || a.err != nil {
			continue
		}
		if last := valueOrZero(m.Activity.LastMS); last <= a.nowMS {
			at = max(at, last)
		}
		if m.Activity.Phase == PhaseWorking && a.history.meter != nil {
			at = max(at, valueOrZero(a.history.meter.rate.lastSuccess))
		}
	}
	return at
}

func (a *boardApp) memberBar(b *tui.Buffer, area tui.Rect, id string, selected bool) {
	if !a.liveBoard() {
		return
	}
	at := a.activityAt(id)
	a.addSweep(b, area, at)
	if selected {
		return
	}
	ink := a.harnessStyle(id)
	if !ink.HasFg && a.look.Depth == clistyle.NoColor {
		return
	}
	// A recent sample leaves a soft glow on the newest measured bars.
	// Use normal board ticks only. Once it settles, keep the time gradient.
	age := satSub64(a.nowMS, at)
	gradient, glow := 1.0, 0.0
	if at != 0 && age < burnCueMS && a.motionEnabled() {
		// Leave the sweep's ink alone, then ease into the resting colors.
		const settleMS = sweepMS + 2000
		gradient = min(1, float64(satSub64(age, sweepMS))/2000)
		elapsed := float64(satSub64(age, settleMS))
		glow = gradient * (0.31 + 0.13*math.Cos(elapsed*2*math.Pi/8000)) * (1 - elapsed/(burnCueMS-settleMS))
	}
	light := a.look.Theme.Base == clistyle.ThemeLight
	for x := area.X; x < area.Right(); x++ {
		c := b.At(x, area.Y)
		if !filledBar(c.Symbol) {
			continue
		}
		c.Fg = ink.Fg
		c.Modifier &^= tui.ModifierDim
		recent := float64(x-area.X+1) / float64(area.Width)
		if c.Fg.Kind == tui.ColorRGB {
			base := 0.0
			if light {
				base = 255
			}
			shade := func(v uint8) uint8 {
				return uint8(math.Round(float64(v) + (base-float64(v))*0.34*(1-recent)*gradient))
			}
			c.Fg = tui.RGBColor(shade(c.Fg.R), shade(c.Fg.G), shade(c.Fg.B))
			c.Fg = highlightInk(c.Fg, glow*recent*recent, light)
		} else if gradient == 1 && recent <= 0.33 {
			c.Modifier |= tui.ModifierDim
		}
	}
}

func (a *boardApp) burnTime(id string) uint64 {
	return satSub64(a.burn[id], burnCueMS)
}

func filledBar(s string) bool {
	return s != "" && strings.Contains("░▒▓▰▁▂▃▄▅▆▇█▀", s)
}

func (bar pulseBar) paint(b *tui.Buffer, now uint64, lightTheme bool) {
	age := satSub64(now, bar.at)
	if age >= sweepMS {
		return
	}
	// A shared clock keeps the sweep moving across fresh samples. Offset
	// adjacent rows and let the tail travel past the end of short charts.
	const period = 1320
	r := bar.area
	phase := float64((now+uint64(r.Y)*503)%period) / period
	head := phase * (float64(r.Width) + 2)
	fade := min(1.0, float64(sweepMS-age)/1000)
	for i := max(0, int(head)-2); i <= int(head) && i < int(r.Width); i++ {
		cell := b.At(r.X+uint16(i), r.Y)
		if !filledBar(cell.Symbol) {
			continue
		}
		// Only the ink changes. In particular, reverse video makes a
		// foreground change visible as a background change on selection.
		if i == int(head) {
			cell.Modifier &^= tui.ModifierDim
			cell.Modifier |= tui.ModifierBold
		}
		if cell.Modifier.Contains(tui.ModifierReversed) {
			continue
		}
		strength := min(1.0, (3-head+float64(i))/2.5) * fade
		cell.Fg = highlightInk(cell.Fg, strength, lightTheme)
	}
}

// Scale all channels together to preserve hue, then lift saturated colors
// toward white. Keep enough contrast against a light terminal background.
func highlightInk(c tui.Color, strength float64, lightTheme bool) tui.Color {
	switch {
	case c.Kind == tui.ColorRGB:
		peak := float64(max(c.R, c.G, c.B))
		scale, lift := 255/max(1, peak), 0.46
		if lightTheme {
			scale, lift = min(scale, 1.5), 0.06
		}
		channel := func(v uint8) uint8 {
			target := float64(v)*scale*(1-lift) + 255*lift
			return uint8(math.Round(float64(v) + (target-float64(v))*strength))
		}
		return tui.RGBColor(channel(c.R), channel(c.G), channel(c.B))
	case strength > 0.65 && c.Kind >= tui.ColorBlack && c.Kind <= tui.ColorGray:
		c.Kind += tui.ColorDarkGray - tui.ColorBlack
	case strength > 0.65 && c.Kind == tui.ColorIndexed && c.Index < 8:
		c.Index += 8
	}
	return c
}

// Fade only the measured ink. Keep labels, selection and totals readable.
func (a *boardApp) ageInk(ink tui.Style, latest uint64) tui.Style {
	if latest == 0 {
		return ink
	}
	t := min(1.0, float64(satSub64(a.nowMS, latest))/float64(a.liveWindow()))
	dim := a.role(clistyle.RoleDim)
	if ink.HasFg && dim.HasFg && ink.Fg.Kind == tui.ColorRGB && dim.Fg.Kind == tui.ColorRGB {
		mix := func(x, y uint8) uint8 { return uint8(math.Round(float64(x)*(1-t) + float64(y)*t)) }
		return ink.WithFg(tui.RGBColor(mix(ink.Fg.R, dim.Fg.R), mix(ink.Fg.G, dim.Fg.G), mix(ink.Fg.B, dim.Fg.B)))
	}
	if t >= 0.8 {
		return dim
	}
	if t >= 0.45 {
		return ink.WithModifier(tui.ModifierDim)
	}
	return ink
}

func (a *boardApp) motionEnabled() bool {
	return a.liveBoard() && !a.snapshot().Preferences.MotionOff && !a.modalOpen() && !a.isFramed() && !a.searching && a.input == nil && (a.flow.open || a.tab == TabActivity || !a.conversation.screenMode)
}

// AnimationDelay returns zero when nothing visible needs another frame.
func (b *BoardSession) AnimationDelay() time.Duration {
	a := b.app
	delay := a.motionDelay()
	if a.pulse.spinner.glyph != "" {
		period := uint64(spinnerTick.Milliseconds())
		next := time.Duration(period-a.nowMS%period) * time.Millisecond
		if delay == 0 || next < delay {
			return next
		}
	}
	return delay
}

func (a *boardApp) motionDelay() time.Duration {
	if !a.motionEnabled() {
		return 0
	}
	now := a.nowMS
	var wait uint64
	if a.digestMotion() {
		if len(a.pulse.queues) > 0 {
			wait = 300
		}
		if !a.pulse.activity.tab.IsEmpty() {
			wait = 120
			if !a.pulse.activity.batch.area.IsEmpty() {
				wait = 65
			}
		}
	}
	if a.pulse.rail.running(now) {
		wait = 60
	}
	for _, n := range a.pulse.numbers {
		if n.running(now) {
			return 33 * time.Millisecond
		}
	}
	for _, r := range a.pulse.routes {
		if r.flight != 0 && satSub64(now, r.flight) < 600 {
			return 33 * time.Millisecond
		}
		if r.sample != 0 && satSub64(now, r.sample) < 5000 {
			wait = 60
		}
	}
	for _, bar := range a.pulse.bars {
		if satSub64(now, bar.at) < sweepMS {
			wait = 60
			break
		}
	}
	for _, f := range a.counters.fields {
		if f.visible && f.animation != nil {
			delay := max(1, satSub64(f.animation.next, now))
			if wait == 0 || delay < wait {
				wait = delay
			}
		}
	}
	return time.Duration(wait) * time.Millisecond
}

// SpinnerUpdate advances a visible one-cell animation on the terminal's
// current frame. Check the *previous* phase before advancing the clock so
// an expiring sweep gets its final full replay to erase the trail.
func (b *BoardSession) SpinnerUpdate(previous *tui.Buffer, now uint64) (tui.CellUpdate, bool) {
	a := b.app
	p := &a.pulse
	s := p.spinner
	if s.glyph == "" || previous == nil || previous != p.outputs[1] || p.base == nil ||
		!p.base.Area.Contains(s.at) || p.base.At(s.at.X, s.at.Y).Symbol != s.glyph ||
		a.motionDelay() != 0 || b.PerformanceEnabled() {
		return tui.CellUpdate{}, false
	}
	cell := *previous.At(s.at.X, s.at.Y)
	if cell.Skip {
		return tui.CellUpdate{}, false
	}
	a.nowMS = now
	cell.Symbol = feedbackGlyph(now, true)
	return tui.CellUpdate{X: s.at.X, Y: s.at.Y, Cell: cell}, true
}

// outputs[1] belongs to the terminal until the next diff. A new full
// paint can overwrite the old animation base (never published) or take
// the older output. Detach it before painting in case it becomes the base.
func (p *boardPulse) beginPaint(area tui.Rect) *tui.Buffer {
	frame := p.base
	p.base = nil
	if frame == nil {
		frame, p.outputs[0] = p.outputs[0], nil
	}
	if frame == nil || frame.Area != area {
		return tui.EmptyBuffer(area)
	}
	for i := range frame.Content {
		frame.Content[i].Reset()
	}
	return frame
}

func (p *boardPulse) publish(frame *tui.Buffer) *tui.Buffer {
	p.outputs[0], p.outputs[1] = p.outputs[1], frame
	return frame
}

func (b *BoardSession) capturePulse(frame *tui.Buffer) *tui.Buffer {
	if b.AnimationDelay() == 0 {
		return b.app.pulse.publish(frame)
	}
	b.app.pulse.base = frame
	return b.app.replayPulse()
}

// Animate borrows a frame until the next frame has been diffed. The terminal
// keeps the previous output while painting the current one.
// Animate only uses held data. Counters change less often than moving
// lights and require relayout of the aggregate digits.
func (b *BoardSession) Animate(now uint64) *tui.Buffer {
	a := b.app
	base := a.pulse.base
	if base == nil {
		return nil
	}
	a.nowMS = now
	for _, f := range a.counters.fields {
		if f.visible && f.animation != nil && now >= f.animation.next {
			frame := a.pulse.beginPaint(base.Area)
			a.renderFrame(frame)
			return b.capturePulse(frame)
		}
	}
	return a.replayPulse()
}

func (a *boardApp) replayPulse() *tui.Buffer {
	p := &a.pulse
	out := p.outputs[0]
	if out == nil || out.Area != p.base.Area {
		out = &tui.Buffer{Area: p.base.Area, Content: make([]tui.BufferCell, len(p.base.Content))}
	}
	copy(out.Content, p.base.Content)
	p.spinner.paint(out, a.nowMS)
	if !a.motionEnabled() {
		return p.publish(out)
	}
	for _, n := range p.numbers {
		if n.running(a.nowMS) {
			n.paint(out, ptr(n.value(a.nowMS)))
		}
	}
	bright := a.role(clistyle.RoleText).WithoutModifier(tui.ModifierDim).WithModifier(tui.ModifierBold)
	p.rail.paint(out, a.nowMS, bright, a.role(clistyle.RoleWorking))
	for _, bar := range p.bars {
		bar.paint(out, a.nowMS, a.look.Theme.Base == clistyle.ThemeLight)
	}
	a.paintFlowMotion(out, bright)
	if a.digestMotion() {
		a.paintDigestMotion(out)
	}
	return p.publish(out)
}

// Digest motion changes only the drawn frame. It never advances the
// reporting window or invents a delivery on an observed route.
type activityPulse struct {
	tab, bars, skyline, divider tui.Rect
	batch                       batchDiagram
}

func (a *boardApp) digestMotion() bool {
	return (!a.pulse.activity.tab.IsEmpty() || len(a.pulse.queues) > 0) && a.digest.held == nil && a.motionAllowed(OpsTarget{})
}

func (a *boardApp) paintDigestMotion(out *tui.Buffer) {
	now := a.nowMS
	light := a.look.Theme.Base == clistyle.ThemeLight
	// Waiting packets breathe together in place. Only delivered traffic travels.
	for _, q := range a.pulse.queues {
		phase := (now/300 + uint64(q.Y)) % 8
		if phase >= 4 {
			continue
		}
		for x := q.X; x < q.Right(); x++ {
			c := out.At(x, q.Y)
			if c.Symbol == "◇" {
				c.Fg = highlightInk(c.Fg, []float64{0.3, 0.75, 1, 0.5}[phase], light)
				if phase == 2 {
					c.Symbol = "◆"
				}
			}
		}
	}
	p := a.pulse.activity
	if p.tab.IsEmpty() {
		return
	}
	p.batch.paint(out, now)
	// The focus glow crosses the active tab, then the charts. Labels,
	// magnitudes, and click targets stay in the same cells.
	for i, r := range [...]tui.Rect{p.tab, p.bars, p.skyline, p.divider} {
		if r.IsEmpty() {
			continue
		}
		vertical := r.Width == 1
		size := r.Width
		if vertical {
			size = r.Height
		}
		head := int((now+uint64(i)*720)%4320) * (int(size) + 5) / 3360
		for j := max(0, head-4); j <= head && j < int(size); j++ {
			x, y := r.X+uint16(j), r.Y
			if vertical {
				x, y = r.X, r.Y+uint16(j)
			}
			for row := y; row < r.Bottom(); row++ {
				c := out.At(x, row)
				if i == 0 || c.Symbol == "│" || filledBar(c.Symbol) {
					c.Fg = highlightInk(c.Fg, float64(5-head+j)/5, light)
					if j == head {
						c.Modifier |= tui.ModifierBold
						c.Modifier &^= tui.ModifierDim
					}
				}
				if vertical {
					break
				}
			}
		}
	}
}

// A loop illustrates the report ratio, independent of the live event clock.
// The three lanes take turns. One beat can enter and one can leave the gate.
type batchDiagram struct {
	area          tui.Rect
	gate          uint16
	in, out       int
	lanes         [3]tui.Style
	digest, flash tui.Style
}

func (a *boardApp) drawBatchDiagram(b *tui.Buffer, r tui.Rect, before, after uint64) batchDiagram {
	peak := float64(max(before, after))
	d := batchDiagram{area: r, gate: r.X + (r.Width-5)*3/5,
		in: int(math.Round(1000 * float64(before) / peak)), out: int(math.Round(1000 * float64(after) / peak)),
		lanes:  [3]tui.Style{a.role(clistyle.RoleReview), a.role(clistyle.RoleLink), a.role(clistyle.RoleWorking)},
		digest: a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold),
		flash:  roleChip("", clistyle.RoleAccent, a.look).Style.WithModifier(tui.ModifierBold)}
	for i, edge := range [...]string{"╮ ", "┼─", "╯ "} {
		y := r.Y + uint16(i)
		b.SetString(r.X, y, strings.Repeat("─", int(d.gate-r.X)-2)+edge, d.lanes[i].WithModifier(tui.ModifierDim))
	}
	for i, line := range [...]string{"╭───╮", "┤TMT├", "╰───╯"} {
		b.SetString(d.gate, r.Y+uint16(i), line, d.digest)
	}
	b.SetString(d.gate+5, r.Y+1, strings.Repeat("─", int(r.Right()-d.gate)-6)+"▸", a.role(clistyle.RoleMuted))
	return d
}

func (d batchDiagram) paint(b *tui.Buffer, now uint64) {
	if d.area.IsEmpty() {
		return
	}
	const beat = 520
	// Three beats of approach and two of departure. Use absolute time
	// so a delayed frame or a resize cannot stretch or restart a batch.
	t := int(now%(3000*beat)) + 3000*beat
	step := t / beat
	r := d.area
	packet := func(x, y, start uint16, ink tui.Style, symbol string) {
		if x >= start+2 {
			b.SetString(x-2, y, "·", ink)
		}
		if x > start {
			b.SetString(x-1, y, "━", ink)
		}
		b.SetString(x, y, symbol, ink.WithModifier(tui.ModifierBold))
	}
	for i := 1; i <= 3; i++ {
		n := step + i
		if n*d.in%1000 >= d.in {
			continue
		}
		dx := int(d.gate-r.X-2) * (3*beat + t - n*beat) / (3 * beat)
		packet(r.X+uint16(dx), r.Y+uint16(n%3), r.X, d.lanes[n%3], "●")
	}
	for i := 0; i < 2; i++ {
		n := step - i
		if n*d.out%1000 >= d.out {
			continue
		}
		age := t - n*beat
		if age < 195 {
			b.SetStyle(tui.NewRect(d.gate+1, r.Y+1, 3, 1), d.flash)
		}
		dx := int(r.Right()-d.gate-6) * age / (2 * beat)
		packet(d.gate+5+uint16(dx), r.Y+1, d.gate+5, d.digest, "◆")
	}
}

package ops

import (
	"math/big"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's top bar (board/top_bar.rs): a fitted caption and globally
// observed attention; it acquires nothing.

type topBarAttention struct {
	online string
	ascii  bool
	clock  *clockNotice
}

func (a topBarAttention) line(look Look, words bool) tui.Line {
	// ● is for working only; online reads as on.
	mark, suffix := "✓", ""
	if a.ascii {
		mark = "+"
	}
	if words {
		suffix = " online"
	}
	online := tui.StyledSpan(mark+" "+a.online+suffix, look.role(clistyle.RoleMuted))
	if a.clock == nil {
		return tui.LineFromSpans(online)
	}
	return tui.LineFromSpans(tui.StyledSpan(a.clock.label(a.ascii), look.role(a.clock.role)), tui.RawSpan("  "), online)
}

func (c *clockNotice) label(ascii bool) string {
	mark := c.mark
	if ascii {
		mark = map[string]string{"○": "o", "✕": "x", "◆": "*", "⠹": "~"}[mark]
	}
	return mark + " " + c.text
}

// topBarObservations is held limits and the selected member's context use.
type topBarObservations struct {
	limits  []limitStanding
	context *topBarContext
	now     uint64
}

type topBarContext struct {
	name         string
	usedTokens   uint64
	windowTokens *uint64
}

func (o topBarObservations) line(weekly, window bool, width *int, look Look) tui.Line {
	spans := limitsLine(o.limits, weekly, o.now, look)
	if o.context != nil {
		usage := o.context
		role := clistyle.RoleText
		if usage.windowTokens != nil && new(big.Int).Mul(new(big.Int).SetUint64(usage.usedTokens), big.NewInt(100)).Cmp(new(big.Int).Mul(new(big.Int).SetUint64(*usage.windowTokens), big.NewInt(80))) >= 0 {
			role = clistyle.RoleWaiting
		}
		value := sourceTokens(usage.usedTokens)
		if usage.windowTokens != nil && window {
			value += " / " + sourceTokens(*usage.windowTokens)
		}
		name := singleLine(usage.name)
		if width != nil {
			providers := 0
			for _, span := range spans {
				providers += span.Width()
			}
			room := max(*width-(providers+9+clistyle.DisplayWidth(value)), 1)
			name = fit(name, min(room, clistyle.DisplayWidth(name)))
		}
		spans = append(spans, tui.StyledSpan("  │ "+name+" ctx ", look.role(clistyle.RoleMuted)), tui.StyledSpan(value, look.role(role)))
	}
	return tui.LineFromSpans(spans...)
}

type topBarDriver struct {
	full, compact string
	setup         bool
}

// topBarCaption names the view layer and the running version after the mark.
type topBarCaption struct {
	layer, version, ops, compact *string
	driver                       *topBarDriver
}

type topBarPainted struct {
	control  *tui.Rect
	controls int
	driver   *tui.Rect
	clock    *tui.Rect
}

type topBarNamed int

const (
	namedWithOps topBarNamed = iota
	namedFull
	namedCompact
	namedNone
)

// paintTopBar paints the caption and attention strip. Whole segments
// yield in the approved order; controls take the caption side's right end.
func paintTopBar(buffer *tui.Buffer, area tui.Rect, caption topBarCaption, attention *topBarAttention, observations *topBarObservations, look Look, controls []uint16) topBarPainted {
	stages := []struct {
		named                                     topBarNamed
		withControl, weekly, words, window, brand bool
	}{
		{namedWithOps, true, true, true, true, true},
		{namedFull, true, true, true, true, true},
		{namedFull, false, true, true, true, true},
		{namedCompact, false, true, true, true, true},
		{namedNone, true, true, true, true, true},
		{namedNone, true, false, true, true, true},
		{namedNone, true, false, false, true, true},
		{namedNone, true, false, false, false, true},
		{namedNone, true, false, false, false, false},
	}
	for index, stage := range stages {
		// A stage naming what the caption lacks is the stage below it.
		var text *string
		switch {
		case stage.named == namedNone:
		case stage.named == namedWithOps && caption.version != nil && caption.ops != nil:
			text = ptr(" " + *caption.version + " · ops " + *caption.ops)
		case stage.named == namedFull && caption.version != nil:
			text = ptr(" " + *caption.version)
		case stage.named == namedCompact && caption.version != nil && caption.compact != nil && *caption.compact != *caption.version:
			text = ptr(" " + *caption.compact)
		default:
			continue
		}
		counts := []int{0}
		if stage.withControl && len(controls) > 0 {
			counts = nil
			for count := len(controls); count >= 1; count-- {
				counts = append(counts, count)
			}
		}
		for attempt, count := range counts {
			fallback := attempt+1 == len(counts)
			controlWidth := uint16(0)
			for _, width := range controls[:count] {
				controlWidth = satAdd16(controlWidth, width)
			}
			controlWidth = satAdd16(controlWidth, uint16(max(count-1, 0)))
			var right *tui.Line
			leftWidth := area.Width
			if attention != nil {
				line := attention.line(look, stage.words)
				right = &line
				leftWidth = satSub16(area.Width, satAdd16(uint16(line.Width()), 2))
			}
			spans := []tui.Span{tui.StyledSpan(" ▚ TMT", look.role(clistyle.RoleText))}
			if text != nil {
				spans = append(spans, tui.StyledSpan(*text, look.role(clistyle.RoleMuted)))
			}
			gap, brand := "", ""
			if stage.brand {
				gap, brand = "   ", "OPS / UI"
			}
			spans = append(spans, tui.StyledSpan(gap, look.role(clistyle.RoleText)), tui.StyledSpan(brand, look.role(clistyle.RoleMuted)))
			line := tui.LineFromSpans(spans...)
			var driver *topBarDriver
			driverText := ""
			if caption.driver != nil {
				room := int(leftWidth) - (line.Width() + int(controlWidth) + 2)
				for _, candidate := range []string{caption.driver.full, caption.driver.compact} {
					if clistyle.DisplayWidth(candidate) <= max(room, 0) {
						driver, driverText = caption.driver, candidate
						break
					}
				}
			}
			// A missing return key needs a reachable setup control even
			// when the full version and ancillary controls do not fit.
			if driver == nil && caption.driver != nil && caption.driver.setup && (!fallback || index+1 < len(stages)) {
				continue
			}
			driverWidth := uint16(clistyle.DisplayWidth(driverText))
			chipRight := leftWidth
			if driver != nil {
				leftWidth = satSub16(leftWidth, driverWidth+1)
			}
			var control *tui.Rect
			if controlWidth > 0 && satAdd16(controlWidth, uint16(line.Width())+1) <= leftWidth && area.Height > 0 {
				rect := tui.NewRect(area.X+leftWidth-controlWidth, area.Y, controlWidth, 1)
				control = &rect
			}
			if (text != nil || !fallback) && controlWidth > 0 && control == nil {
				continue
			}
			if control != nil {
				leftWidth = satSub16(leftWidth, controlWidth+1)
			}
			var extra *tui.Line
			if observations != nil {
				var width *int
				if index+1 == len(stages) {
					room := max(int(leftWidth)-line.Width(), 0)
					width = &room
				}
				value := observations.line(stage.weekly, stage.window, width, look)
				extra = &value
			}
			extraWidth := 0
			if extra != nil {
				extraWidth = extra.Width()
			}
			if text != nil && line.Width()+extraWidth > int(leftWidth) {
				continue
			}
			if extra != nil && len(extra.Spans) > 0 {
				if line.Width()+extra.Width() > int(leftWidth) {
					if index+1 < len(stages) || !fallback {
						continue
					}
					// At extremely small sizes keep attention evidence rather than
					// clip an observation into a smaller-looking value.
				} else {
					line.Spans = append(line.Spans, extra.Spans...)
				}
			}
			nameWidth := satSub16(leftWidth, uint16(line.Width())+3)
			if caption.layer != nil && nameWidth > 0 {
				name := singleLine(*caption.layer)
				line.Spans = append(line.Spans, tui.StyledSpan(" · "+fit(name, min(int(nameWidth), clistyle.DisplayWidth(name))), look.role(clistyle.RoleMuted)))
			}
			if line.Width() > int(leftWidth) {
				line = tui.StyledLine(fit(lineText(line), int(leftWidth)), look.role(clistyle.RoleMuted))
			}
			tui.PaintLeft(buffer, tui.Rect{X: area.X, Y: area.Y, Width: leftWidth, Height: area.Height}, line)
			if right != nil && right.Width() <= int(area.Width) {
				tui.PaintRight(buffer, area, *right)
			}
			var driverRect *tui.Rect
			if driver != nil {
				rect := tui.NewRect(area.X+chipRight-driverWidth, area.Y, driverWidth, 1)
				ink := look.role(clistyle.RoleMuted)
				if driver.setup {
					ink = look.role(clistyle.RoleWaiting).Patch(look.wash(clistyle.RoleWaiting, 10)).WithModifier(tui.ModifierBold)
				}
				tui.PaintLeft(buffer, rect, tui.StyledLine(driverText, ink))
				driverRect = &rect
			}
			painted := topBarPainted{control: control, driver: driverRect}
			if attention != nil && attention.clock != nil && right.Width() <= int(area.Width) {
				rect := tui.NewRect(area.Right()-uint16(right.Width()), area.Y, uint16(clistyle.DisplayWidth(attention.clock.label(attention.ascii))), 1)
				painted.clock = &rect
			}
			if control != nil {
				painted.controls = count
			}
			return painted
		}
	}
	return topBarPainted{}
}

func sourceTokens(value uint64) string { return formatTokens(new(big.Int).SetUint64(value)) }

func lineText(line tui.Line) string {
	text := ""
	for _, span := range line.Spans {
		text += span.Content
	}
	return text
}

func satAdd16(a, b uint16) uint16 {
	if a > 65535-b {
		return 65535
	}
	return a + b
}

func satSub16(a, b uint16) uint16 {
	if b > a {
		return 0
	}
	return a - b
}

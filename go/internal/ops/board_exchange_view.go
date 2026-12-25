package ops

import (
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Exchange headers, sender and status colours and the grouped body gutter
// (board/exchange_view.rs).

const (
	// spinnerDelay passes before held content shows that it is refreshing.
	spinnerDelay = 100 * time.Millisecond
	spinnerTick  = 80 * time.Millisecond
)

var spinnerFrames = [...]string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// feedbackGlyph turns on the shared tick with motion, else holds still.
func feedbackGlyph(nowMS uint64, motion bool) string {
	if motion {
		return spinnerFrames[(nowMS/uint64(spinnerTick.Milliseconds()))%uint64(len(spinnerFrames))]
	}
	return "⠹"
}

// exchangeSender is who wrote an exchange: you (accent) or an agent.
type exchangeSender struct {
	name string
	you  bool
}

func (s exchangeSender) style(look Look) tui.Style {
	role := clistyle.RoleReview
	if s.you {
		role = clistyle.RoleAccent
	}
	return look.role(role).WithModifier(tui.ModifierBold)
}

// fitPair shortens two names to share width cells. Each may use what the
// other leaves, and neither loses its half to a longer one.
func fitPair(from, to string, width int) (string, string) {
	width = max(width, 0)
	cells := min(clistyle.DisplayWidth(from), max((width+1)/2, width-clistyle.DisplayWidth(to)))
	short := func(name string, cells int) string {
		if clistyle.DisplayWidth(name) <= cells {
			return name
		}
		return strings.TrimRight(fit(name, cells), " ")
	}
	return short(from, cells), short(to, width-cells)
}

// headerNameCells is what a header leaves of a longer name.
const headerNameCells = 16

// shortStamp drops the first parts of a stamp while they take the room of the
// two names. The last part, the age, stays.
func shortStamp(stamp, from, to string, width int) string {
	for {
		names := width - clistyle.DisplayWidth(stamp) - 6
		left, right := fitPair(from, to, names)
		enough := func(short, name string) bool {
			return clistyle.DisplayWidth(short) >= min(clistyle.DisplayWidth(name), headerNameCells)
		}
		_, rest, more := strings.Cut(stamp, " · ")
		if !more || enough(left, from) && enough(right, to) {
			return stamp
		}
		stamp = rest
	}
}

// stateRows are a state line's rows. A text that only explains takes one row,
// up to the last of its parts that fits. Any other wraps, because it can say
// what to do next.
func stateRows(line tui.Line, explains bool, width int) []tui.Line {
	text := lineText(line)
	if !explains || clistyle.DisplayWidth(text) <= width {
		return wrapStyled(line, width)
	}
	end := 0
	for _, part := range []string{": ", ", "} {
		for at := 0; ; {
			next := strings.Index(text[at:], part)
			if next < 0 || clistyle.DisplayWidth(text[:at+next]) > width {
				break
			}
			end, at = max(end, at+next), at+next+len(part)
		}
	}
	if end == 0 {
		return wrapStyled(line, width)
	}
	short := tui.Line{Style: line.Style}
	for _, span := range line.Spans {
		if end <= 0 {
			break
		}
		span.Content = span.Content[:min(len(span.Content), end)]
		end -= len(span.Content)
		short.Spans = append(short.Spans, span)
	}
	return []tui.Line{short}
}

// exchangeHeader is " sender → recipient ... stamp ".
func exchangeHeader(sender exchangeSender, recipient, stamp string, readOnly bool, width int, look Look) tui.Line {
	if width == 0 {
		return tui.Line{}
	}
	stamp = singleLine(stamp)
	if readOnly {
		stamp += " · read-only"
	}
	stamp = shortStamp(stamp, singleLine(sender.name), singleLine(recipient), width)
	if clistyle.DisplayWidth(stamp)+7 > width && readOnly {
		stamp = "read-only"
	}
	right := min(clistyle.DisplayWidth(stamp)+2, width)
	if right < 2 {
		return tui.StyledLine(fit(stamp, width), look.role(clistyle.RoleDim))
	}
	left := width - right
	names := max(left-4, 0)
	name, recipient := fitPair(singleLine(sender.name), singleLine(recipient), names)
	spans := []tui.Span{tui.RawSpan(" "), tui.StyledSpan(name, sender.style(look)),
		tui.StyledSpan(" → ", look.role(clistyle.RoleDim)), tui.StyledSpan(fit(recipient, names-clistyle.DisplayWidth(name)), look.role(clistyle.RoleMuted))}
	if left < 4 {
		spans = []tui.Span{tui.RawSpan(strings.Repeat(" ", left))}
	}
	used := 0
	for _, span := range spans {
		used += span.Width()
	}
	spans = append(spans, tui.RawSpan(strings.Repeat(" ", max(left-used, 0))),
		tui.StyledSpan(" "+fit(stamp, max(right-2, 0))+" ", look.role(clistyle.RoleMuted)))
	return tui.LineFromSpans(spans...)
}

// bodyIndent is the cells before a message body: one deeper than its header (#5920).
const bodyIndent = 2

func feedbackLineIndent(text tui.Line) tui.Line {
	return tui.LineFromSpans(append([]tui.Span{tui.RawSpan(strings.Repeat(" ", bodyIndent))}, text.Spans...)...)
}

func feedbackMark(state feedbackState, glyphs clistyle.Glyphs) string {
	if state == feedbackWorking && glyphs == clistyle.GlyphsUnicode {
		return feedbackGlyph(0, false)
	}
	return state.glyph(glyphs)
}

// feedbackLabel is retained history's neutral caption with the same glyphs.
func feedbackLabel(feedback deliveryFeedback, glyphs clistyle.Glyphs) string {
	if feedback.state == feedbackWorking && glyphs == clistyle.GlyphsUnicode {
		// Retained delivery metadata is a caption, not another live timer.
		return "› " + feedback.text
	}
	if mark := feedbackMark(feedback.state, glyphs); mark != "" {
		return mark + " " + feedback.text
	}
	return feedback.text
}

// feedbackContent styles the authored status by its state and text.
func feedbackContent(feedback deliveryFeedback, look Look, glyphs clistyle.Glyphs) tui.Line {
	var spans []tui.Span
	if mark := feedbackMark(feedback.state, glyphs); mark != "" {
		role := clistyle.RoleDim
		switch {
		case feedback.state == feedbackNotSent:
			role = clistyle.RoleBlocked
		case feedback.state == feedbackWaiting:
			role = clistyle.RoleWaiting
		case feedback.state == feedbackDelivered, feedback.state == feedbackWorking && feedback.emphasis != nil:
			role = clistyle.RoleWorking
		}
		spans = append(spans, tui.StyledSpan(mark, look.role(role)))
	}
	prefix := ""
	if len(spans) > 0 {
		prefix = " "
	}
	dim := look.role(clistyle.RoleDim)
	if r := feedback.emphasis; r != nil {
		spans = append(spans, tui.StyledSpan(prefix+feedback.text[:r[0]], dim), tui.StyledSpan(feedback.text[r[0]:r[1]], look.role(clistyle.RoleWorking)),
			tui.StyledSpan(feedback.text[r[1]:], dim))
	} else {
		spans = append(spans, tui.StyledSpan(prefix+feedback.text, dim))
	}
	return tui.LineFromSpans(spans...)
}

// exchangeBody adds the shared gutter without flattening the Markdown
// owner's block styles.
func exchangeBody(line tui.Line, look Look) tui.Line {
	spans := []tui.Span{tui.RawSpan(strings.Repeat(" ", bodyIndent))}
	for _, span := range line.Spans {
		span.Style = look.role(clistyle.RoleText).Patch(line.Style).Patch(span.Style)
		spans = append(spans, span)
	}
	return tui.LineFromSpans(spans...)
}

func exchangeWaiting(look Look) tui.Line {
	return tui.LineFromSpans(tui.RawSpan(strings.Repeat(" ", bodyIndent)), tui.StyledSpan("Open request", look.role(clistyle.RoleDim)))
}

// ageStamp is the exchange and pane-output age wording.
func ageStamp(age string) string {
	switch age {
	case "–":
		return "—"
	case "now", "—":
		return age
	}
	return age + " ago"
}

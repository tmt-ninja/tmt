package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's look and shared text helpers (look.rs, notes.rs, view.rs fit,
// section_rule.rs, keycap.rs).

// Look is a theme at the terminal's depth.
type Look struct {
	Theme clistyle.Theme
	Depth clistyle.Depth
}

func (l Look) role(role clistyle.Role) tui.Style { return tui.ScreenStyle(l.Theme, role, l.Depth) }

// selection keeps the row's foreground under the selection background; a
// terminal without background colors reverses instead.
func (l Look) selection() tui.Style {
	style := l.role(clistyle.RoleText).Patch(l.role(clistyle.RoleSelection))
	if !style.HasBg {
		return style.WithModifier(tui.ModifierReversed)
	}
	return style
}

// keycap is a key's padded cap.
func (l Look) keycap(selected bool) tui.Style {
	if l.Depth == clistyle.NoColor {
		return tui.NewStyle().WithModifier(tui.ModifierBold | tui.ModifierReversed).WithoutModifier(tui.ModifierDim)
	}
	role := clistyle.RoleKeycap
	if selected {
		role = clistyle.RoleKeycapSelected
	}
	style := tui.ScreenFill(l.Theme, role, l.Depth, tui.FillSolid)
	if !style.HasFg && style.HasBg {
		style = style.WithFg(tui.WhiteColor)
	}
	if style.HasBg {
		style = style.WithoutModifier(tui.ModifierReversed)
	}
	return style.WithModifier(tui.ModifierBold).WithoutModifier(tui.ModifierDim)
}

// sanitize keeps only displayable text.
func sanitize(text string) string { return ptyprotocol.SanitizeOutput([]byte(text)) }

var singleLineReplacer = strings.NewReplacer("\n", " ", "\u2028", " ", "\u2029", " ")

// singleLine sanitizes a label onto one display row.
func singleLine(text string) string {
	return singleLineReplacer.Replace(sanitize(text))
}

// fit truncates text to width display cells.
func fit(text string, width int) string {
	return tui.FitLine(text, uint16(min(width, 65535)), tui.TruncateFlow(), clistyle.AlignLeft)
}

// plainRule is a dim section rule, titled when title is set.
func plainRule(title string, width int) string {
	title = singleLine(title)
	if title == "" {
		return strings.Repeat("─", width)
	}
	heading := "── " + title + " "
	tail := max(width-clistyle.DisplayWidth(heading), 0)
	return fit(heading+strings.Repeat("─", tail), width)
}

// keycapSpan is " key " in the keycap style.
func keycapSpan(key string, selected bool, look Look) tui.Span {
	return tui.StyledSpan(" "+singleLine(key)+" ", look.keycap(selected))
}

// keycapLabel is an optional keycap, a space and the label.
func keycapLabel(key *string, label string, selected bool, look Look) tui.Line {
	var spans []tui.Span
	if key != nil {
		spans = append(spans, keycapSpan(*key, selected, look), tui.RawSpan(" "))
	}
	return tui.LineFromSpans(append(spans, tui.RawSpan(singleLine(label)))...)
}

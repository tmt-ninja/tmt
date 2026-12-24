package ops

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// One dense squad or member row (board/tree_row.rs) and the look's
// selection styles (look.rs).

// nameSpan is where the agent's name sits in its cell's spans.
const nameSpan = 5

var selectionMarks = []rune{'◆', '✕', '◐', '●', '○', '✓', '◌', '!', '≠'}

func (l Look) conversation() tui.Style {
	style := l.role(clistyle.RoleText).Patch(l.role(clistyle.RoleConversation))
	if !style.HasBg {
		return style.WithModifier(tui.ModifierReversed)
	}
	return style
}

func (l Look) rowSpan(selected bool, style tui.Style, emphasize bool) tui.Style {
	if selected && !l.selection().HasBg {
		if emphasize {
			return tui.NewStyle().WithModifier(tui.ModifierBold)
		}
		return tui.NewStyle()
	}
	return style
}

func (l Look) selected(selected bool, value tui.Style) tui.Style {
	if !selected {
		return value
	}
	return l.selection().Patch(l.rowSpan(true, value, false)).WithoutModifier(tui.ModifierBold)
}

// selectedWords recolors weak and state words on selection backgrounds,
// leaving the regions that own their selection ink.
func (l Look) selectedWords(buffer *tui.Buffer, ink []tui.Rect, tinted bool) {
	selection := l.role(clistyle.RoleSelection)
	if !selection.HasBg {
		return
	}
	tint := selection.Bg
	if conversation := l.role(clistyle.RoleConversation); tinted && conversation.HasBg {
		tint = conversation.Bg
	}
	text := l.role(clistyle.RoleText)
	if !text.HasFg {
		return
	}
	var weak, colored []tui.Style
	for _, role := range []clistyle.Role{clistyle.RoleMuted, clistyle.RoleDim} {
		weak = append(weak, l.role(role))
	}
	for _, role := range []clistyle.Role{clistyle.RoleAccent, clistyle.RoleUnread, clistyle.RoleWaiting, clistyle.RoleWorking, clistyle.RoleReview, clistyle.RoleBlocked, clistyle.RoleLink} {
		colored = append(colored, l.role(role))
	}
	matches := func(styles []tui.Style, fg tui.Color) bool {
		for _, style := range styles {
			if style.HasFg && style.Fg == fg {
				return true
			}
		}
		return false
	}
	area := buffer.Area
	width := max(int(area.Width), 1)
	for index := range buffer.Content {
		cell := &buffer.Content[index]
		if cell.Bg != selection.Bg && cell.Bg != tint || cell.Fg.Kind == tui.ColorReset || cell.Modifier&tui.ModifierReversed != 0 {
			continue
		}
		point := tui.Position{X: area.X + uint16(index%width), Y: area.Y + uint16(index/width)}
		owned := false
		for _, region := range ink {
			owned = owned || region.Contains(point)
		}
		if owned {
			continue
		}
		r, size := utf8.DecodeRuneInString(cell.Symbol)
		mark := size == len(cell.Symbol) && size > 0 && containsRune(selectionMarks, r)
		if matches(weak, cell.Fg) || matches(colored, cell.Fg) && !mark {
			cell.Fg = text.Fg
		}
	}
}

func containsRune(runes []rune, r rune) bool {
	for _, candidate := range runes {
		if candidate == r {
			return true
		}
	}
	return false
}

func roleChip(glyph string, role clistyle.Role, look Look) tui.Span {
	fill := tui.ScreenFill(look.Theme, role, look.Depth, tui.FillSolid)
	var style tui.Style
	switch {
	case look.Depth == clistyle.NoColor || !fill.HasBg:
		style = tui.NewStyle().WithModifier(tui.ModifierReversed)
	case fill.Bg.Kind != tui.ColorRGB:
		style = look.role(role)
		style.HasBg, style.Bg = false, tui.Color{}
		style = style.WithModifier(tui.ModifierReversed).WithoutModifier(tui.ModifierDim)
	default:
		style = fill.WithoutModifier(tui.ModifierDim | tui.ModifierReversed)
	}
	text := " "
	if glyph != "" {
		text = " " + glyph + " "
	}
	return tui.StyledSpan(text, style)
}

// labelTrack is the cells a label and its gap take before every name: a
// symbol needs four, and one emoji among the labels makes it five for all.
func labelTrack(labels []BoardLabel) int {
	for _, label := range labels {
		if clistyle.DisplayWidth(label.Glyph) > 1 {
			return 5
		}
	}
	return 4
}

func labelChip(label BoardLabel, look Look) tui.Span {
	role, _ := lookRole(label.Color)
	return roleChip(label.Glyph, role, look)
}

type treeRowPaint struct {
	lifting           bool
	size              string
	alignLabels       bool
	labelTrack        int // cells for a label and its gap
	source            *OpsTreeRow
	label             *BoardLabel
	expanded, last    bool
	folds             bool
	state             tui.Line
	statePrimaryWidth *int
	stateAttention    []bool
	tokens            string
	tokensBold        bool
	session           string
	selected, unread  bool
	inConversation    bool
	openHint          *tui.Line
	workHint          *tui.Line
	// squads counts the agent's squads; more than one marks the name ×N (#7534).
	squads int
	query  string
}

type paintedRow struct {
	label, state, task, tokens *tui.Rect
}

func (row *treeRowPaint) style(look Look, value tui.Style, attention bool) tui.Style {
	idle := row.source.Activity != nil && row.source.Activity.Activity.Phase == PhaseIdle && !row.source.Activity.Waiting && (row.source.State == nil || *row.source.State != "blocked")
	if idle && !row.selected && !row.unread && !attention && (value == look.role(clistyle.RoleText) || value == look.role(clistyle.RoleMuted)) {
		value = look.role(clistyle.RoleDim)
	}
	var result tui.Style
	if row.inConversation {
		result = look.conversation().Patch(look.rowSpan(true, value, false)).WithoutModifier(tui.ModifierBold)
		conversation := look.conversation()
		result.Bg, result.HasBg = conversation.Bg, conversation.HasBg
	} else {
		result = look.selected(row.selected, value)
	}
	if idle && !row.selected && !row.unread && attention {
		return result.WithoutModifier(tui.ModifierDim)
	}
	return result
}

// paintTreeLine is a group row read as one line across every column.
func paintTreeLine(buffer *tui.Buffer, area tui.Rect, expanded bool, spans []tui.Span, selected bool, look Look) {
	fold := "▸ "
	if expanded {
		fold = "▾ "
	}
	line := []tui.Span{tui.StyledSpan(" ", look.selected(selected, look.role(clistyle.RoleText))), tui.StyledSpan(fold, look.selected(selected, look.role(clistyle.RoleMuted)))}
	for _, span := range spans {
		line = append(line, tui.StyledSpan(span.Content, look.selected(selected, span.Style)))
	}
	width := 0
	for _, span := range line {
		width += span.Width()
	}
	line = append(line, tui.StyledSpan(strings.Repeat(" ", max(int(area.Width)-width, 0)), look.selected(selected, look.role(clistyle.RoleText))))
	tui.PaintLeft(buffer, area, tui.LineFromSpans(line...))
}

func lineWidth(line tui.Line) int { return line.Width() }

// paintTreeRow paints one row across the slots.
func paintTreeRow(buffer *tui.Buffer, area tui.Rect, slots []fieldSlot, row *treeRowPaint, look Look) paintedRow {
	base := row.style(look, look.role(clistyle.RoleText), false)
	for y := area.Y; y < area.Bottom(); y++ {
		tui.PaintLeft(buffer, tui.NewRect(area.X, y, area.Width, 1), tui.StyledLine(strings.Repeat(" ", int(area.Width)), base))
	}
	var painted paintedRow
	for _, slot := range slots {
		cell := tui.NewRect(slot.rect.X, area.Y, slot.rect.Width, min(area.Height, 1)).Intersect(area)
		if cell.IsEmpty() {
			continue
		}
		fitCell := func(value string, align clistyle.Align) string {
			return tui.FitLine(value, cell.Width, tui.TruncateFlow(), align)
		}
		var openHint *tui.Line
		var line tui.Line
		switch slot.field {
		case FieldAgent:
			member := row.source.Target.Kind == TargetMember
			branch := "▸ "
			switch {
			case member:
				corner := "├"
				if row.last {
					corner = "└"
				}
				branch = " " + corner + "─ "
				if row.lifting {
					branch = " ⇅  "
				}
				if row.folds {
					if row.expanded {
						branch += "▾ "
					} else {
						branch += "▸ "
					}
				}
			case row.expanded:
				branch = "▾ "
			}
			memberDepth := 0
			if member {
				memberDepth = 1
			}
			indent := min(max(row.source.Depth-memberDepth, 0), max(int(cell.Width)-(clistyle.DisplayWidth(branch)+3), 0)/2)
			branch = strings.Repeat("  ", indent) + branch
			offset := 1 + clistyle.DisplayWidth(branch)
			showLabel := member && row.label != nil && offset+row.labelTrack <= int(cell.Width)
			if showLabel {
				rect := tui.NewRect(cell.X+uint16(offset), cell.Y, uint16(clistyle.DisplayWidth(row.label.Glyph)+2), 1)
				painted.label = &rect
			}
			// Give labels a fixed track on wider columns. A label
			// change must not shift the member name under the pointer.
			align := member && int(cell.Width) >= offset+17
			lead, labelRoom := 0, 0
			if row.source.Lead {
				lead = 1
			}
			if showLabel || (align && row.alignLabels) {
				labelRoom = row.labelTrack
			}
			nameWidth := max(int(cell.Width)-(1+clistyle.DisplayWidth(branch)+lead+labelRoom), 0)
			name := singleLine(row.source.Title)
			if member && row.squads > 1 {
				name += " ×" + strconv.Itoa(row.squads)
			}
			if hint := row.openHint; hint != nil {
				available := max(nameWidth-(hint.Width()+1), 0)
				first := 0
				if r, _ := utf8.DecodeRuneInString(name); name != "" {
					first = clistyle.DisplayWidth(string(r))
				}
				minimum := first
				if member && row.squads > 1 {
					// Keep the membership count ahead of the optional open hint.
					minimum = clistyle.DisplayWidth(name)
				} else if clistyle.DisplayWidth(name) > available {
					minimum++
				}
				if first > 0 && available >= minimum && nameWidth > hint.Width() {
					openHint = hint
				}
			}
			fitted := nameWidth
			if openHint != nil {
				fitted = max(nameWidth-(openHint.Width()+1), 0)
			}
			labelText, gap, leadMark := strings.Repeat(" ", labelRoom), "", strings.Repeat(" ", lead)
			if showLabel {
				labelText = " " + row.label.Glyph + " "
				gap = strings.Repeat(" ", max(0, labelRoom-clistyle.DisplayWidth(labelText)))
			}
			if row.source.Lead {
				leadMark = "✦"
			}
			rail := " "
			if row.selected {
				rail = "▌"
			} else if row.unread {
				rail = "•"
			}
			line = tui.LineFromSpans(tui.StyledSpan(rail, look.role(clistyle.RoleAccent)), tui.StyledSpan(branch, look.role(clistyle.RoleMuted)),
				tui.RawSpan(labelText), tui.RawSpan(gap), tui.StyledSpan(leadMark, look.role(clistyle.RoleMuted)), tui.StyledSpan(fit(name, fitted), look.role(clistyle.RoleText)))
		case FieldState:
			primary := uint16(row.state.Width())
			if row.statePrimaryWidth != nil {
				primary = uint16(*row.statePrimaryWidth)
			}
			primary = min(primary, cell.Width)
			if primary > 0 {
				rect := tui.NewRect(cell.X, cell.Y, primary, 1)
				painted.state = &rect
			}
			if task := uint16(min(row.state.Width(), int(cell.Width))) - primary; task > 0 {
				rect := tui.NewRect(cell.X+primary, cell.Y, task, 1)
				painted.task = &rect
			}
			line = tui.Line{Spans: append([]tui.Span(nil), row.state.Spans...), Style: row.state.Style}
			if line.Width() > int(cell.Width) && len(line.Spans) > 0 {
				prefix := 0
				for _, span := range line.Spans[:len(line.Spans)-1] {
					prefix += span.Width()
				}
				last := &line.Spans[len(line.Spans)-1]
				last.Content = fit(last.Content, max(int(cell.Width)-prefix, 0))
			}
		case FieldSession:
			line = tui.StyledLine(fitCell(row.session, clistyle.AlignLeft), look.role(clistyle.RoleMuted))
		case FieldActivity:
			line = tui.StyledLine("", look.role(clistyle.RoleMuted))
		case FieldTokens:
			rect := cell
			painted.tokens = &rect
			role := clistyle.RoleText
			if row.tokens == "—" {
				role = clistyle.RoleDim
			}
			line = tui.StyledLine(fitCell(row.tokens, clistyle.AlignRight), look.role(role))
		default:
			continue
		}
		line.Style = row.style(look, line.Style, false)
		for index := range line.Spans {
			attention := slot.field == FieldState && index < len(row.stateAttention) && row.stateAttention[index]
			line.Spans[index].Style = row.style(look, line.Spans[index].Style, attention)
		}
		if slot.field == FieldAgent && row.label != nil && len(line.Spans) > 2 {
			line.Spans[2].Style = labelChip(*row.label, look).Style
		}
		if slot.field == FieldTokens && row.tokensBold {
			line.Style = line.Style.WithModifier(tui.ModifierBold)
			for index := range line.Spans {
				line.Spans[index].Style = line.Spans[index].Style.WithModifier(tui.ModifierBold)
			}
		}
		if slot.field == FieldAgent && len(line.Spans) > nameSpan {
			if row.source.Target.Kind == TargetSquad {
				line.Spans[1].Style = look.role(clistyle.RoleAccent)
				line.Spans[nameSpan].Style = look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
			}
			if row.source.Lead {
				line.Spans[4].Style = look.role(clistyle.RoleWaiting)
			}
			if row.selected {
				line.Spans[0].Style = look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
			}
		}
		if (row.selected || row.inConversation) && slot.field == FieldAgent && len(line.Spans) > nameSpan {
			line.Spans[nameSpan].Style = line.Spans[nameSpan].Style.WithModifier(tui.ModifierBold)
		}
		if slot.field == FieldAgent {
			name := &line.Spans[nameSpan]
			trimmed := strings.TrimRight(name.Content, " ")
			padding := len(name.Content) - len(trimmed)
			var work *tui.Line
			if row.workHint != nil && padding > row.workHint.Width()+1 {
				work = row.workHint
			}
			if row.size != "" && padding >= len(row.size)+4 && work == nil && openHint == nil {
				name.Content = trimmed
				line.Spans = append(line.Spans, tui.StyledSpan("  · "+row.size, look.role(clistyle.RoleMuted)))
			}
			if openHint != nil || work != nil {
				name.Content = trimmed
				if work != nil {
					line.Spans = append(line.Spans, tui.RawSpan(" "))
					line.Spans = append(line.Spans, work.Spans...)
					padding -= work.Width() + 1
				}
				if openHint != nil {
					if padding > 0 {
						line.Spans = append(line.Spans, tui.RawSpan(strings.Repeat(" ", padding)))
					}
					line.Spans = append(line.Spans, openHint.Spans...)
					line.Spans = append(line.Spans, tui.RawSpan(" "))
				}
			}
		}
		tui.PaintLeft(buffer, cell, highlightLine(line, row.query))
	}
	switch {
	case row.selected && !row.inConversation:
		look.tintRow(buffer, area, look.wash(clistyle.RoleAccent, 28))
	case row.source.Target.Kind == TargetSquad && !row.selected:
		look.tintRow(buffer, area, look.wash(clistyle.RoleAccent, 7))
	}
	return painted
}

// highlightLine bolds query matches in each span (search_field::highlight).
// The fitted-name intersection joins with search-in-progress scenes.
func highlightLine(line tui.Line, query string) tui.Line {
	var spans []tui.Span
	needle := strings.ToLower(query)
	for _, span := range line.Spans {
		text := sanitize(span.Content)
		if query == "" || !matchesQuery(text, query) {
			spans = append(spans, tui.StyledSpan(text, span.Style))
			continue
		}
		plain, consumed := 0, 0
		for start := range text {
			if start < consumed || !strings.HasPrefix(strings.ToLower(text[start:]), needle) {
				continue
			}
			if plain < start {
				spans = append(spans, tui.StyledSpan(text[plain:start], span.Style))
			}
			end, folded := start, ""
			for offset, r := range text[start:] {
				folded += strings.ToLower(string(r))
				end = start + offset + utf8.RuneLen(r)
				if len(folded) >= len(needle) {
					break
				}
			}
			spans = append(spans, tui.StyledSpan(text[start:end], span.Style.WithModifier(tui.ModifierBold)))
			consumed, plain = end, end
		}
		if plain < len(text) {
			spans = append(spans, tui.StyledSpan(text[plain:], span.Style))
		}
	}
	return tui.Line{Spans: spans, Style: line.Style}
}

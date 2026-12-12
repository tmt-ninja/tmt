package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The in-place search field (board/search_field.rs) and the list's
// controls rule (board/workspace/render.rs controls_rule). The editor is
// the query with its caret at the end until the board editor is wired.

func paintSearchField(buffer *tui.Buffer, area tui.Rect, query string, editing bool, key string, look Look, count *string) *tui.Rect {
	style := look.role(clistyle.RoleText).Patch(look.role(clistyle.RoleTrack))
	var cap *tui.Span
	if key != "" {
		span := keycapSpan(key, false, look)
		if span.Width()+2 <= int(area.Width) {
			cap = &span
		}
	}
	prefix := 1
	if cap != nil {
		prefix += cap.Width() + 1
	}
	committed := query != "" && !editing
	var clear *tui.Rect
	suffix := ""
	if committed && int(area.Width) >= prefix+5 {
		rect := tui.NewRect(area.Right()-2, area.Y, 1, min(area.Height, 1))
		clear = &rect
		counted := ""
		if count != nil {
			counted = *count
		}
		suffix = "  " + counted + "  × "
		if clistyle.DisplayWidth(suffix)+prefix >= int(area.Width) {
			suffix = "  × "
		}
	}
	value := query
	if query == "" && !editing {
		value = "Search"
	}
	value = sanitize(value)
	available := max(int(area.Width)-(prefix+clistyle.DisplayWidth(suffix)), 0)
	spans := []tui.Span{tui.StyledSpan(" ", style)}
	if cap != nil {
		spans = append(spans, *cap, tui.StyledSpan(" ", style))
	}
	if editing && available > 0 {
		room := available - 1 // Caret.
		runes := []rune(value)
		clipped := clistyle.DisplayWidth(value) > room
		limit := room
		if clipped {
			limit--
		}
		start, width := len(runes), 0
		for start > 0 {
			cell := clistyle.DisplayWidth(string(runes[start-1]))
			if width+cell > limit {
				break
			}
			start--
			width += cell
		}
		if clipped {
			spans = append(spans, tui.StyledSpan("…", style))
		}
		spans = append(spans, tui.StyledSpan(string(runes[start:]), style), tui.StyledSpan("▏", style))
	} else {
		spans = append(spans, tui.StyledSpan(fit(value, available), style))
	}
	used := func() int {
		total := 0
		for _, span := range spans {
			total += span.Width()
		}
		return total
	}
	if suffix != "" {
		spans = append(spans, tui.StyledSpan(strings.Repeat(" ", max(int(area.Width)-(used()+clistyle.DisplayWidth(suffix)), 0)), style), tui.StyledSpan(suffix, style))
	}
	spans = append(spans, tui.StyledSpan(strings.Repeat(" ", max(int(area.Width)-used(), 0)), style))
	line := tui.LineFromSpans(spans...)
	line.Style = style
	tui.PaintLeft(buffer, area, line)
	return clear
}

// paintControlsRule is the list's section rule with its title and search.
func (a *boardApp) paintControlsRule(buffer *tui.Buffer, area tui.Rect) {
	if area.IsEmpty() {
		return
	}
	role := clistyle.RoleDim
	if a.focused() == PaneRows {
		role = clistyle.RoleMuted
	}
	tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), tui.StyledLine(strings.Repeat("─", int(area.Width)), a.role(role)))
	inside := tui.NewRect(area.X+min(2, area.Width), area.Y, satSub16(area.Width, 2), 1)
	var count *string
	if snapshot := a.snapshot(); snapshot != nil && a.workspace.Query != "" && !a.searching {
		matched, total := 0, 0
		for _, row := range a.rows() {
			if matchesQuery(row.Title, a.workspace.Query) {
				total++
				if a.workspace.Selected != nil && row.Target == *a.workspace.Selected {
					matched = total
				}
			}
		}
		mark := ""
		if snapshot.Roster.Observation != ObservationComplete {
			mark = "~"
		}
		text := mark + strconv.Itoa(matched) + " of " + mark + strconv.Itoa(total)
		count = &text
	}
	titleWidth := min(inside.Width, 8)
	tui.PaintLeft(buffer, tui.NewRect(inside.X, inside.Y, titleWidth, inside.Height), tui.StyledLine(" Squads ", a.role(clistyle.RoleText)))
	if searchWidth := min(satSub16(inside.Width, titleWidth+2), 34); searchWidth > 0 {
		search := tui.NewRect(inside.Right()-1-searchWidth, inside.Y, searchWidth, min(inside.Height, 1))
		paintSearchField(buffer, search, a.workspace.Query, a.searching, a.uiKey("Search", "/"), a.look, count)
	}
}

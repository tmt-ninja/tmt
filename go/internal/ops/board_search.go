package ops

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Search owns the keyboard until Enter commits or Escape clears it. The
// workspace query is the projection used for row filtering and view hints.
func (a *boardApp) searchKey(key tui.KeyEvent) {
	switch key.Code.Kind {
	case tui.KeyEsc:
		a.searchEditor.Clear()
		a.searching = false
	case tui.KeyEnter:
		a.searching = false
	case tui.KeyUp:
		a.workspaceSelect(a.selectedIndex() - 1)
		return
	case tui.KeyDown:
		a.workspaceSelect(a.selectedIndex() + 1)
		return
	default:
		if key.Code.Kind == tui.KeyBackspace && key.Modifiers == 0 && a.searchEditor.IsEmpty() {
			a.searching = false
		} else {
			a.searchEditor.Key(key, 0xffff, searchMaxBytes)
		}
	}
	a.applySearch()
}

func (a *boardApp) searchPaste(text string) {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, sanitize(text))
	if !a.searchEditor.Insert(text, searchMaxBytes) {
		a.say("Search exceeds 4,096 bytes; query unchanged.")
		return
	}
	a.applySearch()
}

func (a *boardApp) applySearch() {
	query := a.searchEditor.String()
	if a.workspace.Query == query {
		return
	}
	a.workspace.Query = query
	if a.tab != TabAgents {
		return
	}
	if query == "" {
		a.searchPreviewTab = nil
		if selected := a.workspace.Selected; selected != nil {
			a.revealWorkspaceTarget(*selected)
		}
		return
	}
	if a.searchPreviewTab == nil && a.workspace.Selected != nil {
		a.searchPreviewTab = ptr(a.tab)
	}
	a.selectSearchMatch(a.rows())
}

func (a *boardApp) selectSearchMatch(rows []OpsTreeRow) {
	for i, row := range rows {
		if matchesQuery(row.Title, a.workspace.Query) {
			a.workspaceSelect(i)
			break
		}
	}
}

func paintSearchField(buffer *tui.Buffer, area tui.Rect, query string, editor *tui.Editor, key string, look Look, count *string) *tui.Rect {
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
	editing := editor != nil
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
		layout := editor.Layout(0xffff)
		cells := (*layout.Lines)[0].Cells
		selected := editor.Selection()
		appendCell := func(cell tui.EditorCell) {
			ink := style
			if cell.Source.Start < selected.End && cell.Source.End > selected.Start {
				ink = style.WithModifier(tui.ModifierReversed)
			}
			spans = append(spans, tui.StyledSpan(cell.Text, ink))
		}
		room := available - 1
		cursor := layout.Cursor[1]
		end := 0
		for end < len(cells) && cells[end].Source.End <= editor.Cursor() {
			end++
		}
		if cursor > room && room > 0 {
			spans = append(spans, tui.StyledSpan("…", style))
			room--
		}
		start := end
		for start > 0 && cells[start-1].Width <= room {
			start--
			room -= cells[start].Width
		}
		for _, cell := range cells[start:end] {
			appendCell(cell)
		}
		spans = append(spans, tui.StyledSpan("▏", style))
		for _, cell := range cells[end:] {
			if cell.Width > room {
				break
			}
			appendCell(cell)
			room -= cell.Width
		}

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
	titleWidth := min(inside.Width, 8)
	tui.PaintLeft(buffer, tui.NewRect(inside.X, inside.Y, titleWidth, inside.Height), tui.StyledLine(" Squads ", a.role(clistyle.RoleText)))
	if width := min(satSub16(inside.Width, titleWidth+2), 34); width > 0 {
		a.paintListSearch(buffer, tui.NewRect(inside.Right()-1-width, inside.Y, width, 1))
	}
}

// paintFilterFooter shows the filter at the left of the key line when the
// frame drew no search field, and returns the rest of the line. Every Activity
// page uses it, so typing always shows its query and an applied filter stays
// in view; the field takes the same clicks as the one over the Agents list.
func (a *boardApp) paintFilterFooter(buffer *tui.Buffer, area tui.Rect) tui.Rect {
	if !a.searchHit.IsEmpty() || !a.searching && a.workspace.Query == "" || a.input != nil || a.modalOpen() || !a.searching && a.err != nil || area.IsEmpty() {
		return area
	}
	width := min(area.Width, max(area.Width/2, 12), 30)
	a.paintListSearch(buffer, tui.NewRect(area.X, area.Y, width, 1))
	taken := min(width+1, area.Width)
	area.X += taken
	area.Width -= taken
	return area
}

func (a *boardApp) paintListSearch(buffer *tui.Buffer, search tui.Rect) {
	var count *string
	if snapshot := a.snapshot(); snapshot != nil && a.tab == TabAgents && a.workspace.Query != "" && !a.searching {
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
	var editor *tui.Editor
	if a.searching {
		editor = &a.searchEditor
	}
	a.searchHit = search
	key := a.uiKey("Search", "/")
	if a.tab == TabActivity && a.orch.section == sectionMatrix && key == "/" {
		// Routes keeps / for its squad.
		key = ""
	}
	if clear := paintSearchField(buffer, search, a.workspace.Query, editor, key, a.look, count); clear != nil {
		a.searchClear = *clear
	}
	if !a.modalOpen() && !a.searching && a.toolbarHover == search {
		buffer.SetStyle(search, a.look.keycap(true).WithModifier(tui.ModifierUnderlined))
	}
}

// The live dashboard leaves only a single Usage line. Share that row with
// the list's search field, keeping a fixed gap between independent controls.
func (a *boardApp) paintListToolbar(buffer *tui.Buffer, area tui.Rect) {
	key := a.uiKey("Search", "/")
	// Leave room for the committed query, match count and clear button.
	searchWidth := min(max(satSub16(area.Width, 42), 12), 30)
	idle := !a.searching && a.workspace.Query == ""
	if idle {
		searchWidth = min(searchWidth, uint16(10+clistyle.DisplayWidth(key)))
	}
	search := tui.NewRect(area.Right()-searchWidth, area.Y, searchWidth, 1)
	area.Width -= searchWidth + 2
	a.renderUsagePanel(buffer, area, a.nowMS)
	if idle {
		a.searchHit = search
		tui.PaintRight(buffer, search, tui.LineFromSpans(
			tui.StyledSpan(key, a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)),
			tui.StyledSpan(" Search ", a.role(clistyle.RoleText))))
		if !a.modalOpen() && a.toolbarHover == search {
			buffer.SetStyle(search, a.look.keycap(true).WithModifier(tui.ModifierUnderlined))
		}
		return
	}
	a.paintListSearch(buffer, search)
}

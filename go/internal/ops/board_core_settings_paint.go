package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const (
	coreSettingsTitle  = "TMT settings"
	coreSettingsWidth  = 84
	coreSettingsHeight = 34
)

// coreDetailLines is the fixed room for the focused setting below the list,
// so that moving, saving and errors never shift the rows.
func coreDetailLines(height uint16) uint16 {
	switch {
	case height >= 12:
		return 4
	}
	return 2
}

func (a *boardApp) renderCoreSettings(buffer *tui.Buffer, body tui.Rect) {
	p := a.coreSettings
	if p == nil {
		return
	}
	dialog := tui.Dialog{Title: coreSettingsTitle, Kind: tui.DialogList, Placement: tui.PlacementCenter}
	if body.Height < 24 {
		// A short terminal gives the list its margins.
		dialog.Placement = tui.PlacementBody
		if body.Width > coreSettingsWidth {
			body = tui.NewRect(body.X+(body.Width-coreSettingsWidth)/2, body.Y, coreSettingsWidth, body.Height)
		}
	}
	areas := dialog.Areas(body, [2]uint16{coreSettingsWidth, coreSettingsHeight}, true)
	var state tui.DialogState
	dialog.Paint(areas, &state, buffer, tui.DialogLook{Theme: a.look.Theme, Depth: a.look.Depth, Active: true})
	card := areas
	card.Position = tui.Rect{}
	a.frameDialogCard(buffer, card, false)
	p.outer, p.hits, p.findArea = areas.Outer, nil, tui.Rect{}
	content := areas.Content
	if content.Height < 4 || content.Width < 24 {
		tui.PaintLeft(buffer, content, tui.StyledLine("Make the terminal larger to see the settings.", a.role(clistyle.RoleMuted)))
		return
	}
	content.Height++ // the row Modal keeps for a scroll position
	a.paintCoreHints(buffer, areas.Status)
	if p.catalog == nil {
		text, role := "Loading settings…", clistyle.RoleMuted
		if p.failure != "" {
			text, role = "✕ "+p.failure, clistyle.RoleBlocked
		}
		a.paintCoreText(buffer, content, text, role)
		return
	}
	a.paintCoreFind(buffer, tui.NewRect(content.X, content.Y, content.Width, 1))
	detail := coreDetailLines(content.Height)
	list := tui.NewRect(content.X, content.Y+2, content.Width, content.Height-2-detail-1)
	rule := tui.NewRect(content.X, list.Bottom(), content.Width, 1)
	a.paintCoreList(buffer, list)
	tui.PaintLeft(buffer, rule, tui.StyledLine(strings.Repeat("─", int(rule.Width)), a.role(clistyle.RoleDim)))
	if position, ok := p.scroll.OverflowPosition(); ok {
		tui.PaintRight(buffer, rule, tui.StyledLine(" "+position, a.role(clistyle.RoleDim)))
	}
	a.paintCoreDetail(buffer, tui.NewRect(content.X, rule.Bottom(), content.Width, detail))
}

func (a *boardApp) paintCoreText(buffer *tui.Buffer, area tui.Rect, text string, role clistyle.Role) uint16 {
	lines := tui.TextLines(text, area.Width, tui.WrapFlow())
	for i, line := range lines {
		if i >= int(area.Height) {
			return area.Height
		}
		if i == int(area.Height)-1 && i < len(lines)-1 {
			line = tui.FitLine(line+" "+lines[i+1], area.Width, tui.TruncateFlow(), clistyle.AlignLeft)
		}
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y+uint16(i), area.Width, 1), tui.StyledLine(line, a.role(role)))
	}
	return uint16(len(lines))
}

func (a *boardApp) paintCoreFind(buffer *tui.Buffer, area tui.Rect) {
	p := a.coreSettings
	p.findArea = area
	tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y, 3, 1), tui.StyledLine(" / ", a.look.keycap(p.finding)))
	field := tui.NewRect(area.X+4, area.Y, area.Width-4, 1)
	if p.find == nil {
		tui.PaintLeft(buffer, field, tui.StyledLine("Find a setting", a.role(clistyle.RoleDim)))
		return
	}
	layout := trimCaretWrap(p.find.Layout(field.Width), field.Width)
	caret := layout.Paint(buffer, field, layout.Reveal(0, 1), p.find.Selection(), a.role(clistyle.RoleText), a.look.selection())
	if p.finding && caret != nil {
		a.inputCaret = caret
	}
}

// coreColumns is the width of the names; values start behind it.
func coreColumns(width uint16) uint16 {
	if width >= 62 {
		return min(34, max(31, width*2/5)) // the longest name in whole
	}
	return max(20, width*2/5)
}

func (a *boardApp) paintCoreList(buffer *tui.Buffer, area tui.Rect) {
	p := a.coreSettings
	p.rows = p.layout()
	focused := -1
	open := tui.LineRange{Start: -1}
	for i, row := range p.rows {
		if row.stop() == p.selected && row.stop() != "" {
			focused = i
		}
		if p.open != "" && row.setting != nil && row.setting.key == p.open {
			if open.Start < 0 {
				open.Start = i
			}
			open.End = i + 1
		}
	}
	reveal := tui.LineRange{Start: focused, End: focused + 1}
	switch {
	case p.open != "" && p.field == nil && focused >= 0:
		reveal = tui.LineRange{Start: focused + 1 + p.offer, End: focused + 2 + p.offer}
		if open.Len() <= int(area.Height) {
			reveal = open
		}
	case p.open != "" && focused >= 0:
		reveal = open
	case focused > 0 && p.rows[focused-1].kind == coreRowHeading:
		reveal.Start-- // the first setting shows its group
	}
	if focused < 0 {
		p.scroll.Update(area, len(p.rows), nil)
	} else {
		p.scroll.Update(area, len(p.rows), &reveal)
	}
	if len(p.rows) == 0 {
		tui.PaintLeft(buffer, area, tui.StyledLine("No setting matches. Esc clears the search.", a.role(clistyle.RoleMuted)))
		return
	}
	for i := p.scroll.Offset(); i < len(p.rows) && i-p.scroll.Offset() < int(area.Height); i++ {
		line := tui.NewRect(area.X, area.Y+uint16(i-p.scroll.Offset()), area.Width, 1)
		a.paintCoreRow(buffer, line, p.rows[i], i == focused)
	}
}

func (a *boardApp) paintCoreRow(buffer *tui.Buffer, line tui.Rect, row coreRow, focused bool) {
	p := a.coreSettings
	names := coreColumns(line.Width)
	name := tui.NewRect(line.X+2, line.Y, names-3, 1)
	value := tui.NewRect(line.X+names, line.Y, line.Width-names, 1)
	put := func(area tui.Rect, text string, style tui.Style) uint16 {
		text = tui.FitLine(singleLine(text), area.Width, tui.TruncateFlow(), clistyle.AlignLeft)
		text = strings.TrimRight(text, " ")
		tui.PaintLeft(buffer, area, tui.StyledLine(text, style))
		return uint16(clistyle.DisplayWidth(text))
	}
	after := func(area tui.Rect, used uint16) tui.Rect {
		used = min(used, area.Width)
		return tui.NewRect(area.X+used, area.Y, area.Width-used, 1)
	}
	switch row.kind {
	case coreRowGap:
		return
	case coreRowHeading:
		put(line, row.text, a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold))
		return
	case coreRowFold:
		mark := "▸ "
		if p.advanced {
			mark = "▾ "
		}
		put(line, mark+row.text, a.role(clistyle.RoleMuted).WithModifier(tui.ModifierBold))
	case coreRowSetting:
		a.paintCoreSetting(row.setting, name, value, put, after)
	case coreRowOffer:
		offer := row.setting.offers()[row.offer]
		mark, style := "  ", a.role(clistyle.RoleText)
		if row.setting.problem == "" && coreArgument(offer.value) == coreArgument(row.setting.value) {
			mark = "✓ "
		}
		used := put(value, mark+offer.label, style)
		if coreArgument(offer.value) == coreArgument(row.setting.fallback) {
			put(after(value, used), "  default", a.role(clistyle.RoleDim))
		}
		focused = row.offer == p.offer
		line = tui.NewRect(value.X-1, line.Y, value.Width+1, 1)
	case coreRowOther:
		put(value, "  "+row.text, a.role(clistyle.RoleText))
		focused = row.offer == p.offer
		line = tui.NewRect(value.X-1, line.Y, value.Width+1, 1)
	case coreRowField:
		a.paintCoreField(buffer, row.setting, value, put)
		return
	}
	p.hits = append(p.hits, coreHit{line, value, row})
	if !focused {
		return
	}
	if row.kind == coreRowSetting && p.open != "" {
		// The choice below has the focus; its setting stays readable.
		buffer.SetStyle(name, tui.NewStyle().WithModifier(tui.ModifierBold))
		return
	}
	if row.kind == coreRowSetting {
		tui.PaintLeft(buffer, tui.NewRect(line.X, line.Y, 1, 1), tui.StyledLine("›", a.role(clistyle.RoleText)))
	}
	buffer.SetStyle(line, a.look.selection())
	if row.kind == coreRowSetting || row.kind == coreRowFold {
		buffer.SetStyle(name, tui.NewStyle().WithModifier(tui.ModifierBold))
	}
}

func (a *boardApp) paintCoreSetting(setting *coreSetting, name, value tui.Rect,
	put func(tui.Rect, string, tui.Style) uint16, after func(tui.Rect, uint16) tui.Rect,
) {
	p := a.coreSettings
	ink := clistyle.RoleText
	if setting.inactive != "" || !setting.editable {
		ink = clistyle.RoleDim
	}
	put(name, setting.title, a.role(ink))
	text, style := setting.valueLabel, a.role(ink)
	switch {
	case p.saving == setting.key:
		put(value, "Saving…", a.role(clistyle.RoleMuted))
		return
	case setting.problem != "":
		put(value, "✕ Invalid value", a.role(clistyle.RoleBlocked))
		return
	case setting.kind == "switch" && setting.on():
		text = "✓ " + text
		if ink == clistyle.RoleText {
			style = a.role(clistyle.RoleWorking)
		}
	case setting.kind == "switch":
		text, style = "○ "+text, a.role(clistyle.RoleDim)
	}
	used := put(value, text, style)
	note := ""
	switch {
	case p.saved == setting.key:
		put(after(value, used), "  ✓ Saved", a.role(clistyle.RoleWorking))
		return
	case setting.changed:
		note = "  default " + setting.fallbackLabel
	}
	if draft, drafted := p.drafts[setting.key]; drafted {
		note = "  “" + strings.TrimSpace(draft) + "” is not saved"
	}
	put(after(value, used), note, a.role(clistyle.RoleDim))
}

func (a *boardApp) paintCoreField(buffer *tui.Buffer, setting *coreSetting, value tui.Rect, put func(tui.Rect, string, tui.Style) uint16) {
	p := a.coreSettings
	width := value.Width
	if setting.kind == "number" {
		width = min(14, value.Width)
	}
	field := tui.NewRect(value.X, value.Y, width, 1)
	layout := trimCaretWrap(p.field.Layout(field.Width), field.Width)
	buffer.SetStyle(field, tui.ScreenFill(a.look.Theme, clistyle.RoleTrack, a.look.Depth, tui.FillSolid))
	caret := layout.Paint(buffer, field, layout.Reveal(0, 1), p.field.Selection(), a.role(clistyle.RoleText), a.look.selection())
	a.formFocus(buffer, field, field)
	if caret != nil {
		a.inputCaret = caret
	}
	if setting.kind == "number" && value.Width > width+1 {
		put(tui.NewRect(field.Right()+1, value.Y, value.Width-width-1, 1), setting.limits(), a.role(clistyle.RoleDim))
	}
	p.hits = append(p.hits, coreHit{field, field, coreRow{kind: coreRowField, setting: setting}})
}

// coreStatus is the one line that matters most about the focused setting.
func (p *coreSettings) coreStatus(setting *coreSetting) (string, clistyle.Role) {
	switch {
	case p.problem != "":
		return "✕ " + p.problem, clistyle.RoleBlocked
	case p.open == "" && p.drafts[setting.key] != "":
		return "“" + strings.TrimSpace(p.drafts[setting.key]) + "” is not saved. Enter goes on with it, Delete drops it.", clistyle.RoleWaiting
	case setting.problem != "":
		return "✕ " + setting.problem + " Choose a value to repair it.", clistyle.RoleBlocked
	case setting.folderLabel != "":
		return "This folder has its own value: " + setting.folderLabel + ". To drop it, run tmt config rm " + setting.key + " here.", clistyle.RoleWaiting
	case !setting.editable && setting.command != "":
		return setting.reason + " Run " + setting.command, clistyle.RoleMuted
	case !setting.editable:
		return setting.reason + " Its name there is " + setting.filePath + ".", clistyle.RoleMuted
	case setting.inactive != "":
		return setting.inactive, clistyle.RoleWaiting
	case setting.caution != "":
		if p.field != nil {
			return setting.caution, clistyle.RoleWaiting
		}
		return setting.caution, clistyle.RoleMuted
	}
	return "", clistyle.RoleMuted
}

func (a *boardApp) paintCoreDetail(buffer *tui.Buffer, area tui.Rect) {
	p := a.coreSettings
	setting := p.catalog.setting(p.selected)
	if setting == nil {
		if p.selected == advancedRow {
			a.paintCoreText(buffer, area, "Settings that few people need to change.", clistyle.RoleMuted)
		}
		return
	}
	status, role := p.coreStatus(setting)
	used := uint16(0)
	rest := func() tui.Rect { return tui.NewRect(area.X, area.Y+used, area.Width, area.Height-used) }
	if area.Height < 4 && status != "" {
		a.paintCoreText(buffer, area, status, role)
		return
	}
	used += a.paintCoreText(buffer, rest(), setting.summary, clistyle.RoleText)
	if role != clistyle.RoleMuted && used < area.Height {
		// What needs attention comes before what is always true.
		used += a.paintCoreText(buffer, rest(), status, role)
		status = ""
	}
	if used < area.Height && setting.editable {
		used += a.paintCoreText(buffer, rest(), "Default "+setting.fallbackLabel+" · Takes effect: "+lowerFirst(setting.applies), clistyle.RoleMuted)
	}
	if used < area.Height && status != "" {
		used += a.paintCoreText(buffer, rest(), status, role)
	}
	// The path is shown whole or not at all; Enter copies it either way.
	if !setting.editable && setting.command == "" && used < area.Height && clistyle.DisplayWidth(p.catalog.path) <= int(area.Width) {
		a.paintCoreText(buffer, rest(), p.catalog.path, clistyle.RoleMuted)
	}
}

func lowerFirst(text string) string {
	if text == "" {
		return ""
	}
	return strings.ToLower(text[:1]) + text[1:]
}

func (a *boardApp) paintCoreHints(buffer *tui.Buffer, area tui.Rect) {
	p := a.coreSettings
	setting := p.catalog.setting(p.selected)
	hints := "↑↓ move · Esc close"
	switch {
	case p.catalog == nil && p.failure != "":
		hints = "r try again · Esc close"
	case p.catalog == nil:
		hints = "Esc close"
	case p.field != nil && setting != nil && setting.kind == "text":
		hints = "Enter save · empty for the default · Esc back"
	case p.field != nil:
		hints = "Enter save · Esc back"
	case p.open != "":
		hints = "↑↓ choose · Enter save · Esc back"
	case p.finding:
		hints = "↑↓ move · Enter done · Esc clear"
	case p.selected == advancedRow && p.advanced:
		hints = "↑↓ move · Enter fold · / find · Esc close"
	case p.selected == advancedRow:
		hints = "↑↓ move · Enter show · / find · Esc close"
	case setting == nil:
	case p.drafts[setting.key] != "":
		hints = "↑↓ move · Enter go on · Delete drop it · Esc close"
	case !setting.editable && setting.command != "":
		hints = "↑↓ move · Enter copy the command · / find · Esc close"
	case !setting.editable:
		hints = "↑↓ move · Enter copy the file path · / find · Esc close"
	case setting.kind == "switch" && setting.problem == "":
		hints = "↑↓ move · Space turn on or off · / find · Esc close"
	case setting.resets():
		hints = "↑↓ move · Enter change · Delete back to default · / find · Esc close"
	default:
		hints = "↑↓ move · Enter change · / find · Esc close"
	}
	tui.PaintLeft(buffer, area, tui.StyledLine(tui.FitFooter(hints, " · ", int(area.Width)), a.role(clistyle.RoleMuted)))
}

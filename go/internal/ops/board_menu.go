package ops

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's action menu (app.menu drawn on menu_surface.rs's Actions
// presentation): a titled list of keyed entries, centred or anchored under
// a control, with semantic leading chips. Choosing and keys join with the
// input port; the menu's builders hold the entries.

const (
	menuFile   = "squad.menu.xml"
	menuFooter = "Enter runs · Esc closes"
)

// menuChoiceKind names what an entry does where drawing depends on it.
type menuChoiceKind int

const (
	choiceAction menuChoiceKind = iota
	choiceRule
	choiceHeading
	choiceUnavailable
	choiceInfo
	choiceLinkCopy
	choiceLinkOpen
	choiceLinkShow
	choiceCommandShow
	choiceFileCopy
	choiceFileShow
	choiceCommandCopy
	choiceLinkNote
)

type menuChip struct {
	glyph string
	role  clistyle.Role
}

type boardMenuEntry struct {
	discover  func(*boardApp)
	manage    *managementChoice
	window    *ActivityWindow
	each      *chartEachSetting
	flowView  *flowView
	chip      *menuChip
	separator bool
	key       string
	label     string
	kind      menuChoiceKind
	// id names the choice for the input port.
	id        string
	rowAction *rowAction
	work      *workReference
}

type boardMenu struct {
	attention  *attentionPanel
	choiceHint string
	find       *menuFind
	hovered    tui.Rect
	discovery  bool
	title      string
	entries    []boardMenuEntry
	selected   int
	anchor     *tui.Rect
	surface    *menuSurface
}

type menuSurface struct {
	template      *tui.SurfaceTemplate[struct{}]
	rows          []tui.ListRow
	state         *pickerState
	footer        *string
	compactFooter string
	heading       int
	link          bool
	leadingChips  bool
}

func menuRowID(index int) string { return "entry-" + strconv.Itoa(index) }

func newMenuSurface(title string, entries []boardMenuEntry, anchored bool) *menuSurface {
	return buildMenuSurface(title, entries, anchored, false, "")
}

func buildMenuSurface(title string, entries []boardMenuEntry, anchored, filtered bool, choiceHint string) *menuSurface {
	height := len(entries) + 4
	querySlot := ""
	width := 48
	if filtered {
		width, height = 58, 17
		querySlot = `<tmt-text slot="query" bind="$.query" token="text"/>`
	}
	if title == liveWindowMenu || title == flowViewMenu {
		width = 26
	}
	placement := "center"
	if anchored || filtered {
		placement = "body"
	}
	surface := &menuSurface{}
	for _, entry := range entries {
		surface.leadingChips = surface.leadingChips || entry.chip != nil
		switch entry.kind {
		case choiceLinkCopy, choiceLinkOpen, choiceLinkShow, choiceFileCopy, choiceFileShow:
			surface.link = true
		}
	}
	if len(entries) > 0 && entries[0].kind == choiceHeading {
		surface.heading = 1
	}
	if choiceHint != "" {
		surface.footer = &choiceHint
		width = 62
	} else if title == liveWindowMenu || title == flowViewMenu {
		footer := "Enter apply · Esc close"
		surface.footer = &footer
	} else if filtered && !strings.HasPrefix(title, "Targets  /") {
		footer := "Type to filter · ↑↓ choose · Enter · Esc back"
		surface.compactFooter = "↑↓ choose · Enter · Esc back"
		surface.footer = &footer
	} else if strings.HasPrefix(title, "Targets  /") {
		footer := "Type to filter · ↑↓ · Enter toggle · Esc done"
		surface.compactFooter = "↑↓ · Enter toggle · Esc done"
		surface.footer = &footer
	} else if strings.HasPrefix(title, "Hours  /") || strings.HasPrefix(title, "Delivery  /") || strings.HasPrefix(title, "New rule  /") {
		footer := "↑↓ move · Enter choose · Esc back"
		surface.compactFooter = "↑↓ · Enter choose · Esc back"
		surface.footer = &footer
	} else if strings.HasPrefix(title, "Status label") {
		footer := "↑↓ choose · Enter apply · Esc close"
		surface.compactFooter = "↑↓ · Enter apply · Esc close"
		surface.footer = &footer
	} else if title == "Terminal keys" {
		footer := "Enter changes a key · Esc closes"
		surface.footer = &footer
	} else if anchored {
		footer := menuFooter
		copies, shows := true, false
		for _, entry := range entries {
			copies = copies && (entry.kind == choiceLinkCopy || entry.kind == choiceFileCopy || entry.kind == choiceCommandCopy)
			shows = shows || entry.kind == choiceCommandShow
		}
		switch {
		case copies:
			footer = "Enter copies · Esc back"
		case shows:
			footer = "⏎ opens Run · Esc closes"
		}
		surface.footer = &footer
	}
	cursorWidth := 1
	if surface.footer != nil {
		cursorWidth = 2
	}
	// The widest key; a list without keys gives them no column.
	keyWidth := 1
	for index, entry := range entries {
		if index == 0 {
			keyWidth = 0
		}
		keyWidth = max(keyWidth, clistyle.DisplayWidth(entry.key))
	}
	escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;").Replace(clistyle.Escape(title))
	if strings.TrimSpace(escaped) == "" {
		escaped = "actions"
	}
	keyRole := "accent"
	if anchored {
		keyRole = "text"
	}
	headingNode := ""
	if surface.heading == 1 {
		headingNode = `<tmt-text id="heading" bind="$.heading" token="muted"/>`
	}
	row := fmt.Sprintf(`<tmt-row class="flex-row gap-0"><tmt-cell bind="row.key" class="w-%d shrink-0" token="%s"/><tmt-cell bind="row.cursor" class="w-%d shrink-0" token="text"/><tmt-cell bind="row.label" class="truncate"/></tmt-row>`, keyWidth, keyRole, cursorWidth)
	if surface.leadingChips {
		row = `<tmt-row class="flex-row gap-0"><tmt-cell bind="row.cursor" class="w-2 shrink-0" token="text"/><tmt-cell bind="row.key" class="w-2 shrink-0" token="accent"/><tmt-cell bind="row.label" class="truncate"/></tmt-row>`
	}
	markup := fmt.Sprintf(`<tmt-view version="1"><tmt-modal id="action-menu" title="%s" placement="%s" class="w-%d h-%d"><tmt-scroll id="body">%s<tmt-list id="choices" bind="$.rows" empty="(no actions)">%s</tmt-list></tmt-scroll>%s<tmt-text slot="footer" bind="$.footer" token="muted"/></tmt-modal></tmt-view>`,
		escaped, placement, width, height, headingNode, row, querySlot)
	var scene []string
	if surface.heading == 1 {
		scene = []string{"heading"}
	}
	surface.template = compilePicker(menuFile, markup, pickerSchema([]string{"key", "cursor", "label"}, scene))
	for index := surface.heading; index < len(entries); index++ {
		kind := entries[index].kind
		surface.rows = append(surface.rows, tui.ListRow{ID: menuRowID(index), Disabled: kind == choiceRule || kind == choiceHeading || kind == choiceInfo})
	}
	surface.state = newPickerState(surface.rows)
	return surface
}

func (s *menuSurface) render(entries []boardMenuEntry, selected int, buffer *tui.Buffer, look Look, body tui.Rect) {
	id := menuRowID(selected)
	if current, ok := s.state.list.Selected(); !ok || current != id {
		s.state.list.Select(id)
	}
	current, _ := s.state.list.Selected()
	rows := []any{}
	for index := s.heading; index < len(entries); index++ {
		entry, row := entries[index], s.rows[index-s.heading]
		label := entry.label
		switch {
		case entry.separator:
			label = strings.Repeat("─", int(satSub16(body.Width, 8)))
		case s.leadingChips:
			label = "    " + entry.label
		}
		cursor := ""
		if current == row.ID {
			cursor = "›"
		}
		rows = append(rows, map[string]any{"id": row.ID, "disabled": entry.kind == choiceUnavailable || entry.kind == choiceInfo || entry.kind == choiceHeading || entry.separator,
			"key": entry.key, "cursor": cursor, "label": label})
	}
	footer := menuFooter
	if s.footer != nil {
		footer = *s.footer
	}
	if s.compactFooter != "" && clistyle.DisplayWidth(footer) > int(satSub16(body.Width, 4)) {
		footer = s.compactFooter
	}
	value := map[string]any{"rows": rows, "query": "", "footer": footer, "status": "", "notes": []any{}}
	if s.heading == 1 {
		value["heading"] = entries[0].label
	}
	s.state.render(menuFile, s.template, value, buffer, look, body)
	frame := s.state.frame
	if frame == nil || frame.List == nil {
		return
	}
	// The position line says nothing while every row is in view.
	if s.link && len(frame.List.Geometry) >= len(s.rows) {
		area := frame.Areas.Position
		for y := area.Y; y < area.Bottom(); y++ {
			for x := area.X; x < area.Right(); x++ {
				if cell := buffer.At(x, y); cell != nil {
					cell.SetSymbol(" ")
				}
			}
		}
	}
	if !s.leadingChips {
		return
	}
	for _, row := range frame.List.Geometry {
		index, err := strconv.Atoi(strings.TrimPrefix(row.ID, "entry-"))
		if err != nil || index >= len(entries) || entries[index].chip == nil {
			continue
		}
		area := tui.NewRect(satAdd16(row.Visible.X, 4), row.Visible.Y, 3, 1)
		if area.Intersect(row.Visible) != area || area.Intersect(frame.List.Viewport) != area {
			continue
		}
		chip := entries[index].chip
		tui.PaintLeft(buffer, area, tui.LineFromSpans(roleChip(chip.glyph, chip.role, look)))
	}
}

// renderMenu draws the open menu, anchored under its control or centred.
func (a *boardApp) renderMenu(buffer *tui.Buffer, body tui.Rect) {
	menu := a.menu
	if menu == nil {
		return
	}
	if menu.anchor != nil {
		screen := body
		dropdown := menu.title == liveWindowMenu || menu.title == flowViewMenu
		if menu.title == "Terminal keys" || dropdown {
			screen = buffer.Area
		}
		height := uint16(min(len(menu.entries)+4, 0xffff))
		area := menuArea(screen, *menu.anchor, height)
		if area == nil {
			// Keep the anchor for Esc from a full view and for a later resize.
			// Use the whole screen when neither side has room for the menu.
			screen = buffer.Area
			if screen.Height < 6 || screen.Width < 8 {
				a.menu = nil
				a.say("Enlarge the terminal to see the actions.")
				return
			}
			width := min(screen.Width, 48)
			if dropdown {
				width = min(width, 26)
			}
			height = min(height, screen.Height)
			center := tui.NewRect(screen.X+(screen.Width-width)/2, screen.Y+(screen.Height-height)/2, width, height)
			area = &center
		} else if dropdown {
			area.Width = min(area.Width, 26)
			area.X = min(menu.anchor.X, screen.Right()-area.Width)
		}
		body = *area
	}
	if menu.surface == nil {
		menu.surface = buildMenuSurface(menu.title, menu.entries, menu.anchor != nil, menu.find != nil, menu.choiceHint)
	}
	if menu.attention != nil {
		body = a.attentionLayout(buffer, body, menu)
	} else if menu.find != nil && menu.anchor == nil {
		// Keep the query at the same height as results narrow.
		body = (tui.Modal{Placement: tui.PlacementCenter}).Areas(body, [2]uint16{58, 17}, true, false).Outer
		body.Height = uint16(min(int(body.Height), len(menu.entries)+5))
	}
	menu.surface.render(menu.entries, menu.selected, buffer, a.look, body)
	if frame := menu.surface.state.frame; frame != nil && (menu.choiceHint != "" || menu.find != nil || menu.title == "Terminal keys" || strings.HasPrefix(menu.title, "Actions")) {
		a.frameDialogCard(buffer, tui.ModalAreas{Outer: frame.Areas.Outer}, false)
		if frame.List != nil {
			for _, row := range frame.List.Geometry {
				if !row.Visible.IsEmpty() && row.ID == menuRowID(menu.selected) {
					a.look.tintRow(buffer, row.Visible, a.look.wash(clistyle.RoleAccent, 28))
				}
			}
		}
	}
	if menu.find != nil {
		a.paintFindField(buffer, menu)
	}
	if !menu.hovered.IsEmpty() {
		buffer.SetStyle(menu.hovered.Intersect(body), a.look.selection().WithModifier(tui.ModifierBold|tui.ModifierUnderlined))
	}
	// The keys menu hangs from its chip on a wide screen.
	if anchor := menu.anchor; anchor != nil && menu.title == "Terminal keys" && buffer.Area.Width >= 100 && body.Y == anchor.Bottom() {
		x := min(max(anchor.X+anchor.Width/2, body.X+1), body.Right()-2)
		tui.PaintLeft(buffer, tui.NewRect(x, body.Y, 1, 1), tui.StyledLine("┴", a.look.role(clistyle.RoleDim)))
	}
}

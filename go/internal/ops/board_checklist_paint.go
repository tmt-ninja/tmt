package ops

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The checklist's paint: the Checklist page of the Agents right pane
// (board/conversation_checklist/page.rs) and the modal sheet elsewhere
// (board/conversation_checklist/surface.rs).

const (
	notesFile = "ops.conversation-checklist.xml"
	// notesLinkHitID is the hit id of a row's second line; notesTitleHitID
	// a row's title, which may hold bare web links of its own.
	notesLinkHitID  = "link"
	notesTitleHitID = "title"
	// notesMetaGap parts the link from `who · age` on the second line.
	notesMetaGap = "   "
)

type notesTemplate struct {
	key      string
	template *tui.SurfaceTemplate[struct{}]
}

// notesMarkup: each item takes two lines: the cursor, its mark and the
// whole title, then under the title `↗` and its whole link followed by
// `who · age`, or for a todo only who added it when.
func notesMarkup(title string, width uint16, formOnly bool) string {
	lines := "grid grid-cols-[1_1_1fr] gap-x-1 shrink-0"
	choices := ""
	if !formOnly {
		choices = `<tmt-list id="choices" bind="$.rows" empty="No items yet · n adds one"><tmt-row class="flex-col shrink-0"><tmt-row class="` + lines +
			`"><tmt-text bind="row.cursor"/><tmt-text bind="row.mark" token-bind="row.role"/><tmt-text id="` + notesTitleHitID +
			`" bind="row.title" token="text" wrap="true"/></tmt-row><tmt-row class="` + lines + `"><tmt-text/><tmt-text/><tmt-text id="` + notesLinkHitID +
			`" bind="row.link" token-bind="row.link_role" wrap="true"/></tmt-row></tmt-row></tmt-list>`
	}
	return fmt.Sprintf(`<tmt-view version="1"><tmt-modal id="notes" title="%s" placement="center" class="w-%d"><tmt-scroll id="body"><tmt-repeat each="$.notes" as="note"><tmt-text id-bind="note.id" bind="note.text" token-bind="note.role" class="truncate"/></tmt-repeat>%s</tmt-scroll><tmt-text slot="status" bind="$.status" token="waiting" wrap="true"/><tmt-text slot="footer" bind="$.footer" token="muted" class="truncate"/></tmt-modal></tmt-view>`,
		title, width, choices)
}

func notesSchema() tui.Schema {
	schema := pickerSchema([]string{"cursor", "mark", "link", "link_role", "title", "role"}, nil)
	note := tui.ObjectSchema(map[string]tui.Schema{"id": tui.StableIDSchema(), "text": tui.ScalarSchema(), "role": tui.ScalarSchema()})
	schema.Fields["notes"] = tui.CollectionSchema(note)
	return schema
}

// glyphCount is the glyphs a text paints, which wrapping keeps in order:
// every character but spaces.
func glyphCount(text string) int {
	count := 0
	for _, glyph := range text {
		if !unicode.IsSpace(glyph) {
			count++
		}
	}
	return count
}

// notesLinkText is a link row's `↗` and whole address, the part of its
// second line that opens the link.
func notesLinkText(row notesRow) string { return notesLinkMark + " " + singleLine(row.address) }

// withCaret is the field with a caret where the next character goes.
func withCaret(draft *notesDraft, field int) string {
	text := draft.text(field)
	at := min(draft.fields[field].Cursor(), len(text))
	for at > 0 && !utf8Boundary(text, at) {
		at--
	}
	return text[:at] + "▏" + text[at:]
}

func utf8Boundary(text string, at int) bool { return at == len(text) || text[at]&0xC0 != 0x80 }

// paintKind paints a seeded form's Kind chips.
func (c *notesController) paintKind(a *boardApp, buffer *tui.Buffer, draft *notesDraft, area tui.Rect, owned bool) {
	if draft.seed == nil {
		return
	}
	label := "  Kind   "
	if owned {
		label = "Kind  "
	}
	group := chipGroup{label: label}
	for index, choice := range []struct {
		label string
		kind  noteKind
	}{{"Todo", noteTodo}, {"Link", noteLink}} {
		group.choices = append(group.choices, chipChoice{id: fmt.Sprintf("kind-%d", index), actionable: true, text: " " + choice.label + " ", gap: " ",
			selected: draft.seed.kind == choice.kind, disabled: draft.sent(), cursor: draft.focus == 0 && draft.seed.kind == choice.kind})
	}
	for _, hit := range a.paintChips(buffer, area, []chipGroup{group}, a.role(clistyle.RoleMuted), owned) {
		kind := noteLink
		if hit.id == "kind-0" {
			kind = noteTodo
		}
		c.kindHits = append(c.kindHits, notesKindHit{hit.area, kind})
	}
}

// memberName is the held recipient's name, by the controller's frozen
// UUID, never the current cursor.
func (c *notesController) memberName(a *boardApp) string {
	name := ""
	if preview := a.notes.preview(c.key); preview != nil && preview.Current.Member != nil && preview.Current.Member.Name != nil {
		name = *preview.Current.Member.Name
	} else if c.key.member != "" {
		if snapshot := a.snapshot(); snapshot != nil {
			room := c.key.room
			if row := snapshot.Rows[memberTarget(&room, c.key.member)]; row != nil {
				name, _ = Str(Path(row, "name"))
			}
		}
	}
	switch {
	case name != "":
		return name
	case c.key.member == "":
		return "unavailable"
	}
	return "member " + firstChars(c.key.member, 8)
}

// render paints the modal sheet.
func (c *notesController) render(a *boardApp, buffer *tui.Buffer, look Look, body tui.Rect) {
	items := c.items(&a.notes, &a.clock)
	draft := a.notes.draft(c.key)
	summary, read := a.notes.summary(c.key)
	formOnly := draft != nil && draft.seed != nil
	member := singleLine(c.memberName(a))
	count := len(items)
	title := "Checklist · " + member
	switch {
	case formOnly:
		title = "Add to checklist · " + member
	case read && summary.counts != nil:
		noun := "items"
		if count == 1 {
			noun = "item"
		}
		title = fmt.Sprintf("Checklist · %s · %d %s", member, count, noun)
	}
	// The sheet asks for the whole board; the modal keeps its margin.
	width := max(body.Width, 1)
	key := fmt.Sprintf("%s/%d/%t", title, width, formOnly)
	if c.template == nil || c.template.key != key {
		escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;").Replace(clistyle.Escape(title))
		c.template = &notesTemplate{key, compilePicker(notesFile, notesMarkup(escaped, width, formOnly), notesSchema())}
		c.ui.scene, c.ui.frame = nil, nil
	}
	list := c.cache.list
	if !c.cache.reconciled {
		c.ui.reconcile(list)
		c.cache.reconciled = true
	}
	c.takeReveal(items)
	if _, ok := c.ui.list.Selected(); !ok && len(list) > 0 {
		c.ui.list.Select(list[0].ID)
	}
	selected, _ := c.ui.list.Selected()
	// The modal clears its entire outer rectangle before painting. Reuse
	// only that opaque area, never the live board underneath it.
	cacheable := draft == nil && c.deleting == nil && c.notice == nil && c.reveal == nil && read && summary.counts != nil && summary.unavailable == nil && !a.notes.writing(c.key)
	if cacheable {
		sheet := c.cache.sheet
		if sheet != nil && sheet.frame == c.ui.frame && sheet.template == c.template && sheet.look == look && sheet.body == body.Intersect(buffer.Area) && sheet.scroll == c.ui.list.Scroll && sheet.selected == selected && sheet.focus == c.ui.listFocus {
			copyNotesArea(buffer, sheet.cells, sheet.cells.Area)
			return
		}
	}
	c.cache.sheet = nil
	rows := []any{}
	for _, row := range items {
		cursor := ""
		if selected == string(row.id) {
			cursor = "›"
		}
		// A todo has no link, so who added it when takes the link's place.
		link, linkRole := singleLine(row.byline), "dim"
		if row.link {
			link, linkRole = notesLinkText(row), "link"
			if row.byline != "" {
				link += notesMetaGap + singleLine(row.byline)
			}
		}
		rows = append(rows, surfaceValue("id", string(row.id), "disabled", false, "cursor", cursor, "mark", notesOpenMark, "role", "waiting",
			"link", link, "link_role", linkRole, "title", singleLine(row.title)))
	}
	form := []any{}
	if draft != nil {
		if draft.seed != nil {
			form = append(form, surfaceValue("id", "kind", "text", "Kind", "role", "muted"))
		}
		for field, label := range []string{"Title", "Link"} {
			focused, text := false, draft.text(field)
			if at, ok := draft.field(); ok && at == field {
				focused, text = true, withCaret(draft, field)
			}
			role := "muted"
			if focused {
				role = "accent"
			}
			form = append(form, surfaceValue("id", fmt.Sprintf("field:%d", field), "text", singleLine(label+" › "+text), "role", role))
		}
		if draft.seed != nil {
			form = append(form, surfaceValue("id", "source", "text", singleLine("From   "+draft.seed.source.label(&a.clock)), "role", "muted"))
		}
		if draft.reopened {
			text, role := "  Discard", "muted"
			if draft.onDiscard() {
				text, role = "› Discard", "accent"
			}
			form = append(form, surfaceValue("id", "discard", "text", text, "role", role))
		}
	}
	status := ""
	switch {
	case c.notice != nil:
		status = singleLine(*c.notice)
	case a.notes.writing(c.key):
		status = "Saving…"
	case c.deletingRow(items) != nil:
		status = "Delete “" + singleLine(c.deletingRow(items).title) + "”? Enter deletes · Esc keeps it"
	case read && summary.unavailable != nil:
		status = singleLine(*summary.unavailable)
	case read && summary.counts != nil:
	default:
		status = "Reading the checklist…"
	}
	footer := "↑↓ choose · n add · e edit · x delete · Shift+↑↓ move · Esc close"
	switch {
	case formOnly:
		footer = "↑↓ fields · ←→ kind · Enter save · Esc keep draft"
	case draft != nil:
		footer = "↑↓ title/link · Enter save · Esc close, keeping the draft"
	case c.deleting != nil:
		footer = "Enter delete · Esc keep"
	case c.selectedHasLink(&a.notes):
		footer = "↑↓ choose · Enter open · n add · e edit · x delete · # reference · Shift+↑↓ move · Esc close"
	}
	data := surfaceValue("rows", rows, "notes", form, "query", "", "status", status, "footer", footer)
	if !formOnly {
		c.ui.render(notesFile, c.template.template, data, buffer, look, body)
		c.paintLinks(buffer, look, items, selected)
		if cacheable && c.ui.frame != nil {
			area := c.ui.frame.Areas.Outer.Intersect(buffer.Area)
			cells := tui.EmptyBuffer(area)
			copyNotesArea(cells, buffer, area)
			c.cache.sheet = &notesSheet{frame: c.ui.frame, template: c.template, look: look, body: body.Intersect(buffer.Area), scroll: c.ui.list.Scroll, selected: selected, focus: c.ui.listFocus, cells: cells}
		}
		return
	}
	c.ui.renderModal(notesFile, c.template.template, data, buffer, look, body)
	c.kindHits = nil
	if frame := c.ui.frame; frame != nil {
		for _, hit := range frame.Hits {
			if len(hit.ID) > 0 && hit.ID[len(hit.ID)-1] == "kind" {
				area := tui.NewRect(frame.Areas.Content.X, hit.Rect.Y, frame.Areas.Content.Width, hit.Rect.Height)
				c.paintKind(a, buffer, draft, area, true)
				break
			}
		}
	}
}

func (c *notesController) takeReveal(items []notesRow) {
	if c.reveal == nil {
		return
	}
	id := *c.reveal
	c.reveal = nil
	for _, row := range items {
		if row.id == id {
			c.ui.list.Select(string(id))
			c.ui.frame = nil
			return
		}
	}
}

func (c *notesController) deletingRow(items []notesRow) *notesRow {
	if c.deleting == nil {
		return nil
	}
	for i := range items {
		if items[i].id == *c.deleting {
			return &items[i]
		}
	}
	return nil
}

// paintLinks finds the links each row painted. On a link row's second line
// the first glyphs, in reading order, are `↗` and the address; the rest is
// the byline, which takes the dim colour. A title's bare web links are
// links too. The cursor row's own link and the link under the pointer are
// highlighted as other board links are: the selection colour, underlined.
func (c *notesController) paintLinks(buffer *tui.Buffer, look Look, items []notesRow, selected string) {
	dim := look.role(clistyle.RoleDim)
	lit := look.selection().WithModifier(tui.ModifierUnderlined)
	var hits []notesLinkHit
	if c.ui.frame == nil {
		c.linkHits = nil
		return
	}
	for _, hit := range c.ui.frame.Hits {
		if hit.RowID == nil || len(hit.ID) == 0 {
			continue
		}
		row, part := *hit.RowID, hit.ID[len(hit.ID)-1]
		var item *notesRow
		for i := range items {
			if string(items[i].id) == row {
				item = &items[i]
			}
		}
		if item == nil {
			continue
		}
		// The painted glyphs in reading order; wrapping drops only spaces.
		var painted []tui.Position
		for y := hit.Rect.Y; y < hit.Rect.Bottom(); y++ {
			for x := hit.Rect.X; x < hit.Rect.Right(); x++ {
				if cell := buffer.At(x, y); cell != nil && strings.TrimSpace(cell.Symbol) != "" {
					painted = append(painted, tui.Position{X: x, Y: y})
				}
			}
		}
		type span struct {
			link       int
			url        string
			start, end int
		}
		var links []span
		switch part {
		case notesLinkHitID:
			if !item.link {
				continue
			}
			glyphs := glyphCount(notesLinkText(*item))
			for _, at := range painted[min(glyphs, len(painted)):] {
				if dim.HasFg {
					buffer.At(at.X, at.Y).Fg = dim.Fg
				}
			}
			reference := ""
			if item.reference != nil {
				reference = *item.reference
			}
			links = append(links, span{0, reference, 0, glyphs})
		case notesTitleHitID:
			title := singleLine(item.title)
			for index, r := range bareURLs(title) {
				start := glyphCount(title[:r[0]])
				url := title[r[0]:r[1]]
				links = append(links, span{index + 1, url, start, start + glyphCount(url)})
			}
		default:
			continue
		}
		for _, link := range links {
			shine := link.link == 0 && selected == row || c.hovered != nil && *c.hovered == notesLinkRef{row, link.link}
			for _, at := range painted[min(link.start, len(painted)):min(link.end, len(painted))] {
				hits = append(hits, notesLinkHit{tui.NewRect(at.X, at.Y, 1, 1), notesLinkRef{row, link.link}, link.url})
				if shine {
					buffer.At(at.X, at.Y).SetStyle(lit)
				}
			}
		}
	}
	c.linkHits = hits
}

// notesVisual is one line of the Checklist page.
type notesVisual struct {
	kind  notesVisualKind
	text  string
	role  clistyle.Role
	count int
	item  *notesRow
	// start is the title part's byte offset in the item's title.
	start int
	first bool
}

type notesVisualKind uint8

const (
	visualHeading notesVisualKind = iota
	visualForm
	visualEmpty
	visualKind
	visualItem
	visualLink
)

func (v notesVisual) rowID() (string, bool) {
	if v.kind == visualItem || v.kind == visualLink {
		return string(v.item.id), true
	}
	return "", false
}

func visualRowStart(visual []notesVisual, index int, id string) int {
	for index > 0 {
		if other, ok := visual[index-1].rowID(); !ok || other != id {
			break
		}
		index--
	}
	return index
}

func visualRowEnd(visual []notesVisual, index int, id string) int {
	for index < len(visual) {
		if other, ok := visual[index].rowID(); !ok || other != id {
			break
		}
		index++
	}
	return index
}

func appendNotesForm(visual []notesVisual, draft *notesDraft, notice *string, clock *frameClock) []notesVisual {
	if draft.seed != nil {
		visual = append(visual, notesVisual{kind: visualKind})
	}
	for field, label := range []string{"Title", "Link"} {
		focused, value := false, draft.text(field)
		if at, ok := draft.field(); ok && at == field {
			focused, value = true, withCaret(draft, field)
		}
		role := clistyle.RoleMuted
		if focused {
			role = clistyle.RoleAccent
		}
		visual = append(visual, notesVisual{kind: visualForm, text: singleLine(fmt.Sprintf("  %-5s › %s", label, value)), role: role})
	}
	if draft.seed != nil {
		visual = append(visual, notesVisual{kind: visualForm, text: singleLine("  From    " + draft.seed.source.label(clock)), role: clistyle.RoleMuted})
	}
	if draft.reopened {
		text, role := "  Discard", clistyle.RoleMuted
		if draft.onDiscard() {
			text, role = "› Discard", clistyle.RoleAccent
		}
		visual = append(visual, notesVisual{kind: visualForm, text: text, role: role})
	}
	if notice != nil {
		visual = append(visual, notesVisual{kind: visualForm, text: singleLine("  " + *notice), role: clistyle.RoleWaiting})
	}
	return visual
}

// The list scrolls within the dialog. Keep update and edit actions in its footer.
func (c *notesController) renderDialog(a *boardApp, b *tui.Buffer, body tui.Rect) {
	items := c.items(&a.notes, &a.clock)
	draft := a.notes.draft(c.key)
	name := singleLine(c.memberName(a))
	title := "Checklist · " + name
	ask := a.notes.asks[c.key.member]
	waiting := ask != nil && ask.updatedMS == nil
	label := "U  Ask for update"
	if body.Width < 56 {
		label = "U  Ask update"
	}
	status := ""
	if ask != nil {
		caption := a.notes.askCaption(c.key.member, name, nowMS(), &a.clock)
		if waiting {
			label = caption
		} else {
			status = caption
		}
	}
	closeButton := tui.SecondaryButton("Esc  Close")
	switch {
	case draft != nil:
		save := "⏎  Save"
		if draft.onDiscard() {
			save = "⏎  Discard"
		}
		c.buttons = []tui.Button{tui.PrimaryButton(save).WithEnabled(!draft.sent()), closeButton}
	case c.deleting != nil:
		c.buttons = []tui.Button{tui.PrimaryButton("⏎  Delete").WithDestructive(true), tui.SecondaryButton("Esc  Cancel")}
	default:
		canAsk := !waiting && a.notes.preview(c.key) != nil && a.view != nil && a.view.meID != nil
		c.buttons = []tui.Button{tui.PrimaryButton(label).WithEnabled(canAsk), tui.SecondaryButton("n  Add"), tui.SecondaryButton("e  Edit").WithEnabled(len(items) > 0), closeButton}
	}
	dialog := tui.Dialog{Kind: tui.DialogList, Placement: tui.PlacementCenter, Title: title, Buttons: c.buttons, Hints: status}
	height := min(19, max(8, 6+len(items)))
	for _, item := range items {
		if item.link {
			height = min(19, height+1)
		}
	}
	if draft != nil {
		height = max(height, 14)
	}
	areas := dialog.Areas(body, [2]uint16{78, uint16(height)}, false)
	c.hits = dialog.Paint(areas, &c.dialog, b, tui.DialogLook{Theme: a.look.Theme, Depth: a.look.Depth, Active: true, Hovered: c.hot})
	for i, hit := range c.hits.Buttons {
		if hit != nil && c.hot != nil && *hit == *c.hot && c.buttons[i].IsEnabled() {
			b.SetStyle(*hit, tui.NewStyle().WithModifier(tui.ModifierUnderlined))
		}
	}
	c.renderPage(a, b, areas.Content)
	if c.deleting == nil && !areas.Position.IsEmpty() {
		tui.PaintLeft(b, areas.Position, paintHints(a.notesHints(c, int(areas.Position.Width), c.hits.Buttons[len(c.buttons)-1] != nil), a.look, clistyle.RoleMuted))
	}
}

func (c *notesController) renderPage(a *boardApp, buffer *tui.Buffer, area tui.Rect) {
	if area.IsEmpty() {
		return
	}
	look := a.look
	draft := a.notes.draft(c.key)
	loaded := a.notes.preview(c.key) != nil
	if !loaded && draft == nil {
		message := "Reading the checklist…"
		if summary, ok := a.notes.summary(c.key); ok && summary.unavailable != nil {
			message = *summary.unavailable
		}
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), tui.StyledLine(message, look.role(clistyle.RoleMuted)))
		c.ui.frame = nil
		return
	}
	items := c.items(&a.notes, &a.clock)
	status := ""
	switch {
	case draft != nil:
	case c.notice != nil:
		status = *c.notice
	case a.notes.writing(c.key):
		status = "Saving…"
	case c.deletingRow(items) != nil:
		status = "Delete “" + singleLine(c.deletingRow(items).title) + "”? Enter deletes · Esc keeps it"
	}
	if status != "" && area.Height > 1 {
		statusArea := tui.NewRect(area.X, area.Bottom()-1, area.Width, 1)
		tui.PaintLeft(buffer, statusArea, tui.StyledLine(fit(status, int(statusArea.Width)), look.role(clistyle.RoleWaiting)))
		area.Height--
	}
	visual := c.cache.visual
	if draft != nil || visual == nil || c.cache.width != area.Width {
		visual = c.wrapPage(items, loaded, draft, area.Width, &a.clock)
		if draft == nil {
			c.cache.visual, c.cache.width = visual, area.Width
		}
	}
	list := c.cache.list
	if !c.cache.reconciled {
		c.ui.reconcile(list)
		c.cache.reconciled = true
	}
	c.takeReveal(items)
	selected, _ := c.ui.list.Selected()
	var selectedRange *tui.LineRange
	for i, line := range visual {
		if line.kind == visualForm {
			selectedRange = &tui.LineRange{Start: i, End: i + 1}
			break
		}
	}
	if selectedRange == nil && selected != "" {
		for i, line := range visual {
			if line.kind == visualItem && line.first && string(line.item.id) == selected {
				selectedRange = &tui.LineRange{Start: i, End: i + 1}
				break
			}
		}
	}
	c.ui.list.Scroll.Update(area, len(visual), selectedRange)
	offset := c.ui.list.Scroll.Offset()
	var geometry []tui.RowGeometry
	c.kindHits = nil
	var hits []tui.SurfaceHit
	var linkHits []notesLinkHit
	lit := look.selection().WithModifier(tui.ModifierUnderlined)
	addGeometry := func(index int, rect tui.Rect, id string) {
		for _, row := range geometry {
			if row.ID == id {
				return
			}
		}
		start, end := visualRowStart(visual, index, id), visualRowEnd(visual, index, id)
		visible := rect
		visible.Height = uint16(min(end-index, int(satSub16(area.Bottom(), rect.Y))))
		geometry = append(geometry, tui.RowGeometry{ID: id, Lines: tui.LineRange{Start: start, End: end}, Visible: visible})
	}
	for index := offset; index < len(visual) && index-offset < int(area.Height); index++ {
		line := visual[index]
		y := area.Y + uint16(index-offset)
		rect := tui.NewRect(area.X, y, area.Width, 1)
		switch line.kind {
		case visualEmpty:
			tui.PaintLeft(buffer, rect, tui.StyledLine("   Nothing to do · n add", look.role(clistyle.RoleMuted)))
		case visualKind:
			if draft != nil {
				c.paintKind(a, buffer, draft, rect, false)
			}
		case visualForm:
			tui.PaintLeft(buffer, rect, tui.StyledLine(fit(line.text, int(rect.Width)), look.role(line.role)))
		case visualHeading:
			heading := fmt.Sprintf("%s · %d", line.text, line.count)
			var progress tui.Line
			if line.text == "Todo" && len(items) > 0 && line.count < len(items) {
				done := len(items) - line.count
				n := 10 * done / len(items)
				progress = tui.LineFromSpans(
					tui.StyledSpan(strings.Repeat("━", n), look.role(clistyle.RoleWorking)),
					tui.StyledSpan(strings.Repeat("─", 10-n), look.role(clistyle.RoleDim)),
					tui.StyledSpan(fmt.Sprintf("  %d/%d done", done, len(items)), look.role(clistyle.RoleMuted)))
			}
			paintSectionRule(buffer, rect, heading, progress, false, look)
		case visualItem:
			item := line.item
			current := selected == string(item.id)
			mark := notesOpenMark
			if item.completed {
				mark = notesDoneMark
			}
			prefix := "     "
			if line.first {
				cursor := " "
				if current {
					cursor = "›"
				}
				prefix = " " + cursor + " " + mark + " "
			}
			byline := ""
			if line.first && item.byline != "" {
				byline = "  " + item.byline
			}
			available := max(int(rect.Width)-clistyle.DisplayWidth(prefix), 0)
			if byline != "" && clistyle.DisplayWidth(byline)+8 > available {
				byline = ""
			}
			titleWidth := max(available-clistyle.DisplayWidth(byline), 0)
			safeTitle := singleLine(item.title)
			gap := ""
			if byline != "" {
				gap = strings.Repeat(" ", max(titleWidth-clistyle.DisplayWidth(line.text), 0))
			}
			titleX := rect.X + uint16(clistyle.DisplayWidth(prefix))
			role := clistyle.RoleText
			if item.completed {
				role = clistyle.RoleDim
			}
			style := look.role(role)
			markStyle := look.role(clistyle.RoleMuted)
			if item.completed {
				markStyle = look.role(clistyle.RoleWorking)
			}
			if current {
				style = style.WithModifier(tui.ModifierBold)
				markStyle = look.role(clistyle.RoleAccent)
				buffer.SetStyle(rect, look.role(clistyle.RoleTrack))
			}
			tui.PaintLeft(buffer, rect, tui.LineFromSpans(tui.StyledSpan(prefix, markStyle), tui.StyledSpan(line.text, style), tui.RawSpan(gap),
				tui.StyledSpan(byline, look.role(clistyle.RoleMuted))))
			for index, r := range bareURLs(safeTitle) {
				partEnd := line.start + len(line.text)
				overlapStart, overlapEnd := max(r[0], line.start), min(r[1], partEnd)
				if overlapStart >= overlapEnd {
					continue
				}
				start := clistyle.DisplayWidth(safeTitle[line.start:overlapStart])
				end := start + clistyle.DisplayWidth(safeTitle[overlapStart:overlapEnd])
				url := safeTitle[r[0]:r[1]]
				ref := notesLinkRef{string(item.id), index + 1}
				hovered := c.hovered != nil && *c.hovered == ref
				for cell := start; cell < end; cell++ {
					x := titleX + uint16(cell)
					if x >= rect.Right() {
						break
					}
					linkHits = append(linkHits, notesLinkHit{tui.NewRect(x, rect.Y, 1, 1), ref, url})
					if hovered {
						buffer.At(x, rect.Y).SetStyle(lit)
					}
				}
			}
			addGeometry(index, rect, string(item.id))
		case visualLink:
			item := line.item
			addGeometry(index, rect, string(item.id))
			text := "       " + line.text
			if line.first {
				text = "     ↗ " + line.text
			}
			role := clistyle.RoleUnread
			if item.completed {
				role = clistyle.RoleDim
			}
			tui.PaintLeft(buffer, rect, tui.StyledLine(fit(text, int(rect.Width)), look.role(role)))
			if item.reference != nil {
				linkArea := tui.NewRect(min(rect.X+5, rect.Right()), rect.Y, min(satSub16(rect.Width, 5), uint16(max(clistyle.DisplayWidth(text)-5, 0))), 1)
				ref := notesLinkRef{string(item.id), 0}
				hovered := selected == string(item.id) || c.hovered != nil && *c.hovered == ref
				for x := linkArea.X; x < linkArea.Right(); x++ {
					linkHits = append(linkHits, notesLinkHit{tui.NewRect(x, linkArea.Y, 1, 1), ref, *item.reference})
					if hovered {
						buffer.At(x, linkArea.Y).SetStyle(lit)
					}
				}
				id := string(item.id)
				hits = append(hits, tui.SurfaceHit{Rect: linkArea, ID: []string{"link"}, RowID: &id})
			}
		}
	}
	c.linkHits = linkHits
	c.ui.frame = &tui.FrameMap{Areas: tui.ModalAreas{Outer: area, Content: area}, Hits: hits,
		List: &tui.ListFrame{Rows: list, Geometry: geometry, Viewport: area, Offset: offset}}
}

func containsNotesRow(items []notesRow, id ChecklistID) bool {
	for _, row := range items {
		if row.id == id {
			return true
		}
	}
	return false
}

// sectionNoteArea is where a section rule paints its note, if it fits
// (section_rule.rs note_area).
func sectionNoteArea(title string, noteWidth int, area tui.Rect) *tui.Rect {
	heading := "── " + singleLine(title) + " "
	if noteWidth == 0 || clistyle.DisplayWidth(heading)+noteWidth+4+1 > int(area.Width) {
		return nil
	}
	rect := tui.NewRect(satSub16(area.Right(), 3+uint16(noteWidth)), area.Y, uint16(noteWidth), 1)
	return &rect
}

// surfaceValue is a surface projection object from key/value pairs.
func surfaceValue(pairs ...any) map[string]any {
	value := make(map[string]any, len(pairs)/2)
	for index := 0; index+1 < len(pairs); index += 2 {
		value[pairs[index].(string)] = pairs[index+1]
	}
	return value
}

type notesSheet struct {
	frame    *tui.FrameMap
	template *notesTemplate
	look     Look
	body     tui.Rect
	scroll   tui.ScrollState
	selected string
	focus    bool
	cells    *tui.Buffer
}

func copyNotesArea(dst, src *tui.Buffer, area tui.Rect) {
	if area.IsEmpty() {
		return
	}
	for y := area.Y; y < area.Bottom(); y++ {
		to, _ := dst.IndexOf(area.X, y)
		from, _ := src.IndexOf(area.X, y)
		copy(dst.Content[to:to+int(area.Width)], src.Content[from:from+int(area.Width)])
	}
}

type notesProjection struct {
	sheet      *notesSheet
	preview    *ChecklistPreview
	deadline   uint64
	rows       []notesRow
	list       []tui.ListRow
	reconciled bool
	width      uint16
	visual     []notesVisual
}

func (c *notesController) wrapPage(items []notesRow, loaded bool, draft *notesDraft, widthCells uint16, clock *frameClock) []notesVisual {
	todo := 0
	for _, item := range items {
		if !item.completed {
			todo++
		}
	}
	done := len(items) - todo
	var visual []notesVisual
	for _, section := range []struct {
		heading   string
		count     int
		completed bool
	}{{"Todo", todo, false}, {"Done", done, true}} {
		if section.completed && (!loaded || done == 0) {
			continue
		}
		if loaded {
			visual = append(visual, notesVisual{kind: visualHeading, text: section.heading, count: section.count})
		} else {
			visual = append(visual, notesVisual{kind: visualForm, text: "Reading the checklist…", role: clistyle.RoleMuted})
		}
		if loaded && !section.completed && section.count == 0 && draft == nil {
			visual = append(visual, notesVisual{kind: visualEmpty})
		}
		if !section.completed && draft != nil && (!draft.aim.edit || !containsNotesRow(items, draft.aim.item)) {
			visual = appendNotesForm(visual, draft, c.notice, clock)
		}
		for i := range items {
			item := &items[i]
			if item.completed != section.completed {
				continue
			}
			if draft != nil && draft.aim.edit && draft.aim.item == item.id {
				if draft.differsFromOriginal(item.title, item.reference) {
					visual = append(visual, notesVisual{kind: visualForm, text: "  Current: " + singleLine(item.title), role: clistyle.RoleMuted})
				}
				visual = appendNotesForm(visual, draft, c.notice, clock)
				continue
			}
			bylineWidth := 0
			if item.byline != "" {
				bylineWidth = clistyle.DisplayWidth(item.byline) + 2
			}
			available := max(int(widthCells)-5, 0)
			reserved := 0
			if bylineWidth+8 <= available {
				reserved = bylineWidth
			}
			width := uint16(max(available-reserved, 1))
			title := singleLine(item.title)
			cursor := 0
			for index, line := range tui.TextLines(title, width, tui.WrapFlow()) {
				text := strings.TrimRight(line, " ")
				start := cursor
				if offset := strings.Index(title[cursor:], text); offset >= 0 {
					start = cursor + offset
				}
				cursor = min(start+len(text), len(title))
				visual = append(visual, notesVisual{kind: visualItem, item: item, text: text, start: start, first: index == 0})
			}
			if item.reference != nil {
				width := uint16(max(int(widthCells)-7, 1))
				for index, line := range tui.TextLines(item.address, width, tui.WrapFlow()) {
					visual = append(visual, notesVisual{kind: visualLink, item: item, text: strings.TrimRight(line, " "), first: index == 0})
				}
			}
		}
	}
	return visual
}

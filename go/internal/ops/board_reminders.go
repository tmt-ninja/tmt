package ops

import (
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const reminderTwoColumns = 110

type reminderBoard struct {
	other             otherRules
	team              reminderTeam
	rules             []reminderRule
	selected, problem string
	hidden            int
	reading, multiple bool
	list              tui.Rect
	hits              []reminderHit
	detail            tui.ScrollState
}

type reminderHit struct {
	area tui.Rect
	key  rune
	id   string
}

func (p *reminderBoard) index() int {
	return slices.IndexFunc(p.rules, func(r reminderRule) bool { return r.id == p.selected })
}

func (p *reminderBoard) move(delta int) {
	if len(p.rules) == 0 {
		p.selected = ""
		return
	}
	if delta != 0 {
	}
	p.selectRule(p.rules[min(max(0, p.index()+delta), len(p.rules)-1)].id)
}

func (p *reminderBoard) selectRule(id string) {
	if id != p.selected {
		p.detail = tui.ScrollState{}
		p.selected = id
	}
}

func (p *reminderBoard) ready() bool {
	return !p.reading && p.problem == "" && p.team.room != ""
}

// Find jumps within the loaded team.
func (a *boardApp) findReminder() {
	p := a.reminders
	if !p.ready() || len(p.rules) == 0 {
		return
	}
	room := p.team.room
	menu := &boardMenu{title: "Find reminder · is:on / is:off", selected: p.index(), choiceHint: "↑↓ move · ⏎ jump · Esc back"}
	search := make(map[string]string, len(p.rules))
	for i, r := range p.rules {
		name, recipient, state, when := r.title(), p.team.label(r.target), r.state(), r.when()
		search[r.id] = strings.Join([]string{state, name, recipient, when, r.id}, " ")
		label := deckCell(itoa(i+1)+". "+name, 19) + " " + deckCell(state, 4) + deckCell(recipient, 12) + " " + when
		id := r.id
		menu.entries = append(menu.entries, boardMenuEntry{id: id, label: label, kind: choiceAction, discover: func(app *boardApp) {
			if app.reminders == p && p.team.room == room && p.ready() {
				if _, ok := p.currentRule(id); ok {
					p.selectRule(id)
					return
				}
			}
			app.say("Reminders changed. Reopen Find.")
		}})
	}
	menu.allowFilter(nil)
	menu.find.search = search
	// Reserve exact state queries even when a name contains the same text.
	menu.find.match = func(text, query string) bool {
		if strings.EqualFold(query, "is:on") || strings.EqualFold(query, "is:off") {
			state, _, _ := strings.Cut(text, " ")
			return strings.EqualFold("is:"+state, query)
		}
		return matchesQuery(text, query)
	}
	a.menu = menu
}

func (a *boardApp) reminderKey(k tui.KeyEvent) {
	p := a.reminders
	switch k.Code.Kind {
	case tui.KeyEsc:
		if p.other.open {
			a.reminderAction('o')
			return
		}
		a.reminders = nil
	case tui.KeyUp:
		a.reminderAction('k')
	case tui.KeyDown:
		a.reminderAction('j')
	case tui.KeyPageUp, tui.KeyPageDown:
		p.activeDetail().Input(tui.Event{Kind: tui.EventKey, Key: k})
	case tui.KeyHome:
		p.moveActive(-max(len(p.rules), len(p.other.rows)))
	case tui.KeyEnd:
		p.moveActive(max(len(p.rules), len(p.other.rows)))
	case tui.KeyChar:
		a.reminderAction(k.Code.Char)
	}
}

func (a *boardApp) reminderAction(key rune) {
	p := a.reminders
	switch key {
	case 'o':
		if p.other.open || p.ready() && len(p.other.rows) > 0 {
			p.other.open = !p.other.open
			p.list, p.hits = tui.Rect{}, nil
		}
	case 'j':
		p.moveActive(1)
	case 'k':
		p.moveActive(-1)
	case '[', ']', 'r':
		if p.reading {
			return
		}
		if key != 'r' && !p.multiple {
			return
		}
		step := 0
		if key == '[' {
			step = -1
		} else if key == ']' {
			step = 1
		}
		a.loadReminders(p.team.room, step)
		if p.team.room == "" {
			a.refreshWanted = true
		}
	case '/':
		if !p.other.open {
			a.findReminder()
		}
	}
}

func (a *boardApp) reminderMouse(m tui.MouseEvent) {
	p := a.reminders
	if p.activeDetail().Input(tui.Event{Kind: tui.EventMouse, Mouse: m}) {
		return
	}
	at := tui.Position{X: m.Column, Y: m.Row}
	if p.list.Contains(at) {
		switch m.Kind {
		case tui.MouseScrollUp:
			p.moveActive(-1)
			return
		case tui.MouseScrollDown:
			p.moveActive(1)
			return
		}
	}
	for _, h := range p.hits {
		if !h.area.Contains(at) {
			continue
		}
		if m.Kind == tui.MouseMoved {
			a.pointerCue = h.area
		}
		if left(m, tui.MouseDown) {
			if h.id != "" {
				if p.other.open {
					p.other.selectID(h.id)
					return
				}
				if slices.ContainsFunc(p.rules, func(r reminderRule) bool { return r.id == h.id }) {
					p.selectRule(h.id)
				}
			} else {
				a.reminderAction(h.key)
			}
		}
		return
	}
}

func (a *boardApp) paintReminders(b *tui.Buffer, body, footer tui.Rect) {
	p := a.reminders
	p.hits = nil
	p.list = tui.Rect{}
	area := body
	title := "Reminders"
	if p.other.open {
		title = "Other rules"
	}
	if p.team.name != "" {
		title += "  /  " + singleLine(p.team.name)
	}
	on := 0
	for _, r := range p.rules {
		if r.enabled {
			on++
		}
	}
	note := itoa(on) + " on · " + itoa(len(p.rules)-on) + " off"
	if p.hidden > 0 {
		note += " · " + itoa(p.hidden) + " CLI only"
	}
	if p.other.open {
		note = "Read only"
	}
	if p.problem != "" || p.reading {
		note = ""
	}
	ready := p.ready()
	// A wide board reads the selected rule beside the list.
	var divider, detail tui.Rect
	if ready && !p.other.open && p.index() >= 0 && area.Width >= reminderTwoColumns {
		width := uint16(min(70, int(area.Width)*4/7))
		divider = tui.NewRect(area.X+width+1, area.Y, 1, satSub16(area.Height, 1))
		detail = tui.NewRect(area.X+width+3, area.Y, area.Width-width-3, divider.Height)
		area.Width = width
	}
	paintSectionRule(b, takeTop(&area, 1), title, tui.StyledLine(note, a.role(clistyle.RoleMuted)), !a.modalOpen(), a.look)
	if ready && !p.other.open && len(p.other.rows) > 0 {
		a.paintOtherEntry(b, takeTop(&area, 1))
	}
	list := takeTop(&area, satSub16(area.Height, 1))
	if ready && p.other.open {
		a.paintOtherRules(b, list)
	} else if ready && p.index() >= 0 {
		a.paintReminderList(b, list, detail)
		for y := divider.Y; y < divider.Bottom(); y++ {
			b.SetString(divider.X, y, "│", a.role(clistyle.RoleDim))
		}
		if !detail.IsEmpty() {
			area.Width = body.Width
		}
	} else {
		a.paintReminderStatus(b, list)
	}
	if !p.reading && !area.IsEmpty() {
		a.paintReminderButtons(b, area, ready)
	}
	if a.modalOpen() {
		a.renderBoardOverlays(b, body)
	} else {
		a.paintReminderFooter(b, footer, ready)
	}
}

func (a *boardApp) paintReminderFooter(b *tui.Buffer, footer tui.Rect, ready bool) {
	p := a.reminders
	if a.notice != nil {
		footer = a.notice.paint(b, footer, a.look)
	}
	var hints []keyHint
	if !p.reading {
		if ready && (p.other.open && len(p.other.rows) > 0 || !p.other.open && p.index() >= 0) {
			hints = append(hints, keyHint{"↑↓", "rule"})
			if !p.other.open {
				hints = append(hints, keyHint{"/", "find"})
			}
		}
		hints = append(hints, keyHint{"r", "refresh"})
		if p.multiple {
			hints = append(hints, keyHint{"[ ]", "team"})
		}
		if _, ok := p.activeDetail().OverflowPosition(); ok {
			hints = append(hints, keyHint{"PgUp/PgDn", "details"})
		}
	}
	tail := []keyHint{{"?", "help"}, {"Esc", "back"}}
	tui.PaintLeft(b, footer, paintHints(fitHints(hints, tail, int(footer.Width)), a.look, clistyle.RoleAccent))
}

func (a *boardApp) paintReminderStatus(b *tui.Buffer, area tui.Rect) {
	p := a.reminders
	if area.Width < 2 || area.Height == 0 {
		p.detail = tui.ScrollState{}
		return
	}
	text, role := "No reminders.", clistyle.RoleMuted
	switch {
	case p.reading:
		text = "⠋ Loading reminders…"
	case p.problem != "":
		text, role = p.problem, clistyle.RoleBlocked
	case p.hidden > 0:
		text += "\nManage other Digest rules in the CLI."
	}
	takeLeft(&area, 1)
	lines := reminderLines(text, area.Width)
	var hint tui.Rect
	if len(lines) > int(area.Height) && area.Height > 1 {
		hint = area
		area = takeTop(&hint, hint.Height-1)
	}
	p.detail.Update(area, len(lines), nil)
	if !hint.IsEmpty() {
		tui.PaintLeft(b, hint, tui.StyledLine("PgUp/PgDn · "+p.detail.Position(), a.role(clistyle.RoleMuted)))
	}
	for _, line := range lines[p.detail.Offset():] {
		if area.IsEmpty() {
			break
		}
		tui.PaintLeft(b, takeTop(&area, 1), tui.StyledLine(line, a.role(role)))
	}
}

func (a *boardApp) paintReminderButtons(b *tui.Buffer, area tui.Rect, ready bool) {
	p := a.reminders
	buttonWidth := func(label string) int { return clistyle.DisplayWidth(label) + 2 }
	add := func(label string, k rune) {
		w := buttonWidth(label)
		if int(area.Width) < w {
			return
		}
		r := takeLeft(&area, uint16(w))
		tui.PaintLeft(b, r, tui.StyledLine(" "+label+" ", a.look.keycap(false)))
		p.hits = append(p.hits, reminderHit{r, k, ""})
		takeLeft(&area, 1)
	}
	if p.other.open {
		add("‹ Reminders", 'o')
	}
	add("Refresh", 'r')
	const prev, next = "‹ Team", "Team ›"
	if p.multiple && int(area.Width) >= buttonWidth(prev)+1+buttonWidth(next) {
		add(prev, '[')
		add(next, ']')
	}
	if ready && !p.other.open && len(p.rules) > 0 {
		add("Find", '/')
	}
	if !p.other.open && area.Width >= 16 {
		hint := "Read only · tmt digest rules"
		if int(area.Width) < clistyle.DisplayWidth(hint) {
			hint = "tmt digest rules"
		}
		tui.PaintLeft(b, area, tui.StyledLine(hint, a.role(clistyle.RoleMuted)))
	}
}

func enabledMark(on bool) (string, clistyle.Role) {
	if on {
		return "✓", clistyle.RoleWorking
	}
	return "○", clistyle.RoleDim
}

// paintReminderList paints the rules into area and the selected rule into
// detail. An empty detail stacks it below the list.
func (a *boardApp) paintReminderList(b *tui.Buffer, area, detail tui.Rect) {
	p := a.reminders
	selected := p.index()
	// A negative index denotes a scope heading. Keep the selected row visible
	// and repeat its heading when a group scrolls past the top.
	var rows []int
	cursor := 0
	for i, r := range p.rules {
		if i == 0 || r.target != p.rules[i-1].target {
			rows = append(rows, -i-1)
		}
		if i == selected {
			cursor = len(rows)
		}
		rows = append(rows, i)
	}
	// Reserve room to read the selected rule, without leaving empty rows
	// between a short list and its detail.
	height := int(area.Height)
	listHeight := min(len(rows)+1, max(2, height-min(10, height/2)))
	if !detail.IsEmpty() {
		listHeight = min(len(rows)+1, height)
	}
	showHeader := height >= 10 || len(rows) >= listHeight
	if !showHeader {
		listHeight--
	}
	tree := takeTop(&area, uint16(listHeight))
	p.list = tree
	width := int(tree.Width)
	nameWidth := max(1, width-6)
	if width >= 42 {
		nameWidth = min(34, width/2, width-8-clistyle.DisplayWidth("After compaction")-1)
	}
	// Clipped and duplicate names can look identical. Number only those
	// rows and keep the stored name and ID for hit targets.
	numbered := func(i int) bool {
		return clistyle.DisplayWidth(p.rules[i].title())+3 > nameWidth || p.duplicateTitle(i)
	}
	line := func(row tui.Rect, id, state, when string, active bool, role, stateRole clistyle.Role) {
		name := takeLeft(&row, uint16(nameWidth))
		tui.PaintLeft(b, name, tui.StyledLine(fit(id, nameWidth), a.role(role)))
		tui.PaintLeft(b, takeLeft(&row, 8), tui.StyledLine(state, a.role(stateRole)))
		tui.PaintLeft(b, row, tui.StyledLine(fit(when, int(row.Width)), a.role(clistyle.RoleMuted)))
		if active {
			b.SetStyle(tui.NewRect(name.X, name.Y, tree.Width, name.Height), a.look.selection())
		}
	}
	if showHeader && tree.Height >= 3 {
		name := " NAME"
		if len(rows) >= int(tree.Height) {
			name += "  " + itoa(selected+1) + "/" + itoa(len(p.rules))
		}
		line(takeTop(&tree, 1), name, "STATE", "TRIGGER", false, clistyle.RoleMuted, clistyle.RoleMuted)
	}
	if tree.Height > 0 {
		start := max(0, cursor-int(tree.Height)+1)
		if rows[start] >= 0 && tree.Height > 1 {
			// A lone row from the previous group cannot stand in for its
			// heading when the very next row is another heading.
			if rows[start+1] < 0 {
				start++
			} else {
				rows[start] = -rows[start] - 1
			}
		}
		for _, index := range rows[start:] {
			if tree.IsEmpty() || index < 0 && tree.Height == 1 {
				break
			}
			row := takeTop(&tree, 1)
			if index < 0 {
				tui.PaintLeft(b, row, tui.StyledLine(fit(" ▾ "+p.team.label(p.rules[-index-1].target), width), a.role(clistyle.RoleMuted)))
				continue
			}
			r := p.rules[index]
			marker := "   "
			if index == selected {
				marker = "▌  "
			}
			title := r.title()
			if numbered(index) {
				title = itoa(index+1) + ". " + title
			}
			role := clistyle.RoleText
			if !r.enabled {
				role = clistyle.RoleMuted
			}
			mark, stateRole := enabledMark(r.enabled)
			line(row, marker+title, mark+" "+r.state(), r.when(), index == selected, role, stateRole)
			p.hits = append(p.hits, reminderHit{row, 0, r.id})
		}
	}
	if detail.IsEmpty() {
		detail = area
	}
	a.paintReminderDetail(b, detail, p.rules[selected], numbered(selected))
}

// Wrap each paragraph separately so pasted line breaks and blank lines
// survive while the TUI handles wide characters and grapheme boundaries.
func reminderLines(text string, width uint16) []string {
	var lines []string
	for paragraph := range strings.SplitSeq(text, "\n") {
		if clistyle.DisplayWidth(paragraph) <= int(width) {
			lines = append(lines, paragraph)
		} else {
			lines = append(lines, tui.TextLines(paragraph, width, tui.WrapFlow())...)
		}
	}
	return lines
}

func (a *boardApp) paintReminderDetail(b *tui.Buffer, area tui.Rect, r reminderRule, numbered bool) {
	p := a.reminders
	header := takeTop(&area, 1)
	if area.IsEmpty() {
		p.detail = tui.ScrollState{}
		return
	}
	const gutter = 11
	var lines [][2]string
	field := func(label, value string) {
		for _, line := range reminderLines(sanitize(value), uint16(max(1, int(area.Width)-gutter))) {
			lines = append(lines, [2]string{label, line})
			label = ""
		}
	}
	recipient := p.team.label(r.target)
	revision := strconv.FormatUint(r.revision, 10)
	note := "Revision " + revision
	if numbered {
		field("Rule ID", r.id)
		if sectionNeeded(r.title(), clistyle.DisplayWidth(note)) > int(header.Width) {
			field("Name", r.title())
		}
	}
	if clistyle.DisplayWidth(recipient)+3 > int(header.Width) {
		field("Send to", recipient)
	}
	field("Message", r.prompt)
	switch schedule := r.schedule(); {
	case r.compact:
		field("When", "After compaction · Claude and Codex")
	case schedule != r.cron:
		field("When", r.when()+"  ·  cron "+r.cron)
	default:
		field("When", r.when())
	}
	actor := p.team.label(r.actor)
	if a.view != nil && a.view.meID != nil && r.actor == *a.view.meID {
		actor = "You"
	}
	field("Set by", actor)
	field("Reason", strings.TrimSpace(r.reason))
	if !numbered {
		field("Rule ID", r.id)
	}
	if len(lines) > int(area.Height) {
		field("Revision", revision)
	}
	p.detail.Update(area, len(lines), nil)
	title := r.title() + "  /  " + recipient
	if position, ok := p.detail.OverflowPosition(); ok {
		note = "PgUp/PgDn · " + position
		if sectionNeeded(title, clistyle.DisplayWidth(note)) > int(header.Width) {
			visible, _, _ := strings.Cut(position, " · ")
			note = "PgUp/PgDn · " + visible
			if sectionNeeded(r.title(), clistyle.DisplayWidth(note)) > int(header.Width) {
				note = "PgUp/PgDn"
			}
		}
	}
	if sectionNeeded(title, clistyle.DisplayWidth(note)) > int(header.Width) {
		title = r.title()
	}
	if sectionNeeded("", clistyle.DisplayWidth(note)) >= int(header.Width) {
		note = ""
	}
	title = strings.TrimRight(fit(title, max(0, int(header.Width)-sectionNeeded("", clistyle.DisplayWidth(note)))), " ")
	paintSectionRule(b, header, title, tui.StyledLine(note, a.role(clistyle.RoleMuted)), false, a.look)
	for _, line := range lines[p.detail.Offset():] {
		if area.IsEmpty() {
			break
		}
		row := takeTop(&area, 1)
		tui.PaintLeft(b, takeLeft(&row, gutter), tui.StyledLine(" "+line[0], a.role(clistyle.RoleMuted)))
		tui.PaintLeft(b, row, tui.StyledLine(line[1], a.role(clistyle.RoleText)))
	}
}

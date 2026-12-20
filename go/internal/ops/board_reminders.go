package ops

import (
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type reminderBoard struct {
	other                     otherRules
	team                      reminderTeam
	rules                     []reminderRule
	selected, problem, notice string
	hidden                    int
	reading, saving, multiple bool
	list, snapshots           tui.Rect
	draft                     *reminderDraft
	hits                      []reminderHit
	detail                    tui.ScrollState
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
		p.notice = ""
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
	return !p.reading && !p.saving && p.problem == "" && p.team.room != ""
}

// Find jumps within the loaded team. Keep the board's selection and any
// parked draft intact until the user chooses a result.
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
					p.notice = ""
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
	if p.editing() {
		a.reminderEvent(tui.Event{Kind: tui.EventKey, Key: k})
		return
	}
	// Respect the keycaps painted by the shell without dispatching actions
	// belonging to a hidden agent or Activity row.
	if name, ok := eventName(k); ok {
		action := a.bindings()[name]
		if action != nil && !action.Retired {
			switch {
			case uiIs(action, "Agents", "Activity"):
				a.reminders = nil
				a.workspaceAction(action.UI.action)
				return
			case uiIs(action, "WorkspaceSnapshots", "OpenWeb"):
				if a.stripEnabled() {
					a.workspaceAction(action.UI.action)
				}
				return
			}
		}
		if name == "i" && a.tab == TabAgents && a.driverKeys != nil && (action == nil || action.Retired) {
			a.showDriverKeys()
			return
		}
	}
	if k.Modifiers == tui.KeyModControl && k.Code == tui.CharKey('p') {
		a.openGoTo()
		return
	}
	if k.Modifiers.Intersects(tui.KeyModControl | tui.KeyModAlt) {
		return
	}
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
	case tui.KeyEnter:
		a.reminderAction('e')
	case tui.KeyChar:
		a.reminderAction(k.Code.Char)
	}
}

func (p *reminderBoard) editing() bool { return p != nil && p.draft != nil && p.draft.shown }

func (a *boardApp) reminderAction(key rune) {
	p := a.reminders
	switch key {
	case 'o':
		if p.other.open || p.ready() && len(p.other.rows) > 0 {
			p.other.open = !p.other.open
			p.list, p.hits = tui.Rect{}, nil
		}
	case '1', '2', '3':
		a.reminders = nil
		if key == '3' {
			a.flow.open = true
			return
		}
		a.selectTab(OpsTab(key - '1'))
	case 'q':
		a.quit = true
	case '?':
		a.openHelp(false)
	case 'j':
		p.moveActive(1)
	case 'k':
		p.moveActive(-1)
	case '[', ']', 'r':
		if p.reading || p.saving {
			return
		}
		if p.draft != nil && key != 'r' {
			if p.other.open {
				a.say("Draft kept · Esc then d")
				return
			}
			p.notice = "Resume or discard your draft before switching teams."
			return
		}
		if key != 'r' && !p.multiple {
			return
		}
		p.notice = ""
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
	default:
		if !p.other.open {
			a.reminderEditAction(key)
		}
	}
}

func (a *boardApp) reminderEditAction(key rune) {
	p := a.reminders
	switch key {
	case '/':
		a.findReminder()
	case 'n', 'e', ' ', 'x':
		if !p.ready() {
			return
		}
		i := p.index()
		var r reminderRule
		if key != 'n' {
			if i < 0 {
				return
			}
			r = p.rules[i]
		}
		if p.draft != nil {
			if p.draft.room == p.team.room && p.draft.original.id == r.id && p.draft.toggle == (key == ' ') && p.draft.deleting == (key == 'x') {
				p.notice = ""
				p.draft.shown = true
				return
			}
			p.notice = "Resume your draft with d or discard it first."
			return
		}
		p.notice = ""
		p.draft = newReminderDraft(p.team, r, key)
		a.reminderDraft = p.draft
	case 'd':
		if p.draft != nil && !p.reading {
			p.notice = ""
			p.draft.shown = true
		}
	}
}

func (a *boardApp) reminderShellMouse(m tui.MouseEvent, at tui.Position) bool {
	if m.Kind != tui.MouseMoved && !left(m, tui.MouseDown) {
		return false
	}
	hit := func(area tui.Rect, click func()) bool {
		if !area.Contains(at) {
			return false
		}
		if m.Kind == tui.MouseMoved {
			a.pointerCue = area
		} else {
			click()
		}
		return true
	}
	if hit(a.goToHit, a.openGoTo) {
		return true
	}
	for _, tab := range a.tabHits {
		if tab.tab < 3 && hit(tab.area, func() { a.reminderAction('1' + rune(tab.tab)) }) {
			return true
		}
	}
	if !a.stripEnabled() {
		return false
	}
	return hit(a.reminders.snapshots, a.openRecovery) ||
		a.webArea != nil && hit(*a.webArea, func() { a.workspaceAction("OpenWeb") }) ||
		a.driverChipArea != nil && a.driverKeys != nil && hit(*a.driverChipArea, a.showDriverKeys)
}

func (a *boardApp) reminderMouse(m tui.MouseEvent) {
	p := a.reminders
	if p.editing() {
		a.reminderEvent(tui.Event{Kind: tui.EventMouse, Mouse: m})
		return
	}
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
					p.notice = ""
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
	if p.editing() {
		if a.menu != nil {
			a.renderMenu(b, body)
		} else {
			a.paintReminderDraft(b, body)
		}
		return
	}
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
	paintSectionRule(b, takeTop(&area, 1), title, tui.StyledLine(note, a.role(clistyle.RoleMuted)), !a.modalOpen(), a.look)
	busy := p.reading || p.saving
	ready := p.ready()
	if ready && !p.other.open && len(p.other.rows) > 0 {
		a.paintOtherEntry(b, takeTop(&area, 1))
	}
	list := takeTop(&area, satSub16(area.Height, 1))
	if ready && p.other.open {
		a.paintOtherRules(b, list)
	} else if ready && p.index() >= 0 {
		a.paintReminderList(b, list)
	} else {
		a.paintReminderStatus(b, list)
	}
	if !busy && !area.IsEmpty() {
		if !a.paintReminderButtons(b, area, ready) && !p.other.open && !a.modalOpen() && a.notice == nil {
			// Keep the row actions available even when the result needs
			// the footer's notice chip on a narrow terminal.
			footer = (&boardNotice{text: p.notice, wide: true}).paint(b, footer, a.look)
		}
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
	if p.other.open && !p.reading && !p.saving {
		if ready && len(p.other.rows) > 0 {
			hints = append(hints, keyHint{"↑↓", "rule"})
		}
		hints = append(hints, keyHint{"r", "refresh"})
		if p.multiple && p.draft == nil {
			hints = append(hints, keyHint{"[ ]", "team"})
		}
		if _, ok := p.activeDetail().OverflowPosition(); ok {
			hints = append(hints, keyHint{"PgUp/PgDn", "details"})
		}
	} else if !p.reading && !p.saving {
		selected := ready && p.index() >= 0
		if p.draft != nil {
			hints = append(hints, keyHint{"d", "resume draft"})
		} else if selected {
			hints = append(hints, keyHint{"↑↓", "rule"})
		}
		if selected {
			hints = append(hints, keyHint{"/", "find"})
		}
		if ready && p.draft == nil {
			if selected {
				hints = append(hints, keyHint{"⏎", "edit"})
			}
			hints = append(hints, keyHint{"n", "new"})
		}
		hints = append(hints, keyHint{"r", "refresh"})
		if p.multiple && p.draft == nil {
			hints = append(hints, keyHint{"[ ]", "team"})
		}
		if selected && p.draft == nil {
			hints = append(hints, keyHint{"Space", "toggle"}, keyHint{"x", "delete"})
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
	text, role := "No reminders. Press n to create one.", clistyle.RoleMuted
	switch {
	case p.reading:
		text = "⠋ Loading reminders…"
	case p.saving:
		text = "⠋ Saving reminder…"
	case p.problem != "":
		text, role = p.problem, clistyle.RoleBlocked
	case p.draft != nil:
		text = "No reminders. Press d to resume your draft."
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

// paintReminderButtons reports whether the notice fit alongside the controls.
func (a *boardApp) paintReminderButtons(b *tui.Buffer, area tui.Rect, ready bool) bool {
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
	} else if p.draft != nil {
		add("d Resume draft", 'd')
	} else if ready {
		add("+ New", 'n')
		if i := p.index(); i >= 0 {
			add("Edit", 'e')
			add("Delete", 'x')
			if p.rules[i].enabled {
				add("Disable", ' ')
			} else {
				add("Enable", ' ')
			}
		}
	}
	// Keep retry and team navigation independent of the last rule's name.
	if !ready {
		add("Refresh", 'r')
	}
	const prev, next = "‹ Team", "Team ›"
	if p.multiple && p.draft == nil && int(area.Width) >= buttonWidth(prev)+1+buttonWidth(next) {
		add(prev, '[')
		add(next, ']')
	}
	notice := p.notice
	if p.other.open {
		notice = ""
	}
	noticeWidth := clistyle.DisplayWidth(notice)
	inline := noticeWidth <= int(area.Width)
	if !inline {
		noticeWidth = 0
	}
	room := func(label string) bool {
		return int(area.Width) >= buttonWidth(label)+1+noticeWidth
	}
	if ready && room("Refresh") {
		add("Refresh", 'r')
	}
	if ready && !p.other.open && len(p.rules) > 0 && room("Find") {
		add("Find", '/')
	}
	if inline {
		tui.PaintLeft(b, area, tui.StyledLine(notice, a.role(clistyle.RoleMuted)))
	}
	return inline
}

func (a *boardApp) paintReminderList(b *tui.Buffer, area tui.Rect) {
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
	tree := takeTop(&area, uint16(listHeight))
	p.list = tree
	width := int(tree.Width)
	nameWidth := max(1, width-6)
	if width >= 42 {
		nameWidth = min(34, width/2, width-8-clistyle.DisplayWidth("After compaction")-1)
	}
	// Clipped and duplicate names can look identical. Number only those
	// rows and keep the stored name and ID for the editor and hit targets.
	numbered := func(i int) bool {
		return clistyle.DisplayWidth(p.rules[i].title())+3 > nameWidth || p.duplicateTitle(i)
	}
	line := func(row tui.Rect, id, state, when string, active bool, role clistyle.Role) {
		name := takeLeft(&row, uint16(nameWidth))
		tui.PaintLeft(b, name, tui.StyledLine(fit(id, nameWidth), a.role(role)))
		tui.PaintLeft(b, takeLeft(&row, 8), tui.StyledLine(state, a.role(role)))
		tui.PaintLeft(b, row, tui.StyledLine(fit(when, int(row.Width)), a.role(clistyle.RoleMuted)))
		if active {
			b.SetStyle(tui.NewRect(name.X, name.Y, tree.Width, name.Height), a.look.selection())
		}
	}
	if tree.Height >= 3 {
		name := " NAME"
		if len(rows) >= int(tree.Height) {
			name += "  " + itoa(selected+1) + "/" + itoa(len(p.rules))
		}
		line(takeTop(&tree, 1), name, "STATE", "TRIGGER", false, clistyle.RoleMuted)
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
			line(row, marker+title, r.state(), r.when(), index == selected, clistyle.RoleText)
			p.hits = append(p.hits, reminderHit{row, 0, r.id})
		}
	}
	a.paintReminderDetail(b, area, p.rules[selected], numbered(selected))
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
	if r.compact {
		field("Trigger", "After compaction · Claude and Codex")
	} else {
		field("Cron", r.cron+"  ·  "+r.zone)
	}
	field("Message", r.prompt)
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

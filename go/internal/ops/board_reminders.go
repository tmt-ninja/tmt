package ops

import (
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type reminderBoard struct {
	team                      reminderTeam
	rules                     []reminderRule
	selected, problem, notice string
	hidden                    int
	reading, saving           bool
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

func (a *boardApp) reminderKey(k tui.KeyEvent) {
	p := a.reminders
	if p.editing() {
		a.reminderEvent(tui.Event{Kind: tui.EventKey, Key: k})
		return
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
		a.reminders = nil
	case tui.KeyUp:
		p.move(-1)
	case tui.KeyDown:
		p.move(1)
	case tui.KeyPageUp, tui.KeyPageDown:
		p.detail.Input(tui.Event{Kind: tui.EventKey, Key: k})
	case tui.KeyHome:
		p.move(-len(p.rules))
	case tui.KeyEnd:
		p.move(len(p.rules))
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
		p.move(1)
	case 'k':
		p.move(-1)
	case '[', ']', 'r':
		if p.draft != nil && key != 'r' {
			p.notice = "Resume or discard your draft before switching teams."
			return
		}
		step := 0
		if key == '[' {
			step = -1
		} else if key == ']' {
			step = 1
		}
		a.loadReminders(p.team.room, step)
	case 'n', 'e', ' ', 'x':
		if p.reading || p.saving || p.problem != "" || p.team.room == "" {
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
			p.draft.shown = true
		}
	}
}

func (a *boardApp) reminderMouse(m tui.MouseEvent) {
	p := a.reminders
	if p.editing() {
		a.reminderEvent(tui.Event{Kind: tui.EventMouse, Mouse: m})
		return
	}
	if p.detail.Input(tui.Event{Kind: tui.EventMouse, Mouse: m}) {
		return
	}
	if m.Kind == tui.MouseScrollUp {
		p.move(-1)
		return
	}
	if m.Kind == tui.MouseScrollDown {
		p.move(1)
		return
	}
	at := tui.Position{X: m.Column, Y: m.Row}
	for _, h := range p.hits {
		if !h.area.Contains(at) {
			continue
		}
		if m.Kind == tui.MouseMoved {
			a.pointerCue = h.area
		}
		if left(m, tui.MouseDown) {
			if h.id != "" {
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
	if p.editing() {
		a.paintReminderDraft(b, body)
		return
	}
	area := body
	title := "Reminders"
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
		note += " · " + itoa(p.hidden) + " other rules"
	}
	if p.problem != "" || p.reading {
		note = ""
	}
	paintSectionRule(b, takeTop(&area, 1), title, tui.StyledLine(note, a.role(clistyle.RoleMuted)), !a.modalOpen(), a.look)
	hints := []keyHint{{"[ ]", "team"}, {"r", "refresh"}}
	status := p.problem
	if p.reading {
		status = "⠋ Loading reminders…"
	}
	if p.saving {
		status = "⠋ Saving reminder…"
	}
	if p.draft != nil {
		hints = []keyHint{{"d", "resume draft"}, {"r", "refresh"}}
		if status == "" && p.index() >= 0 {
			hints = append(hints, keyHint{"↑↓", "rule"})
		}
	} else if status == "" {
		hints = append(hints, keyHint{"n", "new"})
		if p.index() >= 0 {
			hints = append(hints, keyHint{"↑↓", "rule"}, keyHint{"⏎", "edit"}, keyHint{"Space", "toggle"}, keyHint{"x", "delete"})
		}
	}
	tail := []keyHint{{"?", "help"}, {"Esc", "back"}}
	tui.PaintLeft(b, footer, paintHints(fitHints(hints, tail, int(footer.Width)), a.look, clistyle.RoleAccent))
	if area.Height > 0 {
		list := takeTop(&area, area.Height-1)
		if status != "" {
			role := clistyle.RoleMuted
			if p.problem != "" {
				role = clistyle.RoleBlocked
			}
			tui.PaintLeft(b, takeTop(&list, 1), tui.StyledLine(" "+status, a.role(role)))
		} else if p.index() < 0 {
			empty := " No reminders. Press n to create one."
			if p.draft != nil {
				empty = " No reminders. Press d to resume your draft."
			}
			tui.PaintLeft(b, takeTop(&list, 1), tui.StyledLine(empty, a.role(clistyle.RoleMuted)))
		} else {
			a.paintReminderList(b, list)
		}
		a.paintReminderButtons(b, area, status == "")
	}
	if a.modalOpen() {
		a.renderBoardOverlays(b, body)
	}
}

func (a *boardApp) paintReminderButtons(b *tui.Buffer, area tui.Rect, ready bool) {
	p := a.reminders
	add := func(label string, k rune) {
		w := clistyle.DisplayWidth(label) + 2
		if int(area.Width) < w {
			return
		}
		r := takeLeft(&area, uint16(w))
		tui.PaintLeft(b, r, tui.StyledLine(" "+label+" ", a.look.keycap(false)))
		p.hits = append(p.hits, reminderHit{r, k, ""})
		takeLeft(&area, 1)
	}
	if p.draft != nil {
		if !p.reading {
			add("d Resume draft", 'd')
		}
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
	// Leave room for feedback on narrow terminals. The team and refresh
	// shortcuts remain in the footer when their buttons cannot fit.
	room := func(labels ...string) bool {
		needed := clistyle.DisplayWidth(p.notice)
		for _, label := range labels {
			needed += clistyle.DisplayWidth(label) + 3
		}
		return int(area.Width) >= needed
	}
	if p.draft == nil && room("‹ Team", "Team ›") {
		add("‹ Team", '[')
		add("Team ›", ']')
	}
	if room("Refresh") {
		add("Refresh", 'r')
	}
	tui.PaintLeft(b, area, tui.StyledLine(fit(p.notice, int(area.Width)), a.role(clistyle.RoleMuted)))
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
	width := int(tree.Width)
	nameWidth := max(1, width-9)
	if width >= 42 {
		nameWidth = min(34, width/2, width-8-clistyle.DisplayWidth("After compaction")-1)
	}
	line := func(row tui.Rect, id, state, when string, active bool, role clistyle.Role) {
		name := takeLeft(&row, uint16(nameWidth))
		tui.PaintLeft(b, name, tui.StyledLine(fit(id, nameWidth), a.role(role)))
		tui.PaintLeft(b, takeLeft(&row, 8), tui.StyledLine(state, a.role(role)))
		tui.PaintLeft(b, row, tui.StyledLine(when, a.role(clistyle.RoleMuted)))
		if active {
			b.SetStyle(tui.NewRect(name.X, name.Y, tree.Width, name.Height), a.look.selection())
		}
	}
	if tree.Height >= 3 {
		line(takeTop(&tree, 1), " NAME", "STATE", "TRIGGER", false, clistyle.RoleMuted)
	}
	if tree.Height > 0 {
		start := max(0, cursor-int(tree.Height)+1)
		if rows[start] >= 0 && tree.Height > 1 {
			rows[start] = -rows[start] - 1
		}
		for _, index := range rows[start:] {
			if tree.IsEmpty() {
				break
			}
			row := takeTop(&tree, 1)
			if index < 0 {
				tui.PaintLeft(b, row, tui.StyledLine(" ▾ "+p.team.label(p.rules[-index-1].target), a.role(clistyle.RoleMuted)))
				continue
			}
			r := p.rules[index]
			state, marker := "Off", "   "
			if r.enabled {
				state = "On"
			}
			if index == selected {
				marker = "▌  "
			}
			line(row, marker+r.title(), state, r.when(), index == selected, clistyle.RoleText)
			p.hits = append(p.hits, reminderHit{row, 0, r.id})
		}
	}
	a.paintReminderDetail(b, area, p.rules[selected])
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

func (a *boardApp) paintReminderDetail(b *tui.Buffer, area tui.Rect, r reminderRule) {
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
	field("Rule ID", r.id)
	if len(lines) > int(area.Height) {
		field("Revision", strconv.FormatUint(r.revision, 10))
	}
	p.detail.Update(area, len(lines), nil)
	title := r.title() + "  /  " + p.team.label(r.target)
	note := "Revision " + strconv.FormatUint(r.revision, 10)
	if position, ok := p.detail.OverflowPosition(); ok {
		note = "PgUp/PgDn · " + position
		if sectionNeeded(title, clistyle.DisplayWidth(note)) > int(header.Width) {
			visible, _, _ := strings.Cut(position, " · ")
			note = "PgUp/PgDn · " + visible
		}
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

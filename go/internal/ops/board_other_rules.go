package ops

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type otherRule struct {
	id, title, kind, mode, state               string
	revision                                   uint64
	last, matches, seats, run, queued, skipped string
}

type otherRules struct {
	rows          []otherRule
	selected      string
	open, missing bool
	detail        tui.ScrollState
}

func readOtherRule(item any) (otherRule, bool) {
	kind, _ := Str(Path(item, "trigger", "kind"))
	if kind != "timer" && !(kind == "hook" && Path(item, "trigger", "matcher") == "polling") {
		return otherRule{}, false
	}
	id, _ := Str(Path(item, "id"))
	title, _ := Str(Path(item, "name"))
	if title == "" {
		title = id
	}
	mode, _ := Str(Path(item, "mode"))
	rev, _ := U64(Path(item, "revision"))
	on, ok := Bool(Path(item, "enabled"))
	state := "Off"
	if on {
		state = "On"
	}
	if !ok || rev == 0 || mode != "observe" && mode != "enforce" {
		return otherRule{}, false
	}
	return otherRule{
		id: id, title: singleLine(title), kind: kind, mode: capitalize(mode), state: state, revision: rev,
		last: "—", matches: "—", seats: "—", run: "—", queued: "—", skipped: "—",
	}, true
}

// Only publish a complete response matching this exact definition snapshot.
func joinOtherCounts(rows []otherRule, room string, doc any) bool {
	items, ok := Arr(Path(doc, "items"))
	start, startOK := U64(Path(doc, "fromMs"))
	end, endOK := U64(Path(doc, "throughMs"))
	if !ok || len(items) != len(rows) || Path(doc, "teamId") != room || !startOK || !endOK || end < start || end-start != 86400000 {
		return false
	}
	byID := make(map[string]any, len(items))
	for _, item := range items {
		id, _ := Str(Path(item, "id"))
		if id == "" || byID[id] != nil {
			return false
		}
		byID[id] = item
	}
	updated := slices.Clone(rows)
	for i := range updated {
		r := &updated[i]
		item, ok := byID[r.id].(*Object)
		if !ok || item.Get("kind") != r.kind || item.Get("revision") != Num(r.revision) {
			return false
		}
		for _, k := range []string{"matches", "matchingSeats", "run", "queued", "skipped", "lastRunMs"} {
			if !item.Has(k) {
				return false
			}
			if n, ok := U64(item.Get(k)); item.Get(k) != nil && (!ok || n > 9007199254740991) {
				return false
			}
		}
		if r.kind == "hook" {
			if item.Get("matches") == nil && item.Get("matchingSeats") == nil {
				continue
			}
			matches, _ := U64(item.Get("matches"))
			seats, _ := U64(item.Get("matchingSeats"))
			if seats < 2 || seats > matches {
				return false
			}
			r.matches, r.seats = strconv.FormatUint(matches, 10), strconv.FormatUint(seats, 10)
			continue
		}
		last, hasLast := U64(item.Get("lastRunMs"))
		if hasLast {
			if last > end || last%60000 != 0 {
				return false
			}
			r.last = time.UnixMilli(int64(last)).UTC().Format("02 Jan 2006 15:04 UTC")
		}
		if item.Get("run") == nil && item.Get("queued") == nil && item.Get("skipped") == nil {
			continue
		}
		run, _ := U64(item.Get("run"))
		queued, qOK := U64(item.Get("queued"))
		skipped, sOK := U64(item.Get("skipped"))
		if !hasLast || last < start || !qOK || !sOK || run == 0 || queued+skipped > run {
			return false
		}
		r.run, r.queued, r.skipped = strconv.FormatUint(run, 10), strconv.FormatUint(queued, 10), strconv.FormatUint(skipped, 10)
	}
	copy(rows, updated)
	return true
}

func (p *reminderBoard) activeDetail() *tui.ScrollState {
	if p.other.open && p.ready() {
		return &p.other.detail
	}
	return &p.detail
}

func (p *reminderBoard) moveActive(delta int) {
	if p.other.open {
		p.other.move(delta)
	} else {
		p.move(delta)
	}
}

func (o *otherRules) index() int {
	return slices.IndexFunc(o.rows, func(r otherRule) bool { return r.id == o.selected })
}

func (o *otherRules) selectID(id string) {
	if o.selected != id {
		o.detail = tui.ScrollState{}
		o.selected = id
	}
}

func (o *otherRules) move(delta int) {
	if len(o.rows) == 0 {
		o.selectID("")
		return
	}
	i := min(max(0, o.index()+delta), len(o.rows)-1)
	o.selectID(o.rows[i].id)
}

func (a *boardApp) paintOtherEntry(b *tui.Buffer, row tui.Rect) {
	p := a.reminders
	label := " o  Other rules  " + itoa(len(p.other.rows)) + " "
	button := takeLeft(&row, uint16(clistyle.DisplayWidth(label)))
	tui.PaintLeft(b, button, tui.StyledLine(label, a.look.keycap(false)))
	p.hits = append(p.hits, reminderHit{button, 'o', ""})
	if row.Width >= 13 {
		tui.PaintLeft(b, row, tui.StyledLine("  Read only", a.role(clistyle.RoleMuted)))
	}
}

func (r otherRule) metrics() string {
	if r.kind == "hook" {
		return r.matches + " matches   " + r.seats + " matching seats"
	}
	return r.run + " run   " + r.queued + " queued   " + r.skipped + " skipped"
}

func (a *boardApp) paintOtherRules(b *tui.Buffer, area tui.Rect) {
	p := a.reminders
	o := &p.other
	if len(o.rows) == 0 {
		tui.PaintLeft(b, area, tui.StyledLine(" No hooks or timers.", a.role(clistyle.RoleMuted)))
		return
	}
	selected := o.index()
	if selected < 0 {
		return
	}
	width := int(area.Width)
	nameWidth := max(1, width-6)
	const columns = 7 + 10 + 9 // state, mode and type
	if width >= 40 {
		nameWidth = min(30, width-columns)
		if width >= 76 {
			nameWidth = min(nameWidth, width-columns-32)
		}
	}
	metricsWidth := width - nameWidth - columns
	// Use the same column positions for every row and its heading.
	line := func(row tui.Rect, name, state, mode, kind, metrics, last string, heading bool) {
		role := clistyle.RoleText
		if heading {
			role = clistyle.RoleMuted
		}
		cell := func(w int, text string, role clistyle.Role) {
			tui.PaintLeft(b, takeLeft(&row, uint16(w)), tui.StyledLine(fit(text, w), a.role(role)))
		}
		cell(nameWidth, name, role)
		stateRole := role
		if !heading {
			var mark string
			mark, stateRole = enabledMark(state == "On")
			state = mark + " " + state
		}
		cell(7, " "+state, stateRole)
		if width < 40 {
			return
		}
		cell(10, mode, clistyle.RoleMuted)
		cell(9, kind, clistyle.RoleMuted)
		if metricsWidth >= 32 {
			if metricsWidth >= 56 {
				cell(metricsWidth-22, metrics, role)
				cell(22, last, clistyle.RoleMuted)
			} else {
				cell(metricsWidth, metrics, role)
			}
		}
	}
	heading := takeTop(&area, 1)
	if o.missing {
		tui.PaintLeft(b, heading, tui.StyledLine(" Counts unavailable · r", a.role(clistyle.RoleBlocked)))
	} else {
		name := "  NAME"
		if metricsWidth < 32 {
			name = "  RULES · 24H"
		}
		line(heading, name, "STATE", "MODE", "TYPE", "LAST 24H", "LAST RUN (UTC)", true)
	}
	height := min(len(o.rows), max(1, int(area.Height)/2))
	list := takeTop(&area, uint16(height))
	p.list = list
	start := max(0, selected-height+1)
	for i := start; i < len(o.rows) && !list.IsEmpty(); i++ {
		r := o.rows[i]
		row := takeTop(&list, 1)
		p.hits = append(p.hits, reminderHit{row, 0, r.id})
		marker := "  "
		if i == selected {
			marker = "▌ "
		}
		kind := "Timer"
		if r.kind == "hook" {
			kind = "Polling"
		}
		line(row, marker+r.title, r.state, r.mode, kind, r.metrics(), strings.TrimSuffix(r.last, " UTC"), false)
		if i == selected {
			b.SetStyle(row, a.look.selection())
		}
	}
	a.paintOtherDetail(b, area, nameWidth, selected)
}

func (a *boardApp) paintOtherDetail(b *tui.Buffer, area tui.Rect, nameWidth, selected int) {
	o := &a.reminders.other
	muted := a.role(clistyle.RoleMuted)
	r := o.rows[selected]
	title := "Timer"
	if r.kind == "hook" {
		title = "Polling hook"
	}
	var lines []string
	field := func(label, value string) {
		gutter := 16
		if area.Width < 60 {
			gutter = 11
		}
		lines = append(lines, reminderLines(" "+label+strings.Repeat(" ", max(2, gutter-len(label)))+value, area.Width)...)
	}
	field("Mode", r.mode+" · "+r.state)
	if area.Width < 60 && clistyle.DisplayWidth(r.metrics()) < int(area.Width) {
		lines = append(lines, " "+r.metrics())
	} else if r.kind == "hook" {
		field("Matches", r.matches)
		field("Matching seats", r.seats)
	} else {
		field("Run", r.run)
		field("Queued", r.queued)
		field("Skipped", r.skipped)
	}
	field("Last run", r.last)
	if r.kind == "timer" {
		// Queue acceptance provides no evidence that a seat woke.
		field("Woke", "—")
	}
	if clistyle.DisplayWidth(r.title)+2 > nameWidth {
		field("Name", r.title)
	}
	field("Rule ID", singleLine(r.id))
	if r.kind == "hook" && r.matches == "—" && !o.missing {
		lines = append(lines, reminderLines(" Counts need two matching seats.", area.Width)...)
	}
	if r.kind == "timer" && r.queued != "—" {
		lines = append(lines, reminderLines(" Queued means accepted for delivery.", area.Width)...)
	}
	header := takeTop(&area, 1)
	o.detail.Update(area, len(lines), nil)
	note := itoa(selected+1) + "/" + itoa(len(o.rows))
	if pos, ok := o.detail.OverflowPosition(); ok {
		if sectionNeeded(title, clistyle.DisplayWidth(note+" · PgUp/PgDn "+pos)) <= int(header.Width) {
			note += " · PgUp/PgDn " + pos
		} else {
			note += " ↕"
		}
	}
	paintSectionRule(b, header, title, tui.StyledLine(note, muted), false, a.look)
	for _, line := range lines[o.detail.Offset():] {
		if area.IsEmpty() {
			break
		}
		tui.PaintLeft(b, takeTop(&area, 1), tui.StyledLine(line, a.role(clistyle.RoleText)))
	}
}

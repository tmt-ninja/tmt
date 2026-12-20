package ops

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type planChip struct {
	area  tui.Rect
	field int
	value string
}

// Choice fields show the other values before a click. On a compact
// display a single-value control retains its arrow affordances.
func (f *orchPlanForm) paintChoices(b *tui.Buffer, a *boardApp, r tui.Rect, field int, hot bool) bool {
	options := planOptions(field)
	pad := 1
	need := len(options)*3 - 1
	for _, v := range options {
		need += len(v)
	}
	if need > int(r.Width) {
		pad = 0
		need -= len(options)
	}
	if need > int(r.Width) {
		return false
	}
	for _, v := range options {
		label := " " + v + strings.Repeat(" ", pad)
		rect := tui.NewRect(r.X, r.Y, uint16(len(label)), 1)
		f.options = append(f.options, planChip{rect, field, v})
		selected := f.values[field].String() == v
		style := a.role(clistyle.RoleMuted)
		if selected {
			label = (cardGlyph{ascii: a.asciiGlyphs}).pick("•", "*") + label[1:]
			style = a.role(clistyle.RoleAccent).Patch(a.look.wash(clistyle.RoleAccent, 14)).WithModifier(tui.ModifierBold)
			if hot {
				style = a.look.focusStyle()
			}
		}
		if rect == a.pointerCue {
			style = style.WithModifier(tui.ModifierUnderlined)
		}
		tui.PaintLeft(b, rect, tui.StyledLine(label, style))
		r.X = rect.Right() + 1
	}
	return true
}

// Changes stay in this child editor until Use hours. Even then only the
// parent's text changes; its preview is still the sole route to a write.
type planHours struct {
	anchor, zone string
	weeks        int
	days         [7]bool
	allDay       bool
	always       bool
	minutes      [2]int
	day          int
	state        tui.DialogState
	hits         tui.DialogHits
	targets      []hourTarget
}

type hourTarget struct {
	area         tui.Rect
	field, value int
}

const (
	hoursDays = iota
	hoursRepeat
	hoursKind
	hoursStart
	hoursEnd
)

func editPlanHours(text, monday, zone string) (*planHours, string) {
	h := &planHours{anchor: monday, zone: zone, weeks: 1, minutes: [2]int{9 * 60, 18 * 60}}
	h.state.Focus = tui.Focus{Kind: tui.FocusField, Index: hoursDays}
	v, err := planSchedule(text)
	const invalid = "Pick a recurring preset first, or edit the schedule text."
	if err != "" {
		return nil, invalid
	}
	switch Path(v, "kind") {
	case "always", "daily":
		for i := range h.days {
			h.days[i] = true
		}
		if Path(v, "kind") == "always" {
			h.allDay = true
			h.always = true
			return h, ""
		}
	case "weekly":
		h.anchor, _ = Str(Path(v, "anchorDate"))
		if _, bad := time.Parse(time.DateOnly, h.anchor); bad != nil {
			return nil, invalid
		}
		weeks, _ := U64(Path(v, "intervalWeeks"))
		if weeks != 1 && weeks != 2 {
			return nil, invalid
		}
		h.weeks = int(weeks)
		days, _ := Arr(Path(v, "weekdays"))
		for _, d := range days {
			n, _ := U64(d)
			if n < 1 || n > 7 || h.days[n-1] {
				return nil, invalid
			}
			h.days[n-1] = true
		}
	case "once":
		return nil, "One-off schedule. Edit the text or choose a recurring preset."
	default:
		return nil, invalid
	}
	h.allDay, _ = Bool(Path(v, "allDay"))
	if !h.allDay {
		for i, field := range []string{"start", "end"} {
			clock, _ := Str(Path(v, field))
			t, bad := time.Parse("15:04", clock)
			if bad != nil || clock != t.Format("15:04") {
				return nil, invalid
			}
			h.minutes[i] = 60*t.Hour() + t.Minute()
		}
	}
	return h, ""
}

func hoursClock(minute int) string { return fmt.Sprintf("%02d:%02d", minute/60, minute%60) }

func (h *planHours) schedule() (string, string) {
	var days []string
	for i, on := range h.days {
		if on {
			days = append(days, strconv.Itoa(i+1))
		}
	}
	if len(days) == 0 {
		return "", "Pick at least one start day."
	}
	span := "all-day"
	if !h.allDay {
		if h.minutes[0] == h.minutes[1] {
			return "", "Use different times or All day."
		}
		span = hoursClock(h.minutes[0]) + " " + hoursClock(h.minutes[1])
	}
	if len(days) == 7 && h.weeks == 1 {
		if h.always && h.allDay {
			return "always", ""
		}
		return "daily " + span, ""
	}
	return fmt.Sprintf("weekly %s %d %s %s", h.anchor, h.weeks, strings.Join(days, ","), span), ""
}

func (h *planHours) dialog() tui.Dialog {
	return tui.Dialog{Title: "Days & hours   /   " + singleLine(h.zone), Kind: tui.DialogForm, Placement: tui.PlacementCenter, Buttons: []tui.Button{tui.PrimaryButton("Use hours"), tui.SecondaryButton("Back")}, Hints: "↑↓ move · ←→ adjust · Esc back"}
}

func (h *planHours) fields() []tui.FieldKind {
	fields := []tui.FieldKind{tui.FieldChoice, tui.FieldChoice, tui.FieldChoice, tui.FieldChoice, tui.FieldChoice}
	if h.allDay {
		return fields[:3]
	}
	return fields
}

func (h *planHours) change(field, value int) {
	h.state.Focus = tui.Focus{Kind: tui.FocusField, Index: field}
	switch field {
	case hoursDays:
		h.day = value
		h.days[value] = !h.days[value]
	case hoursRepeat:
		h.weeks = value
	case hoursKind:
		h.allDay = value == 1
	case hoursStart, hoursEnd:
		i := field - hoursStart
		h.minutes[i] = (h.minutes[i] + value + 1440) % 1440
	}
}

func (h *planHours) event(f *orchPlanForm, event tui.Event) {
	d := h.dialog()
	var response tui.DialogInput
	switch event.Kind {
	case tui.EventKey:
		key := event.Key
		if key.Kind == tui.KeyRelease || key.Modifiers.Intersects(tui.KeyModAlt|tui.KeyModControl) {
			return
		}
		if h.state.Focus.Kind == tui.FocusField {
			field := h.state.Focus.Index
			switch {
			case key.Code.Kind == tui.KeyEnter:
				response = tui.DialogInput{Kind: tui.DialogInputChoose}
			case key.Code == tui.CharKey(' ') && field == hoursDays:
				h.change(hoursDays, h.day)
				return
			case key.Code.Kind == tui.KeyChar && key.Code.Char >= '1' && key.Code.Char <= '7':
				h.change(hoursDays, int(key.Code.Char-'1'))
				return
			case key.Code.Kind == tui.KeyLeft || key.Code.Kind == tui.KeyRight || key.Code == tui.CharKey(' '):
				delta := 1
				if key.Code.Kind == tui.KeyLeft {
					delta = -1
				}
				switch field {
				case hoursDays:
					h.day = (h.day + delta + 7) % 7
				case hoursRepeat:
					h.change(field, 3-h.weeks)
				case hoursKind:
					if h.allDay {
						h.change(field, 0)
					} else {
						h.change(field, 1)
					}
				default:
					step := 15
					if key.Modifiers.Contains(tui.KeyModShift) {
						step = 60
					}
					h.change(field, delta*step)
				}
				return
			case field >= hoursStart && (key.Code.Kind == tui.KeyPageUp || key.Code.Kind == tui.KeyPageDown):
				step := 60
				if key.Code.Kind == tui.KeyPageDown {
					step = -60
				}
				h.change(field, step)
				return
			}
		}
		if response.Kind != tui.DialogInputChoose {
			response = agentDialogKey(&h.state, d.Kind, key, h.fields(), d.Buttons, -1)
		}
	case tui.EventMouse:
		if !left(event.Mouse, tui.MouseDown) {
			return
		}
		at := tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}
		for _, c := range h.targets {
			if c.area.Contains(at) && c.field < len(h.fields()) {
				h.change(c.field, c.value)
				return
			}
		}
		if h.hits.Outer.IsEmpty() {
			return
		}
		response = h.state.Mouse(event.Mouse, h.hits, d.Buttons)
	default:
		return
	}
	switch {
	case response.Kind == tui.DialogInputCancel || response.Kind == tui.DialogInputChoose && response.Index == 1:
		f.hours = nil
	case response.Kind == tui.DialogInputChoose:
		value, msg := h.schedule()
		if msg != "" {
			return
		}
		f.values[2] = tui.NewEditor(value)
		f.issue = ""
		f.hours = nil
	}
}

func (h *planHours) areas(body tui.Rect) tui.ModalAreas {
	areas := fieldDialogAreas(h.dialog(), body, [2]uint16{78, 19}, 5)
	if areas.Content.Width < 28 || areas.Content.Height < 5 {
		return tui.ModalAreas{}
	}
	return areas
}

func (h *planHours) paint(b *tui.Buffer, a *boardApp, body tui.Rect) {
	d := h.dialog()
	areas := h.areas(body)
	h.targets = h.targets[:0]
	if areas.Content.IsEmpty() {
		h.hits = tui.DialogHits{}
		a.deckText(b, takeTop(&body, 1), "Resize to edit · Esc to go back", clistyle.RoleMuted)
		return
	}
	h.hits = d.Paint(areas, &h.state, b, tui.DialogLook{Theme: a.look.Theme, Depth: a.look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(b, areas, false)
	r := h.hits.Content
	focus := -1
	if h.state.Focus.Kind == tui.FocusField {
		focus = h.state.Focus.Index
	} else {
		a.focusButton(b, h.hits, h.state.Focus.Index, clistyle.RoleAccent)
	}
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	chip := func(line *tui.Rect, field, val int, text string, selected, highlight bool) {
		w := uint16(clistyle.DisplayWidth(text))
		if line.Width < w {
			return
		}
		box := tui.NewRect(line.X, line.Y, w, 1)
		style := a.role(clistyle.RoleMuted).Patch(a.look.wash(clistyle.RoleMuted, 7))
		if selected {
			style = a.role(clistyle.RoleAccent).Patch(a.look.wash(clistyle.RoleAccent, 16)).WithModifier(tui.ModifierBold)
		}
		if highlight {
			style = a.look.focusStyle()
		}
		if box == a.pointerCue {
			style = style.WithModifier(tui.ModifierUnderlined)
		}
		tui.PaintLeft(b, box, tui.StyledLine(text, style))
		h.targets = append(h.targets, hourTarget{box, field, val})
		used := min(line.Width, w+1)
		line.X += used
		line.Width -= used
	}
	labelW := min(12, int(r.Width)-41)
	if labelW < 8 {
		labelW = 0
	}
	lineFor := func(index int, label string) tui.Rect {
		row := takeTop(&r, 1)
		if labelW == 0 {
			return row
		}
		ink := clistyle.RoleMuted
		lead := "  "
		if index == focus {
			ink = clistyle.RoleAccent
			lead = glyph.pick("› ", "> ")
		}
		a.deckText(b, row, lead+label, ink)
		row.X += uint16(labelW)
		row.Width -= uint16(labelW)
		return row
	}
	if r.Height >= 11 {
		note := "  Start days     1–7 toggle   ·   Space select"
		if a.asciiGlyphs {
			note = "  Start days     1-7 toggle   /   Space select"
		}
		a.deckText(b, takeTop(&r, 1), note, clistyle.RoleMuted)
	}
	days := lineFor(0, "Days")
	wide := days.Width >= 48
	medium := days.Width >= 34
	for i, day := range []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"} {
		mark := glyph.pick("·", "-")
		if h.days[i] {
			mark = glyph.pick("✓", "+")
		}
		if !medium {
			day = day[:1]
		}
		word := mark + day
		if wide {
			word = " " + word + " "
		}
		chip(&days, hoursDays, i, word, h.days[i], focus == hoursDays && h.day == i)
	}
	if r.Height >= 10 {
		takeTop(&r, 1)
	}
	repeat := lineFor(hoursRepeat, "Repeat")
	for i, name := range []string{"Weekly", "Every 2 weeks"} {
		mark := " "
		if h.weeks == i+1 {
			mark = glyph.pick("•", "*")
		}
		chip(&repeat, hoursRepeat, i+1, mark+name+" ", h.weeks == i+1, focus == hoursRepeat && h.weeks == i+1)
	}
	if h.weeks == 2 {
		a.deckText(b, repeat, " from "+h.anchor, clistyle.RoleMuted)
	}
	kind := lineFor(hoursKind, "Hours")
	for i, name := range []string{"Timed", "All day"} {
		mark := " "
		selected := (i == 1) == h.allDay
		if selected {
			mark = glyph.pick("•", "*")
		}
		chip(&kind, hoursKind, i, mark+name+" ", selected, focus == hoursKind && selected)
	}
	if !h.allDay {
		if r.Height >= 8 {
			takeTop(&r, 1)
		}
		for i, label := range []string{"Start", "End"} {
			row := lineFor(i+hoursStart, label)
			if labelW == 0 {
				a.deckText(b, row, label[:1], clistyle.RoleMuted)
				row.X += 2
				row.Width -= 2
			}
			for _, delta := range []int{-60, -15, 0, 15, 60} {
				word := fmt.Sprintf("%+d", delta)
				if delta == 0 {
					word = " " + hoursClock(h.minutes[i]) + " "
				}
				if delta == 60 {
					word = "+1h"
				} else if delta == -60 {
					word = "-1h"
				}
				if wide || medium {
					word = " " + word + " "
				}
				chip(&row, i+hoursStart, delta, word, delta == 0, delta == 0 && focus == i+hoursStart)
			}
			if i == 1 && h.minutes[0] > h.minutes[1] && row.Width >= 7 {
				a.deckText(b, row, " +1 day", clistyle.RoleWaiting)
			}
		}
	}
	if r.Height >= 5 {
		takeTop(&r, 1)
	}
	if r.Height >= 4 {
		h.paintBand(a, b, takeTop(&r, 2))
	}
	daysOn := 0
	for _, on := range h.days {
		if on {
			daysOn++
		}
	}
	summary := fmt.Sprintf("%s · All day", orchPlural(daysOn, "day"))
	if !h.allDay {
		duration := (1440 + h.minutes[1] - h.minutes[0]) % 1440
		summary = fmt.Sprintf("%s · %dh %02dm", orchPlural(daysOn, "day"), duration/60, duration%60)
		if h.minutes[1] < h.minutes[0] {
			summary += " · next day"
		}
	}
	ink := clistyle.RoleWorking
	if _, problem := h.schedule(); problem != "" {
		summary = problem
		ink = clistyle.RoleWaiting
	}
	a.deckText(b, areas.Status, summary, ink)
	if r.Height > 0 {
		tip := "Enter updates draft · Esc back"
		if focus == hoursDays && r.Width < 48 {
			tip = "1–7 toggle days · Space select"
		}
		if focus == hoursStart || focus == hoursEnd {
			tip = "← → 15 min · Shift + ← → 1 hour"
		}
		a.deckText(b, takeTop(&r, 1), tip, clistyle.RoleMuted)
	}
}

func (h *planHours) paintBand(a *boardApp, b *tui.Buffer, r tui.Rect) {
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	start, end := h.minutes[0], h.minutes[1]
	width := int(r.Width) - 4
	for x := range width {
		minute := x * 1440 / width
		on := h.allDay || (start < end && start <= minute && minute < end) || (start > end && (minute >= start || minute < end))
		ink, mark := clistyle.RoleDim, glyph.pick("─", "-")
		if on {
			ink, mark = clistyle.RoleAccent, glyph.pick("━", "=")
		}
		if !h.allDay && start > end && minute < end {
			ink, mark = clistyle.RoleWaiting, glyph.pick("┅", "+")
		}
		b.SetString(r.X+2+uint16(x), r.Y+1, mark, a.role(ink))
	}
	for i := range 5 {
		b.SetString(r.X+2+uint16(i*(width-2)/4), r.Y, fmt.Sprintf("%02d", i*6), a.role(clistyle.RoleMuted))
	}
}

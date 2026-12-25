package ops

import (
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The scoped idle-alert editor's drawing (idle_alert_editor/surface.rs and
// its impact preview). Loading, keys, saving and the lane read join with
// the input port; this keeps the open editor's held state.

var idlePresets = [4]string{"15m", "30m", "1h", "2h"}

const idleInvalid = "✕ invalid · use a time like 20m or 2h"

type idleEditor struct {
	room, name    string
	config        *Config
	enabled       bool
	after         tui.Editor
	focus, choice int
	pending       bool
	reopened      bool
	notice        *string
	// Values saved elsewhere for fields also edited in this draft.
	savedAlert, savedAfter string
	// owner tells a stale lane result from this editor's; shown is false
	// while a kept draft or a running save is closed.
	owner uint64
	shown bool
	// readable, hits, area and editorWidth are this frame's paint records.
	readable    bool
	hits        []idleHit
	area        *tui.Rect
	editorWidth uint16
}

// draft is the edited setting, or why it is invalid.
func (e *idleEditor) draft() (IdleAlert, bool) {
	if e.config == nil {
		return IdleAlert{}, false
	}
	preview, err := e.config.PreviewSetting(&e.name, "idle_alert.after", e.after.String())
	if err != nil {
		return IdleAlert{}, false
	}
	setting, err := preview.IdleAlert(e.name)
	if err != nil {
		return IdleAlert{}, false
	}
	setting.Enabled = e.enabled
	return setting, true
}

// impact previews who the draft would stop alerting.
func (a *boardApp) idleImpact(e *idleEditor, draft IdleAlert, valid bool) []string {
	snapshot := a.snapshot()
	if snapshot == nil {
		return []string{"? Current activity unavailable."}
	}
	var squad *OpsSquad
	for index := range snapshot.Roster.Squads {
		if each := &snapshot.Roster.Squads[index]; each.RoomID == e.room && each.Name == e.name {
			squad = each
		}
	}
	if squad == nil {
		return []string{"Checking squad activity…"}
	}
	lines := []string{"? No lead observed; no idle alert can be sent."}
	if squad.Lead != nil {
		if lead := snapshot.Roster.Members[*squad.Lead]; lead != nil {
			lines[0] = "Tells *" + lead.Name + " once when a member stays idle longer than After. Not sent while it waits on you or rests (hold)."
		}
	}
	if squad.Observation != ObservationComplete || a.activityStale() {
		return append(lines, "? Current activity unavailable; preview kept read-only.")
	}
	var alerted []*OpsMember
	for _, id := range sortedKeys(squad.MemberStates) {
		if squad.MemberStates[id].IdleOver {
			if member := snapshot.Roster.Members[id]; member != nil {
				alerted = append(alerted, member)
			}
		}
	}
	if e.config == nil {
		return lines
	}
	original, err := e.config.IdleAlert(e.name)
	now := a.nowMS
	named := func(member *OpsMember) string {
		age := "?"
		if since := member.Activity.SinceMS; since != nil && *since <= now {
			age = a.clock.age(now, *since)
		}
		lead := ""
		if squad.Lead != nil && *squad.Lead == member.ID {
			lead = "*"
		}
		return lead + member.Name + " (" + age + ")"
	}
	if valid && (err != nil || original != draft) {
		var removed []string
		for _, member := range alerted {
			if !draft.Enabled || member.Activity.SinceMS != nil && now >= *member.Activity.SinceMS && now-*member.Activity.SinceMS < uint64(draft.After.Milliseconds()) {
				removed = append(removed, named(member))
			}
		}
		if len(removed) == 0 {
			return append(lines, "◷ No currently alerted member leaves the threshold.")
		}
		head, verb := "○ Off", "count"
		if draft.Enabled {
			head = "◷ at " + e.after.String()
		}
		if len(removed) == 1 {
			verb = "counts"
		}
		return append(lines, head+": "+strings.Join(removed, ", ")+" no longer "+verb+" as over")
	}
	if len(alerted) == 0 {
		return append(lines, "◷ No members alerted now.")
	}
	var names []string
	for _, member := range alerted {
		names = append(names, named(member))
	}
	return append(lines, "◷ "+strconv.Itoa(len(alerted))+" alerted now: "+strings.Join(names, ", "))
}

// idleChips paints the editor's chips; the overlay owns them.
func (a *boardApp) idleChips(buffer *tui.Buffer, area tui.Rect, options []chipChoice) []tui.Rect {
	for index := range options {
		options[index].id = "choice-" + strconv.Itoa(index)
		options[index].text = " " + options[index].text + " "
		options[index].gap = " "
		options[index].actionable = true
	}
	painted := a.paintChips(buffer, area, []chipGroup{{choices: options}}, a.role(clistyle.RoleMuted), true)
	rects := make([]tui.Rect, len(options))
	for _, hit := range painted {
		if index, err := strconv.Atoi(strings.TrimPrefix(hit.id, "choice-")); err == nil && index < len(rects) {
			rects[index] = hit.area
		}
	}
	return rects
}

// idleHits publishes painted chips as controls; unpainted ones are skipped.
func (e *idleEditor) idleHits(rects []tui.Rect, control func(index int) idleControl) {
	for index, area := range rects {
		if area.Width > 0 && area.Height > 0 {
			e.hits = append(e.hits, idleHit{area: area, control: control(index)})
		}
	}
}

func (a *boardApp) renderIdleEditor(buffer *tui.Buffer, body tui.Rect) {
	e := a.idleEditor
	if e == nil || !e.shown {
		return
	}
	e.hits, e.readable = nil, false
	look := a.look
	escaped := sanitize(clistyle.Escape(e.name))
	modal := tui.Modal{Title: "Idle alert · " + escaped, Placement: tui.PlacementCenter}
	available := e.config != nil
	draft, valid := e.draft()
	invalid := available && !valid
	probe := modal.Areas(body, [2]uint16{66, 18}, true, false)
	var impact []string
	addLine := func(text string) {
		impact = append(impact, noteWrap(sanitize(clistyle.Escape(text)), int(probe.Content.Width))...)
	}
	if e.savedAlert != "" {
		addLine("Alert · saved " + e.savedAlert + " · yours " + idleSwitch(e.enabled))
	}
	if e.savedAfter != "" {
		addLine("After · saved " + e.savedAfter + " · yours " + e.after.String())
	}
	for _, text := range a.idleImpact(e, draft, valid) {
		addLine(text)
	}
	demand := 1
	if available {
		demand = 5 + len(impact)
		if invalid {
			demand++
		}
	}
	extra := 0
	if e.notice != nil {
		extra = 1
	}
	areas := modal.Areas(body, [2]uint16{66, uint16(demand + 4 + extra)}, true, e.notice != nil)
	// The same geometry, placed beside the list rather than over Talk.
	if layout, ok := a.agentsBody(body); ok && layout.placement.list != nil && layout.placement.list.Width >= areas.Outer.Width {
		list := *layout.placement.list
		x := list.X + (list.Width-areas.Outer.Width)/2
		rowEnd := body.Y
		if a.rowsEnd > 0 {
			rowEnd = a.rowsEnd
		}
		y := min(max(areas.Outer.Y, rowEnd), satSub16(body.Bottom(), areas.Outer.Height))
		dx, dy := int(x)-int(areas.Outer.X), int(y)-int(areas.Outer.Y)
		for _, area := range []*tui.Rect{&areas.Outer, &areas.Content, &areas.Footer, &areas.Position, &areas.Status} {
			area.X, area.Y = uint16(max(int(area.X)+dx, 0)), uint16(max(int(area.Y)+dy, 0))
		}
	}
	modal.Paint(areas, buffer, look.Theme, look.Depth)
	band := areas.Outer
	e.area = &band
	a.inputBand = &band
	content := areas.Content
	complete := content.Width >= 40 && int(content.Height) >= demand
	line := func(row int) tui.Rect {
		height := uint16(0)
		if row < int(content.Height) {
			height = 1
		}
		return tui.NewRect(content.X, satAdd16(content.Y, uint16(row)), content.Width, height)
	}
	paint := func(area tui.Rect, text string, role clistyle.Role) {
		tui.PaintLeft(buffer, area, tui.StyledLine(sanitize(clistyle.Escape(text)), look.role(role)))
	}
	if available {
		paint(line(0), "Alert", clistyle.RoleText)
		row := line(0)
		e.idleHits(a.idleChips(buffer, tui.NewRect(row.X+9, row.Y, satSub16(row.Width, 9), row.Height), []chipChoice{
			{text: "● On", selected: e.enabled, cursor: e.focus == 0 && e.enabled, disabled: e.pending},
			{text: "○ Off", selected: !e.enabled, cursor: e.focus == 0 && !e.enabled, disabled: e.pending},
		}), func(index int) idleControl { return idleControl{kind: idleControlOn, index: index} })
		paint(line(1), "After", clistyle.RoleText)
		row = line(1)
		editor := tui.NewRect(row.X+9, row.Y, min(12, satSub16(row.Width, 9)), row.Height)
		field := inputFieldStyle(look, false)
		tui.PaintLeft(buffer, editor, tui.StyledLine(strings.Repeat(" ", int(editor.Width)), field))
		inner := tui.NewRect(editor.X+1, editor.Y, satSub16(editor.Width, 2), editor.Height)
		e.editorWidth = max(inner.Width, 1)
		if editor.Width > 0 && editor.Height > 0 {
			e.hits = append(e.hits, idleHit{area: editor, control: idleControl{kind: idleControlAfter}})
		}
		layout := e.after.Layout(inner.Width)
		layout.Paint(buffer, inner, 0, e.after.Selection(), field, look.selection())
		after := uint64(0)
		if valid {
			after = uint64(draft.After.Seconds())
		}
		var options []chipChoice
		for index, label := range idlePresets {
			options = append(options, chipChoice{text: label, selected: valid && after == [4]uint64{900, 1800, 3600, 7200}[index],
				cursor: e.focus == 1 && e.choice == index+1, disabled: e.pending})
		}
		e.idleHits(a.idleChips(buffer, tui.NewRect(editor.Right()+1, row.Y, satSub16(row.Right(), editor.Right()+1), row.Height), options),
			func(index int) idleControl { return idleControl{kind: idleControlPreset, index: index} })
		if invalid {
			paint(line(2), idleInvalid, clistyle.RoleBlocked)
		}
		start := 3
		if invalid {
			start = 4
		}
		for index, text := range impact {
			paint(line(start+index), text, clistyle.RoleMuted)
		}
	} else {
		text := "✕ Unavailable · close and reopen to retry."
		if e.pending {
			text = "⠋ Loading idle alert…"
		}
		paint(line(0), text, clistyle.RoleMuted)
	}
	if e.notice != nil {
		paint(areas.Status, *e.notice, clistyle.RoleMuted)
	}
	if e.pending {
		text := "⠋ Loading…"
		if available {
			text = "⠋ Saving idle alert…"
		}
		paint(areas.Footer, text, clistyle.RoleMuted)
		e.readable = complete && available
		return
	}
	buttons := []chipChoice{
		{text: "Save", cursor: e.focus == 2 && e.choice == 0, disabled: !(complete && available && !invalid)},
		{text: "Cancel", cursor: e.focus == 2 && e.choice == 1},
		{text: "Discard", cursor: e.focus == 2 && e.choice == 2},
	}
	count := 2
	if e.reopened {
		count = 3
	}
	e.idleHits(a.idleChips(buffer, line(demand-1), buttons[:count]), func(index int) idleControl {
		return idleControl{kind: [...]idleControlKind{idleControlSave, idleControlCancel, idleControlDiscard}[index]}
	})
	e.readable = complete && available
	footer := "Esc close"
	if available {
		footer = "↑↓ row · ←→ choose · type a time · Enter save · Esc cancel"
		if e.focus == 2 && e.choice == 1 {
			footer = "← choose Save · ⏎ cancel"
		}
	}
	paint(areas.Footer, footer, clistyle.RoleMuted)
}

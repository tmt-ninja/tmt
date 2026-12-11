package ops

import (
	"fmt"
	"sort"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The squad's conversation pane body (board/agents_focus/squad.rs),
// key/value rows (board/key_value.rs) and the read-only checklist
// summaries the board paints (board/conversation_checklist.rs). Reading
// and writing lists belongs to S6; usage readings to the rate port; the
// cron view to the cron board reader.

type checklistCounts struct{ todo int }

// checklistSummary is what the board knows of one list.
type checklistSummary struct {
	pending     bool
	counts      *checklistCounts
	unavailable *string
}

type checklistKey struct {
	room   string
	member string // empty for the room's own list
}

func (a *boardApp) roomChecklistLabel(room string) string {
	if summary, ok := a.checklists[checklistKey{room: room}]; ok && summary.counts != nil {
		return fmt.Sprintf("Checklist · %d todo", summary.counts.todo)
	}
	return "Checklist"
}

func checklistChip(summary *checklistSummary) string {
	switch {
	case summary == nil:
	case summary.unavailable != nil:
		return "✕ Checklist"
	case summary.counts != nil && summary.counts.todo > 0:
		return fmt.Sprintf("Checklist %d", summary.counts.todo)
	}
	return "Checklist"
}

// conversationChecklistKey is the selected member's list in its room.
func (a *boardApp) conversationChecklistKey() *checklistKey {
	member := a.selectedMember()
	if member == nil || !member.HasRoom {
		return nil
	}
	return &checklistKey{member.Room, member.Identity}
}

type keyValueRow struct {
	key, value string
	observed   bool
}

func keyValueLine(row keyValueRow, width int, look Look) tui.Line {
	if width < 3 {
		return tui.RawLine(fmtSpaces(width))
	}
	key, value := sanitize(row.key), sanitize(row.value)
	inner := width - 2
	role := clistyle.RoleDim
	if row.observed {
		role = clistyle.RoleText
	}
	valueWidth := min(clistyle.DisplayWidth(value), max(inner-2, 0))
	keyWidth := max(max(inner-(valueWidth+1), 0), min(clistyle.DisplayWidth(key), max(inner-1, 0)))
	valueWidth = max(inner-(keyWidth+1), 0)
	return tui.LineFromSpans(tui.RawSpan(" "),
		tui.StyledSpan(tui.FitLine(key, uint16(keyWidth), tui.TruncateFlow(), clistyle.AlignLeft), look.role(clistyle.RoleMuted)),
		tui.RawSpan(" "),
		tui.StyledSpan(tui.FitLine(value, uint16(valueWidth), tui.TruncateFlow(), clistyle.AlignRight), look.role(role)),
		tui.RawSpan(" "))
}

func fmtSpaces(width int) string { return fmt.Sprintf("%*s", width, "") }

// memberState is a member's STATE words for a pane header.
func (a *boardApp) memberState(target OpsTarget, width int) tui.Line {
	snapshot := a.snapshot()
	row := snapshot.Roster.memberTargetRow(target)
	if row == nil {
		return tui.StyledLine("—", a.role(clistyle.RoleMuted))
	}
	if row.Activity == nil {
		return tui.StyledLine(stateGlyph(nil, a.glyphs())+" unknown", a.role(clistyle.RoleMuted))
	}
	primary, task := a.activityProjection(row, row.Activity.label(a.activityStale(), a.nowMS), width)
	if task != nil {
		primary = append(primary, *task)
	}
	return tui.LineFromSpans(primary...)
}

// memberTargetRow projects one held member without building the tree.
func (r *OpsRoster) memberTargetRow(target OpsTarget) *OpsTreeRow {
	if target.Kind != TargetMember {
		return nil
	}
	member := r.Members[target.Identity]
	if member == nil {
		return nil
	}
	if !target.HasRoom {
		row := treeMemberRow(member, nil, false, r.Observation, nil)
		return &row
	}
	for index := range r.Squads {
		squad := &r.Squads[index]
		if squad.RoomID != target.Room || !containsString(squad.Members, target.Identity) {
			continue
		}
		membership := squad.MemberStates[target.Identity]
		lead := squad.Lead != nil && *squad.Lead == target.Identity
		row := treeMemberRow(member, &squad.RoomID, lead, squad.Observation, &membership)
		return &row
	}
	return nil
}

// paneWriter walks a pane top-down as agents_focus's line, rule and blank do.
type paneWriter struct {
	app    *boardApp
	buffer *tui.Buffer
	area   tui.Rect
	y      uint16
}

func (w *paneWriter) line(bounds tui.Rect, text tui.Line) {
	if w.y < bounds.Bottom() {
		tui.PaintLeft(w.buffer, tui.NewRect(bounds.X, w.y, bounds.Width, 1), text)
		w.y++
	}
}

func (w *paneWriter) rule(title string, note tui.Line) {
	if satSub16(w.area.Bottom(), w.y) < 2 {
		w.y = w.area.Bottom()
		return
	}
	at := tui.NewRect(w.area.X, w.y, w.area.Width, 1)
	if w.y == w.area.Y {
		at = w.app.paintTalkMeasure(w.buffer, at, nil, 0)
	}
	paintSectionRule(w.buffer, at, title, note, false, w.app.look)
	w.y++
}

func (w *paneWriter) blank(bounds tui.Rect) { w.y = min(w.y+1, bounds.Bottom()) }

// neutralLine is Line::styled: the style is the line's, its span keeps none.
func neutralLine(text string, look Look) tui.Line {
	return tui.Line{Spans: []tui.Span{tui.RawSpan(text)}, Style: look.role(clistyle.RoleMuted)}
}

func (a *boardApp) renderSquadPane(w *paneWriter, area tui.Rect, squad *OpsSquad, lead *Object) {
	if area.IsEmpty() {
		return
	}
	look := a.look
	if squad == nil {
		w.line(area, neutralLine(" Squad observation unavailable.", look))
		return
	}
	leadName := "—"
	if lead != nil {
		if name, ok := Str(lead.Get("name")); ok {
			leadName = name
		}
	}
	state := neutralLine("—", look)
	if squad.Lead != nil {
		state = a.memberState(memberTarget(&squad.RoomID, *squad.Lead), max(int(area.Width)-20, 0))
	}
	identity := []tui.Span{tui.StyledSpan(" lead "+singleLine(leadName)+" · ", look.role(clistyle.RoleMuted))}
	identity = append(identity, state.Spans...)
	identity = append(identity, tui.StyledSpan(" · room "+singleLine(squad.Name), look.role(clistyle.RoleMuted)))
	w.line(area, tui.LineFromSpans(identity...))
	if w.y < area.Bottom() {
		label := "—"
		if alert := squad.IdleAlert; alert != nil {
			label = "○ off"
			if alert.Enabled {
				label = "◷ " + idleThreshold(time.Duration(alert.AfterMS)*time.Millisecond)
			}
		}
		tui.PaintLeft(w.buffer, tui.NewRect(area.X, w.y, area.Width, 1), neutralLine(fit(" Idle alert  "+label, int(area.Width)), look))
		w.y++
	}
	w.blank(area)
	if w.y < area.Bottom() {
		row := tui.ButtonRow{Theme: look.Theme, Depth: look.Depth, Align: clistyle.AlignLeft, Active: !a.modal && !a.searching}
		row.Paint(w.buffer, tui.NewRect(area.X, w.y, area.Width, 1), []tui.Button{tui.SecondaryButton(a.roomChecklistLabel(squad.RoomID))})
		w.y++
	}
	w.rule("Board", tui.Line{})
	for _, key := range []string{"task", "pending", "next"} {
		value, _ := Str(Path(lead, "fields", key))
		if w.y < area.Bottom() {
			row := keyValueRow{key: key, value: "—"}
			if value != "" {
				row = keyValueRow{key: key, value: value, observed: true}
			}
			tui.PaintLeft(w.buffer, tui.NewRect(area.X, w.y, area.Width, 1), keyValueLine(row, int(area.Width), look))
			w.y++
		}
	}
	w.blank(area)
	if satSub16(area.Bottom(), w.y) < 2 {
		return
	}
	// Usage readings and the Digest estimate join with their readers.
	w.rule("Usage", neutralLine("last 60m · — tok", look))
	members := map[string]bool{}
	var ids []string
	for _, id := range squad.Members {
		if !members[id] {
			members[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	data := sparkData{nameWidth: 12, shareCaption: "% of squad", buckets: 12}
	for _, id := range ids[:min(len(ids), int(satSub16(area.Bottom(), w.y+1)))] {
		name := "—"
		if member := a.snapshot().Roster.Members[id]; member != nil {
			name = member.Name
		}
		data.rows = append(data.rows, sparkRow{name: " " + name, values: make([]*uint64, 12), total: "—", share: "—"})
	}
	usageWidth := satSub16(area.Width, 1)
	if scene, err := newSparkScene(data, usageWidth, 0, sparkScale(data.rows), false); err == nil {
		if rows := min(scene.rows, satSub16(area.Bottom(), w.y)); rows > 0 {
			rect := tui.NewRect(area.X, w.y, usageWidth, rows)
			layer := tui.EmptyBuffer(rect)
			if _, err := scene.paint(layer, look, nil, nil); err == nil {
				mergeBuffer(w.buffer, layer)
			}
			w.y += rows
		}
	}
	w.blank(area)
	// The cron view joins with its board reader; none reads as unavailable.
	w.rule("Timers", neutralLine("unavailable", look))
	w.line(area, neutralLine(" Timers unavailable.", look))
	w.blank(area)
}

// mergeBuffer is ratatui Buffer::merge: other's cells replace this one's.
func mergeBuffer(buffer, other *tui.Buffer) {
	area := other.Area.Intersect(buffer.Area)
	for y := area.Y; y < area.Bottom(); y++ {
		for x := area.X; x < area.Right(); x++ {
			*buffer.At(x, y) = *other.At(x, y)
		}
	}
}

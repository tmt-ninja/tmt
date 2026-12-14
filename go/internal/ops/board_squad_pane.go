package ops

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/tuicomponents"
)

// The squad's conversation pane body (board/agents_focus/squad.rs),
// key/value rows (board/key_value.rs) and the read-only checklist
// summaries the board paints (board/conversation_checklist.rs). Reading
// and writing lists belongs to S6; usage readings to the rate port; the
// cron view to the cron board reader.

type checklistCounts struct{ links, todo int }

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
	if summary, ok := a.notes.summary(checklistKey{room: room}); ok && summary.counts != nil {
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
	primary, task, todo := a.activityProjection(row, row.Activity.label(a.activityStale(), a.nowMS), width)
	if task != nil {
		primary = append(primary, *task)
	}
	if todo != nil {
		primary = append(primary, *todo)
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

// rule paints a section rule in bounds, or ends bounds when fewer than two
// rows are left for it.
func (w *paneWriter) rule(bounds tui.Rect, title string, note tui.Line) {
	if satSub16(bounds.Bottom(), w.y) < 2 {
		w.y = bounds.Bottom()
		return
	}
	at := tui.NewRect(bounds.X, w.y, bounds.Width, 1)
	if w.y == bounds.Y {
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
		text := " Idle alert  " + label
		tui.PaintLeft(w.buffer, tui.NewRect(area.X, w.y, area.Width, 1), neutralLine(fit(text, int(area.Width)), look))
		if width := clistyle.DisplayWidth(text); squad.IdleAlert != nil && a.selectionVisible() && width <= int(area.Width) && a.idleAlertHover != nil && *a.idleAlertHover == squad.RoomID {
			a.idleHoverArea = ptr(tui.NewRect(area.X, w.y, uint16(width), 1))
		}
		w.y++
	}
	w.blank(area)
	if w.y < area.Bottom() {
		row := tui.ButtonRow{Theme: look.Theme, Depth: look.Depth, Align: clistyle.AlignLeft, Active: !a.modal && !a.searching}
		buttons := row.Paint(w.buffer, tui.NewRect(area.X, w.y, area.Width, 1), []tui.Button{tui.SecondaryButton(a.roomChecklistLabel(squad.RoomID))})
		if len(buttons) > 0 && buttons[0] != nil && a.selectionVisible() {
			a.workspaceActions = append(a.workspaceActions, workspaceActionHit{area: *buttons[0], owner: squadTarget(squad.RoomID), kind: hitRoomChecklist})
		}
		w.y++
	}
	w.rule(area, "Board", tui.Line{})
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
	total, partial, known := a.overviewSquadUsage(squad)
	note := "last 60m · —"
	if known {
		note = "last 60m · " + map[bool]string{true: "~", false: ""}[partial] + sourceTokens(total)
	}
	note += " tok"
	estimate, hasEstimate := a.compactSavingsCaption(a.digestSavings(squad.Members),
		max(int(area.Width)-(clistyle.DisplayWidth("── Usage ")+5+clistyle.DisplayWidth(note)+3), 0))
	if hasEstimate {
		note += " · " + estimate
	}
	w.rule(area, "Usage", neutralLine(note, look))
	members := map[string]bool{}
	var ids []string
	for _, id := range squad.Members {
		if !members[id] {
			members[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	// Positive observations first; unavailable evidence stays distinct from
	// the observed zero rows at the bottom.
	rank := func(id string) (int, uint64) {
		reading, ok := a.overviewMemberUsage(id)
		switch {
		case ok && reading.tokens > 0:
			return 0, reading.tokens
		case !ok:
			return 1, 0
		}
		return 2, 0
	}
	sort.SliceStable(ids, func(i, j int) bool {
		gi, ti := rank(ids[i])
		gj, tj := rank(ids[j])
		return gi < gj || gi == gj && ti > tj
	})
	data := sparkData{nameWidth: 12, shareCaption: "% of squad", buckets: 12}
	for _, id := range ids[:min(len(ids), int(satSub16(area.Bottom(), w.y+1)))] {
		name := "—"
		if member := a.snapshot().Roster.Members[id]; member != nil {
			name = member.Name
		}
		var values []*uint64
		for _, value := range a.overviewMemberTrend(id, 12) {
			if value == nil {
				values = append(values, nil)
			} else {
				values = append(values, ptr(uint64(*value)))
			}
		}
		reading, ok := a.overviewMemberUsage(id)
		data.rows = append(data.rows, sparkRow{name: " " + name, values: values,
			total: tokenLabel(reading, ok), share: shareLabel(reading, ok, total, partial, known)})
	}
	usageWidth := satSub16(area.Width, 1)
	if scene, err := newSparkScene(data, usageWidth, 0, sparkScale(data.rows), false); err == nil {
		if rows := min(scene.rows, satSub16(area.Bottom(), w.y)); rows > 0 {
			rect := tui.NewRect(area.X, w.y, usageWidth, rows)
			layer := tui.EmptyBuffer(rect)
			if _, err := scene.paint(layer, look, nil, nil); err == nil {
				mergeBuffer(w.buffer, layer)
				if a.selectionVisible() {
					for i, id := range ids[:min(len(ids), int(rows)-1)] {
						target := memberTarget(&squad.RoomID, id)
						if a.snapshot().Roster.contains(target) {
							a.workspaceActions = append(a.workspaceActions, workspaceActionHit{area: tui.NewRect(area.X, w.y+1+uint16(i), area.Width, 1), owner: squadTarget(squad.RoomID), kind: hitUsageMember, destination: target})
						}
					}
				}
			}
			w.y += rows
		}
	}
	w.blank(area)
	model := a.projectTimers(&squad.RoomID, "Timers", "")
	timersNote := model.note
	if model.total == 0 && a.cron.cron != nil && a.cron.failure == nil {
		timersNote = ""
	}
	w.rule(area, "Timers", neutralLine(timersNote, look))
	if len(model.rows) == 0 {
		empty := " Timers unavailable."
		if a.cron.cron != nil {
			empty = " No timers in " + squad.Name + " yet."
			if key := a.effectiveKey(a.bindings(), isUI("Timers"), ""); key != "" {
				if instruction := " " + keyLabel(key) + " timers adds one."; clistyle.DisplayWidth(empty)+clistyle.DisplayWidth(instruction) <= int(area.Width) {
					empty += instruction
				}
			}
		}
		w.line(area, neutralLine(empty, look))
	} else {
		for _, row := range model.rows {
			w.line(area, timerRowLine(row, int(area.Width), look))
		}
		if model.total > len(model.rows) {
			w.line(area, neutralLine(" "+tuicomponents.MoreHint{}.Label(uint64(model.total-len(model.rows)), tuicomponents.MoreDirectionTruncated, false), look))
		}
	}
	w.blank(area)
}

func tokenLabel(reading rateReading, ok bool) string {
	if !ok {
		return "—"
	}
	return map[bool]string{true: "~", false: ""}[reading.partial] + sourceTokens(reading.tokens)
}

func shareLabel(reading rateReading, ok bool, total uint64, partial, known bool) string {
	if !ok || !known || total == 0 {
		return "—"
	}
	return map[bool]string{true: "~", false: ""}[reading.partial || partial] +
		strconv.FormatFloat(float64(reading.tokens)/float64(total)*100, 'f', 0, 64) + "%"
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

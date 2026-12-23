package ops

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"github.com/tmt-ninja/tmt/go/internal/tuicomponents"
)

// The squad pane shares the roster projection, token window and command
// owners with the Agents list. Header and crew rows register the rects
// they actually paint, so compact layouts keep the same actions.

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
	// Leave the live conversation and composer room, even in a large squad.
	if area.Height >= 14 {
		area.Height -= min(8, area.Height/4)
	}
	usage := a.squadReadings(squad)
	group := a.group(squad)
	width := int(area.Width)
	model := a.projectTimers(&squad.RoomID, "Timers", "")
	states := a.paintSquadBanner(w, area, squad, group, model)
	accent := look.role(clistyle.RoleAccent)
	bold := look.role(clistyle.RoleText).WithModifier(tui.ModifierBold)
	for _, key := range []string{"task", "pending", "next"} {
		if value, ok := Str(Path(lead, "fields", key)); ok && strings.TrimSpace(value) != "" {
			w.line(area, tui.LineFromSpans(tui.StyledSpan(" "+fit(key, 8), accent), tui.StyledSpan(singleLine(value), bold)))
		}
	}
	if satSub16(area.Bottom(), w.y) < 2 {
		return
	}
	note := "Usage · " + a.liveWindowLabel() + "  " + tokenLabel(rateReading{tokens: usage.total, partial: usage.partial}, usage.known) + " tok"
	if estimate, ok := a.compactSavingsCaption(a.digestSavings(squad.Members), max(width-22-clistyle.DisplayWidth(note), 0)); ok {
		note += " · " + estimate
	}
	w.rule(area, "Crew", tui.StyledLine(note, accent))
	if len(group.ids) == 0 {
		w.line(area, neutralLine(" No members observed.", look))
	} else {
		a.paintSquadCrew(w, area, squad, states, usage, len(model.rows) > 0)
	}
	if len(model.rows) > 0 && satSub16(area.Bottom(), w.y) >= 2 {
		w.rule(area, "Timers", neutralLine(model.note, look))
		for _, row := range model.rows {
			w.line(area, timerRowLine(row, width, look))
		}
		if n := model.total - len(model.rows); n > 0 {
			w.line(area, neutralLine(" "+tuicomponents.MoreHint{}.Label(uint64(n), tuicomponents.MoreDirectionTruncated, false), look))
		}
	}
	w.blank(area)
}

func (a *boardApp) paintSquadBanner(w *paneWriter, area tui.Rect, squad *OpsSquad, group *groupProjection, model timersModel) map[string]string {
	look, width := a.look, int(area.Width)
	owner, active := squadTarget(squad.RoomID), a.selectionVisible()
	muted, accent := look.role(clistyle.RoleMuted), look.role(clistyle.RoleAccent)
	bold := look.role(clistyle.RoleText).WithModifier(tui.ModifierBold)
	title := "room " + singleLine(squad.Name)
	size := itoa(len(group.ids)) + " " + plural(len(group.ids), "member", "members")
	if squad.Observation != ObservationComplete {
		size = "~" + size
	}
	name := "No lead"
	if squad.Lead != nil {
		name = "Lead unavailable"
		if m := a.snapshot().Roster.Members[*squad.Lead]; m != nil {
			name = "✦ " + singleLine(m.Name) + "  ·  lead"
			if squad.LeadRepair != "" {
				name = "▲ " + singleLine(m.Name) + "  ·  lead, " + squad.LeadDoubt
			}
		}
	}
	tall := area.Height >= 13 && width >= 53
	h := uint16(3)
	if tall {
		h = 5
	}
	h = min(h, area.Height)
	band := tui.NewRect(area.X, w.y, area.Width, h)

	x := area.X + 1
	if tall {
		agentPixels(squad.RoomID, func(i int, line string) {
			style := accent
			if i == 0 || i == 4 {
				style = look.role(clistyle.RoleReview)
			}
			tui.PaintLeft(w.buffer, tui.NewRect(x+1, w.y+uint16(i), 10, 1), tui.StyledLine(line, style))
		})
		x += 14
	}
	span := int(area.Right() - x)
	put := func(i uint16, line tui.Line) {
		if i < h {
			tui.PaintLeft(w.buffer, tui.NewRect(x, w.y+i, uint16(span), 1), line)
		}
	}
	put(0, tui.LineFromSpans(tui.StyledSpan(strings.TrimRight(fit(title, max(1, span-clistyle.DisplayWidth(size)-5)), " "), bold), tui.StyledSpan("  ·  "+size, muted)))
	put(1, tui.StyledLine(name, accent))
	if squad.LeadRepair != "" {
		repair := "a lead or you repair it: " + squad.LeadRepair
		if clistyle.DisplayWidth(repair) > span {
			repair = "see tmt ops squad ls for the repair"
		}
		if tall {
			put(3, tui.StyledLine(repair, look.role(clistyle.RoleWaiting)))
		} else if both := name + "  ·  " + repair; clistyle.DisplayWidth(both) <= span {
			put(1, tui.StyledLine(both, accent))
		}
	}
	states := map[string]int{}
	stateByID := map[string]string{}
	for _, m := range group.strip {
		state := "unknown"
		if m.state != nil {
			state = *m.state
		}
		stateByID[m.id] = state
		states[state]++
	}
	if tall {
		// Shrink the legend as a whole so later states are not clipped.
		labels := []string{"blocked", "waiting", "working", "idle", "ended", "shell", "stale", "unknown"}
		var pulse tui.Line
		for _, compact := range []bool{false, true} {
			pulse = tui.Line{}
			for _, state := range labels {
				n := states[state]
				if n == 0 {
					continue
				}
				word := stateGlyph(&state, a.glyphs()) + " " + itoa(n)
				if !compact {
					word += " " + state
				}
				if len(pulse.Spans) > 0 {
					pulse.Spans = append(pulse.Spans, tui.RawSpan("  "))
				}
				pulse.Spans = append(pulse.Spans, tui.StyledSpan(word, look.role(squadStateRole(state)).WithModifier(tui.ModifierBold)))
			}
			if pulse.Width() <= span {
				break
			}
		}
		put(2, pulse)
	}
	if h >= 3 {
		x0 := x
		chip := func(title string, kind workspaceHitKind, role clistyle.Role) {
			text := " " + title + " "
			n := clistyle.DisplayWidth(text)
			if int(x0)+n > int(area.Right()) {
				return
			}
			r := tui.NewRect(x0, band.Bottom()-1, uint16(n), 1)
			style := look.role(role).Patch(look.wash(role, 22)).WithModifier(tui.ModifierBold)
			if look.Depth == clistyle.NoColor {
				style = look.keycap(false)
			}
			tui.PaintLeft(w.buffer, r, tui.StyledLine(text, style))
			if active {
				a.workspaceActions = append(a.workspaceActions, workspaceActionHit{area: r, owner: owner, kind: kind})
			}
			x0 += uint16(n + 1)
		}
		list := a.roomChecklistLabel(squad.RoomID)
		if span < 48 {
			list = "Checklist"
		}
		chip(list, hitRoomChecklist, clistyle.RoleAccent)
		timer := "Timers"
		if a.cron.cron != nil && a.cron.failure == nil {
			timer += " " + itoa(model.total)
		} else if span >= 63 {
			timer += " · unavailable"
		}
		chip(timer, hitSquadTimers, clistyle.RoleReview)
		if alert := squad.IdleAlert; alert != nil {
			status := "off"
			if alert.Enabled {
				status = idleThreshold(time.Duration(alert.AfterMS) * time.Millisecond)
			}
			label := "Idle alert · " + status
			if span < 48 {
				label = "Idle " + status
			}
			chip(label, hitSquadIdle, clistyle.RoleWaiting)
		}
	}
	if h > 1 {
		w.buffer.SetStyle(tui.NewRect(band.X, band.Y, band.Width, h-1), look.wash(clistyle.RoleAccent, 6))
	}
	if tall {
		w.buffer.SetStyle(tui.NewRect(band.X, band.Bottom()-1, 15, 1), look.wash(clistyle.RoleAccent, 6))
	}
	w.y += h
	if tall {
		w.blank(area)
	}
	return stateByID
}

func (a *boardApp) paintSquadCrew(w *paneWriter, area tui.Rect, squad *OpsSquad, stateByID map[string]string, usage *groupUsage, timers bool) {
	width := int(area.Width)
	// Stable ties, with unobserved readings distinct from observed zero.
	rows := append([]groupReading(nil), usage.values...)
	rank := func(v groupReading) int {
		if !v.known {
			return 1
		}
		if v.reading.tokens == 0 {
			return 2
		}
		return 0
	}
	sort.Slice(rows, func(i, j int) bool {
		l, r := rows[i], rows[j]
		if rank(l) != rank(r) {
			return rank(l) < rank(r)
		}
		if l.reading.tokens != r.reading.tokens {
			return l.reading.tokens > r.reading.tokens
		}
		return l.id < r.id
	})
	space := int(satSub16(area.Bottom(), w.y))
	header := space >= 3
	if header {
		space--
	}
	if timers && space >= 6 {
		space -= 3
	}
	if len(rows) > space && space > 1 {
		space--
	}
	shown := rows[:min(space, len(rows))]
	// Keep state and identity first. Task absorbs spare width.
	trend, share, bar, tok := 0, 0, 0, 0
	if width >= 32 {
		tok = 9
	}
	if width >= 42 {
		share = 7
	}
	if width >= 61 {
		trend = 14
	}
	if width >= 88 {
		bar = 12
	}
	left := width - tok - share - trend - bar
	nameW := min(left, min(24, max(6, left/3)))
	stateW := min(12, max(0, left-nameW))
	taskW := left - nameW - stateW
	if taskW < 10 {
		nameW += taskW
		taskW = 0
	}
	cols := crewTracks{name: nameW, state: stateW, task: taskW, trend: trend, tokens: tok, share: share, bar: bar}
	if header {
		cols.paintHeader(a, w, area)
	}
	for i, v := range shown {
		cols.paintMember(a, w, area, squad, v, stateByID[v.id], usage, i)
	}
	if n := len(rows) - len(shown); n > 0 {
		w.line(area, neutralLine(" "+tuicomponents.MoreHint{}.Label(uint64(n), tuicomponents.MoreDirectionTruncated, false), a.look))
	}
}

type crewTracks struct{ name, state, task, trend, tokens, bar, share int }

func crewCell(w *paneWriter, area tui.Rect) func(int, int, string, tui.Style, bool) {
	return func(x, n int, label string, style tui.Style, right bool) {
		if n <= 0 || w.y >= area.Bottom() {
			return
		}
		align := clistyle.AlignLeft
		if right {
			align = clistyle.AlignRight
		}
		r := tui.NewRect(area.X+uint16(x), w.y, uint16(n), 1)
		tui.PaintLeft(w.buffer, r, tui.StyledLine(tui.FitLine(label, uint16(n), tui.TruncateFlow(), align), style))
	}
}
func (c crewTracks) paintHeader(a *boardApp, w *paneWriter, area tui.Rect) {
	muted := a.look.role(clistyle.RoleMuted)
	paint := crewCell(w, area)
	nameW, stateW, taskW, trend, tok, share := c.name, c.state, c.task, c.trend, c.tokens, c.share
	left, width := nameW+stateW+taskW, int(area.Width)
	paint(0, nameW, "   AGENT", muted, false)
	paint(nameW, stateW, "STATE", muted, false)
	paint(nameW+stateW, taskW, "CURRENT TASK", muted, false)
	paint(left, trend, "  "+a.liveWindowLabel()+" TREND", muted, false)
	paint(left+trend, tok, "TOK ", muted, true)
	paint(width-share, share, "SHARE ", muted, true)
	w.y++
}
func (c crewTracks) paintMember(a *boardApp, w *paneWriter, area tui.Rect, squad *OpsSquad, v groupReading, state string, usage *groupUsage, i int) {
	look := a.look
	muted := look.role(clistyle.RoleMuted)
	bold := look.role(clistyle.RoleText).WithModifier(tui.ModifierBold)
	active, owner := a.selectionVisible(), squadTarget(squad.RoomID)
	paint := crewCell(w, area)
	nameW, stateW, taskW, trend, tok, share, bar := c.name, c.state, c.task, c.trend, c.tokens, c.share, c.bar
	left, width := nameW+stateW+taskW, int(area.Width)
	r := tui.NewRect(area.X, w.y, area.Width, 1)
	id := v.id
	target := memberTarget(&squad.RoomID, id)
	role := squadStateRole(state)
	color := look.role(role)

	name := "—"
	if m := a.snapshot().Roster.Members[id]; m != nil {
		name = singleLine(m.Name)
		if active {
			a.workspaceActions = append(a.workspaceActions, workspaceActionHit{area: r, owner: owner, kind: hitUsageMember, destination: target})
		}
	}
	prefix := "   "
	if squad.Lead != nil && *squad.Lead == id {
		prefix = " ✦ "
	}
	paint(0, nameW, prefix+name, bold, false)
	paint(nameW, stateW, stateGlyph(&state, a.glyphs())+" "+state, color, false)
	task, _ := Str(Path(a.snapshot().Rows[target], "task"))
	if task == "" {
		task, _ = Str(Path(a.snapshot().Rows[target], "fields", "task"))
	}
	if taskW > 0 {
		paint(nameW+stateW, taskW-1, singleLine(task), muted, false)
	}
	if trend > 0 {
		var values []*uint64
		for _, n := range a.overviewMemberTrend(id, trend-2) {
			var sample *uint64
			if n != nil {
				sample = ptr(uint64(*n))
			}
			values = append(values, sample)
		}
		scale := sparkScale([]sparkRow{{values: values}})
		var graph strings.Builder
		for _, n := range values {
			graph.WriteString(sparkGlyph(n, scale))
		}
		paint(left, trend, "  "+graph.String(), color, false)
	}
	paint(left+trend, tok, tokenLabel(v.reading, v.known)+" ", providerStyle(look, a.references.agents[id].hue), true)
	if bar > 0 && v.known && usage.total > 0 {
		n := min(bar-2, int(float64(v.reading.tokens)/float64(usage.total)*float64(bar-2)+0.5))
		if v.reading.tokens > 0 {
			n = max(n, 1)
		}
		paint(left+trend+tok+1, bar-2, strings.Repeat("━", bar-2), look.role(clistyle.RoleDim), false)
		paint(left+trend+tok+1, n, strings.Repeat("━", n), color, false)
	}
	paint(width-share, share, shareLabel(v.reading, v.known, usage.total, usage.partial, usage.known)+" ", muted, true)
	if i%2 == 0 {
		w.buffer.SetStyle(r, look.wash(clistyle.RoleAccent, 2))
	}
	w.y++
}

func squadStateRole(state string) clistyle.Role {
	switch state {
	case "blocked":
		return clistyle.RoleBlocked
	case "waiting":
		return clistyle.RoleWaiting
	case "working":
		return clistyle.RoleWorking
	case "idle":
		return clistyle.RoleAccent
	default:
		return activityRole(state)
	}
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

// The pool has no conversation of its own. Show destinations from the
// projected tree only, honoring the current search, scope and visibility.
func (a *boardApp) renderPool(w *paneWriter, area tui.Rect) {
	roster := &a.snapshot().Roster
	rooms := make(map[string]*OpsSquad, len(roster.Squads))
	for i := range roster.Squads {
		sq := &roster.Squads[i]
		rooms[sq.RoomID] = sq
	}
	var people, squads []OpsTreeRow
	for _, r := range a.rows() {
		switch {
		case r.Target.Kind == TargetSquad && rooms[r.Target.Room] != nil:
			squads = append(squads, r)
		case r.Target.Kind == TargetMember && !r.Target.HasRoom:
			people = append(people, r)
		}
	}
	accent := a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	muted := a.role(clistyle.RoleMuted)
	unassigned := "Membership unavailable"
	if roster.complete() {
		n := len(a.group(nil).ids)
		unassigned = itoa(n) + " unassigned"
		if n > 0 && len(people) == 0 {
			unassigned += "  ·  Expand to see agents"
		}
	}
	w.rule(area, "Common pool", tui.StyledLine(unassigned, accent))
	register := func(r OpsTreeRow, stripe bool) {
		line := tui.NewRect(area.X, w.y-1, area.Width, 1)
		if stripe {
			w.buffer.SetStyle(line, a.look.wash(clistyle.RoleAccent, 6))
		}
		if a.moving == nil && !a.searching && a.input == nil {
			a.workspaceActions = append(a.workspaceActions, workspaceActionHit{owner: poolTarget(), destination: r.Target, kind: hitPoolEntry, area: line})
		}
	}
	cols := min(24, max(int(area.Width)/3, 10))
	for i, r := range people {
		if w.y >= area.Bottom() {
			return
		}
		if len(squads) > 0 && int(satSub16(area.Bottom(), w.y)) <= min(5, len(squads)+2) {
			w.line(area, neutralLine(" +"+itoa(len(people)-i)+" more in the list", a.look))
			break
		}

		state := "unknown"
		if r.Activity != nil {
			state = agentSummary(r.State, r.Activity.Waiting, r.Activity.label(a.activityStale(), a.nowMS)).state
		}
		task, _ := Str(Path(a.snapshot().Rows[r.Target], "task"))
		w.line(area, tui.LineFromSpans(tui.StyledSpan(" › "+fit(singleLine(r.Title), cols), accent), tui.StyledSpan(fit(state, 11), a.role(squadStateRole(state))), tui.StyledSpan(singleLine(task), muted)))
		register(r, i%2 == 0)
	}
	if len(squads) == 0 {
		if len(people) == 0 {
			w.line(area, neutralLine(" No agents in this view.", a.look))
		}
		return
	}
	if area.Height > 12 {
		w.blank(area)
	}
	w.rule(area, "Squads", tui.StyledLine("Select a row to open", muted))
	for i, r := range squads {
		if w.y >= area.Bottom() {
			return
		}
		if w.y+1 == area.Bottom() && i+1 < len(squads) {
			w.line(area, neutralLine(" +"+itoa(len(squads)-i)+" more in the list", a.look))
			return
		}
		sq := rooms[r.Target.Room]
		group := a.group(sq)
		counts := map[string]int{}
		for _, m := range group.strip {
			if m.state != nil {
				counts[*m.state]++
			}
		}
		size := itoa(len(group.ids))
		if sq.Observation != ObservationComplete {
			size = "~" + size
		}
		line := tui.LineFromSpans(tui.StyledSpan(" › "+fit(singleLine(r.Title), cols), accent), tui.StyledSpan(fit(size, 4), muted))
		if area.Width >= 64 {
			lead, mark := "—", "✦ "
			if sq.Lead != nil {
				if m := roster.Members[*sq.Lead]; m != nil {
					lead = singleLine(m.Name)
				}
				if sq.LeadRepair != "" {
					lead, mark = lead+" ("+sq.LeadDoubt+")", "▲ "
				}
			}
			line.Spans = append(line.Spans, tui.StyledSpan(mark+fit(lead, min(20, int(area.Width)-55)), a.role(clistyle.RoleText)))
		}
		for _, state := range []string{"blocked", "waiting", "working", "idle"} {
			count := counts[state]
			style := a.role(clistyle.RoleDim)
			if count > 0 {
				style = a.role(squadStateRole(state)).WithModifier(tui.ModifierBold)
			}
			line.Spans = append(line.Spans, tui.StyledSpan(stateGlyph(&state, a.glyphs())+" "+fit(itoa(count), 3), style))
		}

		w.line(area, line)
		register(r, i%2 == 0)
	}
}

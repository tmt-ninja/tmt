package ops

import (
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A row's STATE cell (board/activity.rs, state_cell.rs, team_strip.rs,
// workspace/columns.rs activity_projection) and the table viewport
// (board/scroll.rs). Unread counts and checklist counts join with their
// owners; until then a row has neither.

type activityLabel struct {
	state    string
	age      *string
	at       *uint64
	idleOver bool
	task     *string
}

func (m MemberActivity) label(stale bool, nowMS uint64) activityLabel {
	activity := m.Activity
	state, since := "unknown", (*uint64)(nil)
	switch {
	case stale:
		state, since = "stale", activity.LastMS
	case activity.Phase == PhaseWorking:
		state, since = "working", activity.SinceMS
	case activity.Phase == PhaseIdle:
		state, since = "idle", activity.SinceMS
	case activity.Phase == PhaseEnded:
		state, since = "ended", activity.LastMS
	case activity.Phase == PhaseShell:
		state = "shell"
	case activity.Phase == PhasePaused:
		state = "paused"
	}
	label := activityLabel{state: state, idleOver: m.IdleOver && state == "idle"}
	if since != nil && *since <= nowMS {
		at := *since
		age := requestAge(nowMS, at)
		if state != "working" && state != "idle" {
			age += " ago"
		}
		label.at, label.age = &at, &age
	}
	if m.Task != nil {
		if task := sanitize(*m.Task); task != "" {
			label.task = &task
		}
	}
	return label
}

// The roster can mark a task blocked while the terminal is idle. Keep
// those explicit states visible without attributing a process age to them.
func agentSummary(state *string, waiting bool, observed activityLabel) activityLabel {
	if state != nil && *state == "blocked" {
		return activityLabel{state: "blocked"}
	}
	if waiting {
		return activityLabel{state: "waiting"}
	}
	return observed
}

// fit is the state words and the task that fit width cells.
func (l activityLabel) fit(width int) (string, *string) {
	head := l.state
	if l.age != nil {
		head += " " + *l.age
	}
	if l.task != nil && *l.task != l.state {
		tail := " · " + *l.task
		if clistyle.DisplayWidth(tail) <= max(width-clistyle.DisplayWidth(head), 0) {
			return head, &tail
		}
	}
	switch {
	case clistyle.DisplayWidth(head) <= width:
		return head, nil
	case clistyle.DisplayWidth(l.state) <= width:
		return l.state, nil
	}
	return fit(l.state, width), nil
}

func turnAge(nowMS, sinceMS uint64) string {
	seconds := uint64(0)
	if nowMS > sinceMS {
		seconds = (nowMS - sinceMS) / 1000
	}
	if seconds >= 60 {
		return fmt.Sprintf("%dm%02ds", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%ds", seconds)
}

func (a *boardApp) glyphs() clistyle.Glyphs {
	if a.asciiGlyphs {
		return clistyle.GlyphsASCII
	}
	return clistyle.GlyphsUnicode
}

func memberMark(state *string) (clistyle.Mark, bool) {
	if state == nil {
		return 0, false
	}
	switch *state {
	case "working":
		return clistyle.MarkRunning, true
	case "waiting":
		return clistyle.MarkDecision, true
	case "blocked":
		return clistyle.MarkFailed, true
	case "review":
		return clistyle.MarkReview, true
	case "idle":
		return clistyle.MarkIdle, true
	case "offline", "ended":
		return clistyle.MarkOffline, true
	case "shell":
		return clistyle.MarkShell, true
	case "paused":
		return clistyle.MarkPaused, true
	case "sign-in", "trust":
		return clistyle.MarkDecision, true
	}
	return 0, false
}

func stateGlyph(state *string, glyphs clistyle.Glyphs) string {
	if mark, ok := memberMark(state); ok {
		return mark.Glyph(glyphs)
	}
	return clistyle.MarkWarning.Glyph(glyphs)
}

func stateMark(state *string, look Look, glyphs clistyle.Glyphs) tui.Span {
	role := clistyle.RoleMuted
	if state != nil {
		switch *state {
		case "waiting":
			role = clistyle.RoleWaiting
		case "blocked":
			role = clistyle.RoleBlocked
		}
	}
	return tui.StyledSpan(stateGlyph(state, glyphs), look.role(role))
}

func overMark(glyphs clistyle.Glyphs, look Look) tui.Span {
	glyph := "◷"
	if glyphs == clistyle.GlyphsASCII {
		glyph = clistyle.MarkWarning.Glyph(glyphs)
	}
	return tui.StyledSpan(glyph, look.role(clistyle.RoleWaiting))
}

type stripMember struct {
	id    string
	state *string
	over  bool
}

// teamStrip is each observed member's mark once, the lead first, then the
// idle tag when it fits.
func (a *boardApp) teamStrip(group *groupProjection, width int, look Look, glyphs clistyle.Glyphs, emphasize bool) (tui.Line, bool) {
	ordered, over := group.strip, group.over
	var tag *tui.Span
	if over > 0 {
		span := tui.StyledSpan(fmt.Sprintf("%s %d idle", overMark(glyphs, look).Content, over), look.role(clistyle.RoleWaiting))
		if span.Width()+3 <= width {
			tag = &span
		}
	}
	stripWidth := width
	if tag != nil {
		stripWidth -= tag.Width() + 2
	}
	var spans []tui.Span
	used, running := 0, false
	for index, member := range ordered {
		unread := a.unreadCount(member.id)
		var entry tui.Line
		switch {
		case unread.total > 0:
			entry = *unreadLine(unread, look, glyphs)
		case member.over:
			entry = tui.LineFromSpans(overMark(glyphs, look))
		default:
			mark := stateMark(member.state, look, glyphs)
			if member.state != nil && *member.state == "working" {
				mark.Style = look.role(clistyle.RoleWorking)
			}
			entry = tui.LineFromSpans(mark)
		}
		gap := 0
		if len(spans) > 0 {
			gap = 1
		}
		tail := 0
		if index+1 < len(ordered) {
			tail = 2
		}
		if used+gap+entry.Width()+tail > stripWidth {
			if used+gap < stripWidth {
				if gap > 0 {
					spans = append(spans, tui.RawSpan(" "))
				}
				spans = append(spans, tui.StyledSpan("…", look.role(clistyle.RoleMuted)))
			}
			break
		}
		if gap > 0 {
			spans = append(spans, tui.RawSpan(" "))
		}
		// The unread override uses the same dot as the running state.
		if unread.total > 0 || !member.over && member.state != nil && *member.state == "working" {
			running = true
			if emphasize {
				entry.Spans[0].Style = entry.Spans[0].Style.WithModifier(tui.ModifierBold)
			}
		}
		used += gap + entry.Width()
		spans = append(spans, entry.Spans...)
	}
	if tag != nil {
		spans = append(spans, tui.RawSpan("  "), *tag)
	}
	return tui.LineFromSpans(spans...), running
}

func taskRole(row *OpsTreeRow) clistyle.Role {
	if row.Activity != nil && row.Activity.Task != nil && *row.Activity.Task == "blocked" {
		return clistyle.RoleBlocked
	}
	return clistyle.RoleMuted
}

func activityRole(state string) clistyle.Role {
	switch state {
	case "waiting":
		return clistyle.RoleWaiting
	case "stale", "unknown":
		return clistyle.RoleMuted
	}
	return clistyle.RoleText
}

// activityProjection is a member's STATE spans in width cells: the glyph,
// the activity words, then the task when it fits.
func (a *boardApp) activityProjection(row *OpsTreeRow, label activityLabel, width int) (primary []tui.Span, task *tui.Span, todo *tui.Span) {
	label = a.withWorkingTool(row.Target.Identity, label)
	if width == 0 {
		return nil, nil, a.todoSpan(row, 0, width)
	}
	glyphs := a.glyphs()
	if unread := unreadLine(a.unreadTarget(row.Target), a.look, glyphs); unread != nil {
		used := 0
		for index, part := range unread.Spans {
			content := fit(part.Content, min(clistyle.DisplayWidth(part.Content), max(width-used, 0)))
			if content == "" {
				break
			}
			used += clistyle.DisplayWidth(content)
			role := clistyle.RoleMuted
			if index == 0 {
				role = clistyle.RoleUnread
			}
			primary = append(primary, tui.StyledSpan(content, a.role(role)))
		}
		// The unread words replace the activity word, so a task equal to that
		// word still follows; only a repeat of the shown words is left out.
		shown := ""
		for _, part := range primary[min(1, len(primary)):] {
			shown += part.Content
		}
		if label.task != nil && *label.task != strings.TrimSpace(shown) {
			// A suffix that does not fit whole is dropped, never cut inside a word.
			if tail := " · " + *label.task; clistyle.DisplayWidth(tail) <= width-used {
				span := tui.StyledSpan(tail, a.role(taskRole(row)))
				task = &span
			}
		}
		if task != nil {
			used += task.Width()
		}
		return primary, task, a.todoSpan(row, used, width)
	}
	symbol := stateGlyph(&label.state, glyphs)
	role := activityRole(label.state)
	switch {
	case label.state == "blocked":
		role = clistyle.RoleBlocked
	case label.idleOver:
		symbol, role = overMark(glyphs, a.look).Content, clistyle.RoleWaiting
	case label.state == "working" && a.tab == TabAgents:
		role = clistyle.RoleWorking
	}
	head, tail := label.fit(max(width-(clistyle.DisplayWidth(symbol)+1), 0))
	words := " " + head
	words = fit(words, min(clistyle.DisplayWidth(words), max(width-clistyle.DisplayWidth(symbol), 0)))
	primary = []tui.Span{tui.StyledSpan(symbol, a.role(role))}
	if words != "" {
		wordRole := clistyle.RoleText
		if a.tab == TabAgents && (label.state == "blocked" || label.state == "waiting") {
			wordRole = role
		}
		primary = append(primary, tui.StyledSpan(words, a.role(wordRole)))
	}
	if tail != nil {
		span := tui.StyledSpan(*tail, a.role(taskRole(row)))
		task = &span
	}
	widthOf := func(primary []tui.Span) int {
		used := 0
		for _, span := range primary {
			used += span.Width()
		}
		if task != nil {
			used += task.Width()
		}
		return used
	}
	todo = a.todoSpan(row, widthOf(primary), width)
	// Unknown activity yields its word, never its mark, to a count that would
	// not fit beside it (#7256).
	if todo == nil && label.state == "unknown" && len(primary) == 2 && strings.TrimSpace(primary[1].Content) == label.state {
		if bare := a.todoSpan(row, widthOf(primary[:1]), width); bare != nil {
			primary, todo = primary[:1], bare
		}
	}
	return primary, task, todo
}

// todoSpan is " · N todo" from the held checklist counts, when it fits
// whole after used cells (columns.rs todo_text, row_label).
func (a *boardApp) todoSpan(row *OpsTreeRow, used, width int) *tui.Span {
	var key checklistKey
	switch {
	case row.Target.Kind == TargetMember && row.Target.HasRoom:
		key = checklistKey{room: row.Target.Room, member: row.Target.Identity}
	case row.Target.Kind == TargetSquad:
		key = checklistKey{room: row.Target.Room}
	default:
		return nil
	}
	summary, ok := a.notes.summary(key)
	if !ok || summary.counts == nil || summary.counts.todo == 0 {
		return nil
	}
	text := " · " + itoa(summary.counts.todo) + " todo"
	if key.member == "" {
		text = " · ○ " + itoa(summary.counts.todo) + " todo"
	}
	if used+clistyle.DisplayWidth(text) > width {
		return nil
	}
	span := tui.StyledSpan(text, a.role(clistyle.RoleMuted))
	return &span
}

// scrollOffsets is each pane's first shown line (board/scroll.rs Scrolls).
type scrollOffsets map[Pane]int

func tableViewport(area tui.Rect) int {
	if area.Height >= 2 {
		return int(area.Height) - 1
	}
	return int(area.Height)
}

// showTable paints a table's viewport and, under it, its range line.
func (a *boardApp) showTable(buffer *tui.Buffer, pane Pane, area tui.Rect, content int, paint func(body tui.Rect, offset int)) {
	a.paintViewport(buffer, pane, area, content, indicatorTable, nil, paint)
}

// revealTableRange keeps lines in view.
func (a *boardApp) revealTableRange(pane Pane, from, to int, area tui.Rect) {
	viewport := max(tableViewport(area), 1)
	end := to
	if to-from > viewport {
		end = from + 1
	}
	offset := a.scrolls[pane]
	switch {
	case from < offset:
		offset = from
	case end > offset+viewport:
		offset = end - viewport
	}
	a.scrolls[pane] = offset
}

var _ = strings.Repeat

// activityStale is whether activity reads as stale: the roster read was not
// complete. The refresh deadline joins with the refresh clock.
func (a *boardApp) activityStale() bool {
	snapshot := a.snapshot()
	return snapshot == nil || snapshot.Roster.Observation != ObservationComplete
}

// withWorkingTool names a working agent's running tool after its turn age
// (#8040).
func (a *boardApp) withWorkingTool(identity string, label activityLabel) activityLabel {
	if tool := a.workingToolOf(identity); tool != nil && label.state == "working" {
		age := "· " + singleLine(tool.name)
		if label.age != nil {
			age = *label.age + " " + age
		}
		label.age = &age
	}
	return label
}

package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Activity behaviour card (orchestration/context.rs): how the selected
// agent behaves now, what the selected rule does, or the selected cell.
// Never focused; it reads only the held observation.

type cardSpan struct {
	text string
	role clistyle.Role
	bold bool
}

// cardRow is spans from the left and the rule or setting that caused it,
// dim at the right. An optional row is the first to go on a short card.
type cardRow struct {
	spans    []cardSpan
	cause    *string
	optional bool
}

func labelledRow(label string, spans ...cardSpan) cardRow {
	return cardRow{spans: append([]cardSpan{{fmt.Sprintf("%-10s", label), clistyle.RoleMuted, false}}, spans...)}
}

func plainRow(text string, role clistyle.Role) cardRow {
	return cardRow{spans: []cardSpan{{text, role, false}}}
}

func (r cardRow) because(cause string) cardRow {
	r.cause = &cause
	return r
}

func (r cardRow) optionalRow() cardRow {
	r.optional = true
	return r
}

type cardGlyph struct{ ascii bool }

func (g cardGlyph) pick(unicode, ascii string) string {
	if g.ascii {
		return ascii
	}
	return unicode
}

func (g cardGlyph) mark(mark clistyle.Mark) string {
	if g.ascii {
		return mark.ASCII()
	}
	return mark.Symbol()
}

// orchSelectedMember is the agent selected in the Agents list, else the
// matrix row agent.
func (a *boardApp) orchSelectedMember(snapshot *orchSnapshot) *orchMember {
	members := snapshot.document.members
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetMember && a.selectionVisible() {
		for i := range members {
			if members[i].identityID == selected.Identity {
				return &members[i]
			}
		}
		return nil
	}
	for i := range members {
		if a.orch.selected != nil && members[i].identityID == *a.orch.selected {
			return &members[i]
		}
	}
	return nil
}

func receivingWords(receiving *orchReceiving) string {
	if receiving == nil {
		return "Receiving unavailable"
	}
	switch receiving.mode {
	case receivingBatch:
		return "Receives in batches of " + strings.TrimPrefix(receiving.label(), "batch ")
	case receivingDirect:
		return "Receives every message at once"
	case receivingAuto:
		return "Receives when idle"
	case receivingUrgent:
		return "Receives urgent messages only"
	}
	return "Receives nothing until released"
}

// effectOnOthers is how an agent's receiving reaches the others.
func effectOnOthers(member *orchMember) string {
	receiving := member.effective.receiving.value
	switch {
	case receiving == nil:
		return ""
	case receiving.mode == receivingBatch:
		return "messages to " + member.name + " wait for its next batch"
	case receiving.mode == receivingHold:
		return "messages to " + member.name + " are held"
	}
	return ""
}

// orchDayStart is the local day around the selected time, in Core's zone.
func orchDayStart(snapshot *orchSnapshot) uint64 {
	zone, err := time.LoadLocation(snapshot.document.timeZone)
	if err != nil {
		zone = time.UTC
	}
	at := time.UnixMilli(int64(snapshot.document.atMS)).In(zone)
	return uint64(time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, zone).UnixMilli())
}

// dayStrip is a 24-hour strip of the local day, lit while one of plans
// applies, with ▼ at now.
func dayStrip(snapshot *orchSnapshot, plans []string, width int, glyph cardGlyph) []cardSpan {
	const halfHour = uint64(30 * 60_000)
	start := orchDayStart(snapshot)
	perHour := uint64(1)
	if width >= 10+3+48+3 {
		perHour = 2
	}
	cell := 2 * halfHour / perHour
	at := snapshot.document.atMS
	spans := []cardSpan{{"00 ", clistyle.RoleDim, false}}
	for index := range 24 * perHour {
		from := start + index*cell
		middle := from + cell/2
		lit := slices.ContainsFunc(snapshot.document.timeline, func(slot orchInterval) bool {
			return slot.startMS <= middle && middle < slot.endMS && slices.ContainsFunc(slot.planIDs, func(id string) bool { return slices.Contains(plans, id) })
		})
		text, role := glyph.pick("─", "-"), clistyle.RoleDim
		switch {
		case from <= at && at < from+cell:
			text, role = glyph.pick("▼", "v"), clistyle.RoleText
		case lit:
			text, role = glyph.pick("█", "="), clistyle.RoleAccent
		}
		if last := &spans[len(spans)-1]; last.role == role && last.text != "00 " {
			last.text += text
		} else {
			spans = append(spans, cardSpan{text, role, false})
		}
	}
	return append(spans, cardSpan{" 24", clistyle.RoleDim, false})
}

func orchStateMark(state string) (clistyle.Mark, clistyle.Role) {
	switch state {
	// ● is for working only (#7256): an awake state reads as on.
	case "awake", "focus":
		return clistyle.MarkDone, clistyle.RoleWorking
	case "low":
		return clistyle.MarkIdle, clistyle.RoleMuted
	}
	return clistyle.MarkOffline, clistyle.RoleDim
}

func (a *boardApp) agentCard(snapshot *orchSnapshot, member *orchMember, width int, glyph cardGlyph) (string, []cardRow) {
	effective := member.effective
	source := func(source orchSource) string { return "← " + snapshot.document.sourceLabel(source) }
	var rows []cardRow
	mark, role := orchStateMark(effective.state.value)
	rows = append(rows, labelledRow("State", cardSpan{glyph.mark(mark) + " " + orchFieldValue("state", effective.state.value), role, true}).because(source(effective.state.source)))
	var receives []cardSpan
	switch receiving := effective.receiving.value; {
	case receiving != nil && receiving.mode == receivingBatch:
		beat := glyph.pick("▮", "|") + glyph.pick("───", "---")
		receives = []cardSpan{{strings.Repeat(beat, 8), clistyle.RoleWaiting, false},
			{"  every " + strings.TrimPrefix(receiving.label(), "batch "), clistyle.RoleText, false}}
	case receiving != nil && receiving.mode == receivingHold:
		receives = []cardSpan{{glyph.mark(clistyle.MarkFailed) + " nothing until released", clistyle.RoleBlocked, false}}
	default:
		ink := clistyle.RoleMuted
		if receiving != nil {
			ink = clistyle.RoleText
		}
		receives = []cardSpan{{strings.TrimPrefix(receivingWords(receiving), "Receives "), ink, false}}
	}
	rows = append(rows, labelledRow("Receives", receives...).because(source(effective.receiving.source)))
	sends := []cardSpan{{member.name + " " + glyph.pick("──▶", "->") + " ", clistyle.RoleText, false}}
	switch value := effective.sending.value; value {
	case "leads":
		sends = append(sends, cardSpan{glyph.mark(clistyle.MarkDone) + " leads only", clistyle.RoleWorking, true},
			cardSpan{"    " + glyph.mark(clistyle.MarkFailed) + " members", clistyle.RoleBlocked, false})
	case "paused":
		sends = append(sends, cardSpan{glyph.mark(clistyle.MarkFailed) + " no one", clistyle.RoleBlocked, false})
	default:
		sends = append(sends, cardSpan{glyph.mark(clistyle.MarkDone) + " " + value, clistyle.RoleWorking, false})
	}
	rows = append(rows, labelledRow("Sends", sends...).because(source(effective.sending.source)))
	routine := cardSpan{glyph.mark(clistyle.MarkOffline) + " " + effective.routine.value, clistyle.RoleMuted, false}
	if effective.routine.value == "run" {
		routine = cardSpan{glyph.mark(clistyle.MarkDone) + " run", clistyle.RoleWorking, false}
	}
	rows = append(rows, labelledRow("Routines", routine).because(source(effective.routine.source)))
	if !effective.talkLimit.source.defaulted {
		limit := "no limit"
		if effective.talkLimit.value != nil {
			limit = fmt.Sprintf("%d talks an hour", *effective.talkLimit.value)
		}
		rows = append(rows, labelledRow("Talks", cardSpan{limit, clistyle.RoleText, false}).because(source(effective.talkLimit.source)))
	}
	// The plans active for the agent now, across the local day (#7253).
	if plans := member.activePlans; len(plans) > 0 {
		var names []string
		for _, id := range plans {
			names = append(names, snapshot.document.planName(id))
		}
		rows = append(rows, labelledRow("Active", dayStrip(snapshot, plans, width, glyph)...).because("← "+strings.Join(names, " · ")).optionalRow())
	}
	if effect := effectOnOthers(member); effect != "" {
		rows = append(rows, cardRow{optional: true}, cardRow{spans: []cardSpan{{glyph.pick("→", "->") + " ", clistyle.RoleAccent, false}, {effect, clistyle.RoleText, false}}})
	}
	rows = append(rows, plainRow("No rule selected: this is "+member.name+" right now. Select a rule to see what it does.", clistyle.RoleDim).optionalRow())
	return member.name + " · how it behaves now", rows
}

func (a *boardApp) ruleCard(snapshot *orchSnapshot, plan *orchPlanRow, width int, glyph cardGlyph) (string, []cardRow) {
	at := snapshot.document.atMS
	active := slices.ContainsFunc(snapshot.document.timeline, func(slot orchInterval) bool {
		return slot.startMS <= at && at < slot.endMS && slices.Contains(slot.planIDs, plan.id)
	})
	mark, now, role := clistyle.MarkOffline, "Off", clistyle.RoleMuted
	switch {
	case plan.enabled && active:
		mark, now, role = clistyle.MarkDone, "Active now", clistyle.RoleWorking
	case plan.enabled:
		now = "Not active now"
	}
	rows := []cardRow{{spans: []cardSpan{{glyph.mark(mark) + " " + now, role, true}, {"   " + plan.who + "  ·  " + plan.when, clistyle.RoleText, false}}},
		labelledRow("When", dayStrip(snapshot, []string{plan.id}, width, glyph)...).optionalRow(),
		labelledRow("Sets", cardSpan{plan.sets, clistyle.RoleText, false})}
	bar := glyph.pick("▌", "|")
	var affects []cardSpan
	for _, member := range snapshot.document.members {
		if slices.Contains(member.activePlans, plan.id) {
			affects = append(affects, cardSpan{bar + " ", clistyle.RoleAccent, false}, cardSpan{member.name + "  ", clistyle.RoleText, false})
		}
	}
	if len(affects) == 0 {
		affects = []cardSpan{{"not active now", clistyle.RoleMuted, false}}
	} else {
		affects = append(affects, cardSpan{"    marked " + bar + " in the list and the matrix", clistyle.RoleDim, false})
	}
	rows = append(rows, labelledRow("Affects", affects...), cardRow{optional: true})
	back := "the agent"
	if member := a.orchSelectedMember(snapshot); member != nil {
		back = member.name
	}
	toggle := "turn on"
	if plan.enabled {
		toggle = "turn off"
	}
	rows = append(rows, cardRow{spans: []cardSpan{{"⏎ ", clistyle.RoleText, true}, {"edit   ", clistyle.RoleMuted, false},
		{"Space ", clistyle.RoleText, true}, {toggle + "   ", clistyle.RoleMuted, false},
		{"Esc ", clistyle.RoleText, true}, {"back to " + back + " now", clistyle.RoleMuted, false}}})
	return plan.name + " · what this rule does", rows
}

func (a *boardApp) cellCard(snapshot *orchSnapshot, from, to *orchMember) (string, []cardRow) {
	var rows []cardRow
	route := snapshot.sending.route(from.identityID, to.identityID)
	pair := snapshot.sending.pair(from.identityID, to.identityID)
	count, limit := uint64(0), ""
	if pair != nil {
		count = pair.count
		if pair.limit != nil {
			limit = fmt.Sprintf(" (limit %d/h, shared both ways)", *pair.limit)
		}
	}
	switch {
	case route == nil:
		rows = append(rows, plainRow("Route unavailable", clistyle.RoleMuted))
	case route.verdict == verdictAllowed:
		rows = append(rows, plainRow(fmt.Sprintf("Allowed to send · %d this hour%s", count, limit), clistyle.RoleText))
	case route.verdict == verdictBlocked:
		rows = append(rows, plainRow("Blocked: messages are not sent", clistyle.RoleBlocked))
	default:
		rows = append(rows, plainRow("Needs a person to allow each message", clistyle.RoleWaiting))
	}
	if !to.effective.receiving.source.defaulted {
		rows = append(rows, plainRow(to.name+" "+strings.ToLower(receivingWords(to.effective.receiving.value))+" ← "+snapshot.document.sourceLabel(to.effective.receiving.source), clistyle.RoleText))
	}
	back := "the agent"
	if member := a.orchSelectedMember(snapshot); member != nil {
		back = member.name
	}
	rows = append(rows, plainRow("w full reasoning   a allow now for 1h   Esc back to "+back, clistyle.RoleMuted))
	return from.name + " → " + to.name + " · this cell", rows
}

func (a *boardApp) paintOrchContext(buffer *tui.Buffer, area tui.Rect) {
	snapshot := a.orch.snapshot()
	if area.IsEmpty() || snapshot == nil {
		return
	}
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	width := int(satSub16(area.Width, 2))
	var title string
	var rows []cardRow
	switch from, to := a.matrixSelected(); {
	case a.orch.section == sectionMatrix && from != nil:
		title, rows = a.cellCard(snapshot, from, to)
	case a.orch.section == sectionDeck && a.orch.deck == deckRules && a.orch.selectedPlan() != nil:
		title, rows = a.ruleCard(snapshot, a.orch.selectedPlan(), width, glyph)
	default:
		member := a.orchSelectedMember(snapshot)
		if member == nil {
			return
		}
		title, rows = a.agentCard(snapshot, member, width, glyph)
	}
	// A short card gives up optional rows first; rows that still do not
	// fit fold into one +N more line.
	room := int(satSub16(area.Height, 1))
	for len(rows) > room {
		at := -1
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].optional {
				at = i
				break
			}
		}
		if at < 0 {
			break
		}
		rows = slices.Delete(rows, at, at+1)
	}
	if len(rows) > room && room >= 2 {
		hidden := len(rows) - (room - 1)
		rows = append(rows[:room-1], plainRow(fmt.Sprintf("+%d more  w details", hidden), clistyle.RoleMuted))
	}
	rows = rows[:min(len(rows), room)]
	paintSectionRule(buffer, tui.NewRect(area.X, area.Y, area.Width, 1), title, tui.Line{}, false, a.look)
	for offset, row := range rows {
		line := tui.NewRect(area.X+2, area.Y+1+uint16(offset), satSub16(area.Width, 2), 1)
		var spans []tui.Span
		for _, span := range row.spans {
			style := a.role(span.role)
			if span.bold {
				style = style.WithModifier(tui.ModifierBold)
			}
			spans = append(spans, tui.StyledSpan(sanitize(span.text), style))
		}
		// A row wider than the card ends with … where it is cut (#7256).
		spans = ellipsizedSpans(spans, int(line.Width))
		used := 0
		for _, span := range spans {
			used += span.Width()
		}
		tui.PaintLeft(buffer, line, tui.LineFromSpans(spans...))
		// The cause sits at the right edge when it fits after the text.
		if row.cause != nil {
			cause := sanitize(*row.cause)
			width := clistyle.DisplayWidth(cause)
			room := int(satSub16(line.Width, 1))
			if used+3+width <= room {
				x := line.X + uint16(room-width)
				tui.PaintLeft(buffer, tui.NewRect(x, line.Y, line.X+line.Width-x, 1), tui.StyledLine(cause, a.role(clistyle.RoleDim)))
			}
		}
	}
}

// ellipsizedSpans keeps spans within width; a cut ends with … in the
// style of the span it cuts.
func ellipsizedSpans(spans []tui.Span, width int) []tui.Span {
	total := 0
	for _, span := range spans {
		total += span.Width()
	}
	if total <= width {
		return spans
	}
	room := max(width-1, 0)
	var kept []tui.Span
	for _, span := range spans {
		if span.Width() <= room {
			room -= span.Width()
			kept = append(kept, span)
			continue
		}
		var cut strings.Builder
		for _, r := range span.Content {
			w := clistyle.DisplayWidth(string(r))
			if w > room {
				break
			}
			room -= w
			cut.WriteRune(r)
		}
		kept = append(kept, tui.StyledSpan(cut.String(), span.Style))
		if width > 0 {
			kept = append(kept, tui.StyledSpan("…", span.Style))
		}
		break
	}
	return kept
}

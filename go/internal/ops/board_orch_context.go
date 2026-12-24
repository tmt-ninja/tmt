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
	mode, mark, role := orchReceivingOf(member, a.digestOff())
	if glyph.ascii {
		mark = ""
	}
	because := source(effective.receiving.source)
	if a.digestOff() {
		because = "Digest off"
	}
	rows = append(rows, labelledRow("Receives", cardSpan{strings.TrimSpace(mark + " " + mode), role, true}).because(because))
	if member.nextChangeAtMS != nil {
		rows = append(rows, labelledRow("Next", cardSpan{snapshot.shortTime(*member.nextChangeAtMS), clistyle.RoleAccent, true}))
	}
	if snapshot.sending.routes != nil {
		can, ask, blocked := 0, 0, 0
		for _, other := range snapshot.document.members {
			if other.identityID == member.identityID {
				continue
			}
			route := snapshot.sending.route(other.identityID, member.identityID)
			if route == nil {
				continue
			}
			switch route.verdict {
			case verdictAllowed:
				can++
			case verdictBlocked:
				blocked++
			default:
				ask++
			}
		}
		rows = append(rows, labelledRow("Senders", cardSpan{fmt.Sprintf("%d allowed", can), clistyle.RoleWorking, true}, cardSpan{fmt.Sprintf("   %d ask", ask), clistyle.RoleWaiting, false}, cardSpan{fmt.Sprintf("   %d blocked", blocked), clistyle.RoleBlocked, false}))
	}
	stateMark, stateRole := orchStateMark(effective.state.value)
	rows = append(rows, labelledRow("State", cardSpan{glyph.mark(stateMark) + " " + orchFieldValue("state", effective.state.value), stateRole, true}).because(source(effective.state.source)).optionalRow())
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
	if effect := effectOnOthers(member); effect != "" && !a.digestOff() {
		rows = append(rows, cardRow{optional: true, spans: []cardSpan{{glyph.pick("→", "->") + " ", clistyle.RoleAccent, false}, {effect, clistyle.RoleText, false}}})
	}
	return member.name + "  /  Delivery", rows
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
		labelledRow("Does", cardSpan{ruleMeanings(plan.sets), clistyle.RoleText, false})}
	bar := glyph.pick("▌", "|")
	var affects []cardSpan
	for _, member := range snapshot.document.members {
		if slices.Contains(member.activePlans, plan.id) {
			affects = append(affects, cardSpan{bar + " ", clistyle.RoleAccent, false}, cardSpan{member.name + "  ", clistyle.RoleText, false})
		}
	}
	if len(affects) == 0 {
		affects = []cardSpan{{"not active now", clistyle.RoleMuted, false}}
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
	title := from.name + " → " + to.name
	if from == to {
		return from.name, []cardRow{plainRow("Select a different recipient to inspect a route.", clistyle.RoleMuted)}
	}
	if a.orch.failure != nil || a.orch.unavailable {
		return title, []cardRow{plainRow("Route status unavailable · r retry", clistyle.RoleWaiting)}
	}
	policy := func(r *orchRoute) (string, clistyle.Role) {
		if r == nil {
			return "Unavailable", clistyle.RoleMuted
		}
		source := snapshot.document.sourceLabel(r.policy)
		if r.grantUntilMS != nil {
			source = "Exception until " + snapshot.clockTime(*r.grantUntilMS)
		}
		if source != "" {
			source = "  ←  " + source
		}
		switch r.verdict {
		case verdictAllowed:
			return "Allowed" + source, clistyle.RoleWorking
		case verdictBlocked:
			return "Blocked" + source, clistyle.RoleBlocked
		default:
			return "Ask a person" + source, clistyle.RoleWaiting
		}
	}
	if a.orch.followNow {
		line, ink := "Talks unavailable", clistyle.RoleMuted
		if snapshot.sending.talksRead {
			switch {
			case pair != nil:
				line = fmt.Sprintf("%d talks", pair.count)
				if pair.limit != nil {
					line += fmt.Sprintf(" / %d limit", *pair.limit)
				}
				line += " · 1h, both ways"
				ink = clistyle.RoleText
				if pair.held {
					line, ink = "HELD · "+line, clistyle.RoleWaiting
				}
			case snapshot.sending.talksTruncated:
				line = "Talks unknown · partial report"
			default:
				line = "No talks reported  ·  1h, both ways"
			}
		}
		rows = append(rows, plainRow(line, ink))
	}
	line, ink := policy(route)
	rows = append(rows, plainRow("Send      "+line, ink))
	delivery, _, ink := orchReceivingOf(to, a.digestOff())
	source := snapshot.document.sourceLabel(to.effective.receiving.source)
	if a.digestOff() {
		source = "Digest off"
	}
	if source != "" {
		delivery += "  ←  " + source
	}
	rows = append(rows, plainRow("Receive   "+delivery, ink))
	line, ink = policy(snapshot.sending.route(to.identityID, from.identityID))
	rows = append(rows, plainRow("Reverse   "+line, ink))
	back := "People"
	if a.orch.matrix.heat {
		back = "Permissions"
	}
	action := ""
	if restricted, held := a.matrixActions(); restricted {
		action = "a allow once   "
	} else if held {
		action = "r release   "
	}
	hint := plainRow("w details   "+action+"Esc "+back, clistyle.RoleMuted)
	hint.optional = true
	return title, append(rows, hint)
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
	case a.orch.section == sectionMatrix && a.orch.matrix.heat && from == nil:
		title = "No active pair"
		rows = []cardRow{plainRow("/ switch squad    Esc view permissions", clistyle.RoleMuted)}
	case a.orch.section == sectionMatrix && from != nil:
		title, rows = a.cellCard(snapshot, from, to)
		if a.routeTrialAvailable() && area.Width >= 84 && area.Height >= 4 {
			side := tui.NewRect(area.X+area.Width/2+1, area.Y, area.Width-area.Width/2-1, area.Height)
			area.Width = area.Width/2 - 1
			a.paintRouteInbox(buffer, side, to)
		}
	case a.orch.onPage(deckOwner):
		title, rows = a.ownerReview(snapshot, width)
	case a.orch.onPage(deckJobs):
		title, rows = a.jobCard(snapshot)
	case a.orch.section == sectionDeck && a.orch.deck == deckRules && a.orch.selectedPlan() != nil:
		title, rows = a.ruleCard(snapshot, a.orch.selectedPlan(), width, glyph)
	case a.orch.onPage(deckRules):
		title, rows = a.deliveryOverview(snapshot, width)
	default:
		member := a.orchSelectedMember(snapshot)
		if a.selectedMember() == nil {
			title, rows = a.deliveryOverview(snapshot, width)
		} else if member != nil {
			title, rows = a.agentCard(snapshot, member, width, glyph)
		} else {
			title = "Delivery"
			rows = []cardRow{plainRow("No rule data for this recipient.", clistyle.RoleMuted)}
		}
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
		hint := "w details"
		if a.orch.onPage(deckOwner) {
			hint = "O Owner"
		}
		if a.orch.onPage(deckJobs) {
			hint = "Enter message"
		}
		rows = append(rows[:room-1], plainRow(fmt.Sprintf("+%d more  %s", hidden, hint), clistyle.RoleMuted))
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

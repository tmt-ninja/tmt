package ops

import (
	"fmt"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Activity's matrix projects Core's ordered routes and unordered talk
// pairs (orchestration/route_matrix.rs).

type orchScopeChoice struct {
	scope orchMatrixScope
	title string
}

func (a *boardApp) matrixScopes() []orchScopeChoice {
	var choices []orchScopeChoice
	if snapshot := a.snapshot(); snapshot != nil {
		for _, squad := range snapshot.Roster.Squads {
			if scope := a.workspace.Visibility.Scope; len(scope) > 0 && !slices.Contains(scope, squad.RoomID) {
				continue
			}
			choices = append(choices, orchScopeChoice{orchMatrixScope{room: squad.RoomID}, squad.Name})
		}
	}
	return append(choices, orchScopeChoice{orchMatrixScope{leads: true}, "Leads"}, *a.allRouteScope())
}

// matrixScope is the picked scope; without a pick, the squad of the agent
// selected in the list, else the first squad with an agent in view.
func (a *boardApp) matrixScope() *orchScopeChoice {
	choices := a.matrixScopes()
	if picked := a.orch.matrix.scope; picked != nil {
		for i := range choices {
			if choices[i].scope == *picked {
				return &choices[i]
			}
		}
	}
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetMember && a.selectionVisible() {
		for i := range choices {
			if squad := a.rosterSquad(choices[i].scope.room); !choices[i].scope.leads && squad != nil && slices.Contains(squad.Members, selected.Identity) {
				return &choices[i]
			}
		}
	}
	var overview *orchOverview
	if snapshot := a.orch.snapshot(); snapshot != nil {
		overview = snapshot.document
	}
	for i := range choices {
		squad := a.rosterSquad(choices[i].scope.room)
		if choices[i].scope.leads || squad == nil {
			continue
		}
		if overview == nil || slices.ContainsFunc(overview.members, func(m orchMember) bool { return slices.Contains(squad.Members, m.identityID) }) {
			return &choices[i]
		}
	}
	return nil
}

func (a *boardApp) matrixMembers(snapshot *orchSnapshot) []*orchMember {
	return a.scopedMembers(snapshot, a.matrixScope())
}
func (a *boardApp) scopedMembers(snapshot *orchSnapshot, scope *orchScopeChoice) []*orchMember {
	var members []*orchMember
	var ids []string
	if scope != nil {
		if scope.scope.leads {
			ids = snapshot.sending.leads
		} else if squad := a.rosterSquad(scope.scope.room); squad != nil {
			ids = squad.Members
		}
	}
	var visible map[string]bool
	if ws := a.snapshot(); ws != nil && len(a.workspace.Visibility.Scope) > 0 {
		visible = a.workspace.Visibility.memberIDs(&ws.Roster, ws.Preferences)
	}
	for i := range snapshot.document.members {
		member := &snapshot.document.members[i]
		if visible != nil && !visible[member.identityID] {
			continue
		}
		if scope == nil || scope.scope.all || slices.Contains(ids, member.identityID) {
			members = append(members, member)
		}
	}
	return members
}

// matrixRows is the agent rows the matrix draws, or one for its loading
// or empty line.
func (a *boardApp) matrixRows() uint16 {
	snapshot := a.orch.snapshot()
	if snapshot == nil {
		return 1
	}
	return uint16(min(max(len(a.matrixMembers(snapshot)), 1), 0xffff))
}

// matrixSelected is the selected ordered route.
func (a *boardApp) matrixSelected() (*orchMember, *orchMember) {
	snapshot := a.orch.snapshot()
	if snapshot == nil {
		return nil, nil
	}
	members := a.matrixMembers(snapshot)
	find := func(id *string) *orchMember {
		for _, member := range members {
			if id != nil && member.identityID == *id {
				return member
			}
		}
		return nil
	}
	from := find(a.orch.selected)
	if a.orch.matrix.heat {
		// Never fall back to an arbitrary route when the ranking is empty
		// or a pair aged out between paints.
		to := find(a.orch.target)
		if from == nil || to == nil || !a.orch.followNow || !snapshot.sending.talksRead || a.orch.failure != nil || a.orch.unavailable {
			return nil, nil
		}
		pair := snapshot.sending.pair(from.identityID, to.identityID)
		if pair == nil || pair.count == 0 && !pair.held {
			return nil, nil
		}
		return from, to
	}
	if from == nil && len(members) > 0 {
		from = members[0]
	}
	if from == nil {
		return nil, nil
	}
	to := find(a.orch.target)
	if to == nil {
		to = from
		for _, member := range members {
			if member.identityID != from.identityID {
				to = member
				break
			}
		}
	}
	return from, to
}

func orchReceivingOf(member *orchMember, digestOff bool) (string, string, clistyle.Role) {
	field := member.effective.receiving
	if digestOff {
		return "direct", "✓", clistyle.RoleWorking
	}
	if field.value == nil || !field.available {
		return "unavailable", "—", clistyle.RoleMuted
	}
	value := *field.value
	// ● is for working only (#7256): direct receiving reads as on.
	switch value.mode {
	case receivingDirect:
		return value.label(), "✓", clistyle.RoleWorking
	case receivingAuto:
		return value.label(), "◌", clistyle.RoleMuted
	case receivingBatch:
		return value.label(), "◷", clistyle.RoleMatrixBatch
	case receivingUrgent:
		return value.label(), "▲", clistyle.RoleMatrixUrgent
	}
	return value.label(), "‖", clistyle.RoleWaiting
}

// matrixTile is one cell: ✓ N can send (N this hour), ◷ N waits for a
// batch or a person, ✕ blocked.
func matrixTile(snapshot *orchSnapshot, from, to *orchMember, digestOff, live bool) (string, clistyle.Role, uint64) {
	if from.identityID == to.identityID {
		return "·", clistyle.RoleDim, 0
	}
	route := snapshot.sending.route(from.identityID, to.identityID)
	var pair *orchTalkPair
	if live {
		pair = snapshot.sending.pair(from.identityID, to.identityID)
	}
	count := ""
	var volume uint64
	if pair != nil && pair.count > 0 {
		volume = pair.count
		count = fmt.Sprintf(" %d", volume)
	}
	if route != nil && route.verdict == verdictBlocked {
		return "✕" + count, clistyle.RoleBlocked, volume
	}
	if route == nil {
		return "—", clistyle.RoleMuted, volume
	}
	receiving := to.effective.receiving.value
	waits := pair != nil && pair.held || route.verdict == verdictNeedsPerson ||
		!digestOff && receiving != nil && (receiving.mode == receivingBatch || receiving.mode == receivingHold)
	if waits {
		return "◷" + count, clistyle.RoleMatrixBatch, volume
	}
	if route.grantUntilMS != nil {
		return "✓" + count, clistyle.RoleAccent, volume
	}
	return "✓" + count, clistyle.RoleWorking, volume
}

func (a *boardApp) digestOff() bool {
	status, stale, ok := a.labels.digest()
	return ok && !stale && status.global != nil && !status.global.enabled
}

// matrixActions is what the selected cell offers: a blocked route to allow
// once, a held pair to release.
func (a *boardApp) matrixActions() (restricted, held bool) {
	state := &a.orch
	snapshot := state.snapshot()
	if snapshot == nil || !snapshot.writes || !state.followNow || state.failure != nil || state.unavailable || snapshot.sending.routes == nil || state.matrix.header != matrixHeaderNone {
		return false, false
	}
	from, to := a.matrixSelected()
	if from == nil {
		return false, false
	}
	pair := snapshot.sending.pair(from.identityID, to.identityID)
	held = pair != nil && pair.held
	route := snapshot.sending.route(from.identityID, to.identityID)
	return !held && route != nil && route.verdict == verdictBlocked, held
}

func (a *boardApp) matrixTitle() string {
	name := "all agents"
	if scope := a.matrixScope(); scope != nil {
		name = scope.title
	}
	return "Who can talk to whom · " + name
}

func matrixRow(area tui.Rect, index uint16) tui.Rect {
	height := uint16(0)
	if index < area.Height {
		height = 1
	}
	return tui.NewRect(area.X, area.Y+index, area.Width, height)
}

// ruleMembers are the agents the selected rule applies to, while the
// Rules page is focused.
func (a *boardApp) ruleMembers() []string {
	state := &a.orch
	snapshot, plan := state.snapshot(), state.selectedPlan()
	if !state.onPage(deckRules) || snapshot == nil || plan == nil {
		return nil
	}
	var ids []string
	for _, member := range snapshot.document.members {
		if slices.Contains(member.activePlans, plan.id) {
			ids = append(ids, member.identityID)
		}
	}
	return ids
}

func sendingWord(value string) string {
	if value == "leads" {
		return "leads only"
	}
	return value
}

func (a *boardApp) paintRouteMatrix(buffer *tui.Buffer, area tui.Rect, narrow bool) {
	if area.IsEmpty() {
		return
	}
	state := &a.orch
	state.matrix.narrow = narrow
	focused := state.section == sectionMatrix
	look := a.look
	fit := func(value string, width int, align clistyle.Align) string {
		return clistyle.Fit(sanitize(value), width, align, clistyle.TruncateEnd)
	}
	single := func(y uint16, value string, role clistyle.Role) {
		tui.PaintLeft(buffer, matrixRow(area, y), tui.StyledLine(sanitize(value), look.role(role)))
	}
	paintSectionRule(buffer, matrixRow(area, 0), a.matrixTitle(), tui.Line{}, focused, look)
	state.addHit(matrixRow(area, 0), orchControl{kind: controlSelectSection, section: sectionMatrix})
	stale := state.failure != nil || state.unavailable
	snapshot := state.snapshot()
	if snapshot == nil {
		if stale {
			single(1, "✕ Core unavailable · r retry", clistyle.RoleBlocked)
		} else {
			single(1, "░ ░ ░ Loading routes…", clistyle.RoleMuted)
		}
		return
	}
	if snapshot.sending.routes == nil || stale {
		single(1, "✕ Routes unavailable · as of "+snapshot.clockTime(snapshot.document.observedAtMS)+" · r retry", clistyle.RoleBlocked)
		if snapshot.sending.routes == nil {
			return
		}
	}
	members := a.matrixMembers(snapshot)
	from, to := a.matrixSelected()
	if from == nil {
		single(2, "No agents in this view · / switch squad", clistyle.RoleMuted)
		return
	}
	if len(members) == 1 {
		single(2, "Only "+from.name+" · no routes · / switch squad", clistyle.RoleMuted)
		return
	}
	digestOff := a.digestOff()
	top := uint16(1)
	if stale {
		top++
	}
	if digestOff {
		single(top, "○ Digest off · receiving is direct", clistyle.RoleWaiting)
		top++
	}
	legend := "✓ allowed   ◷ waits   × blocked   N = talks both ways / 1h"
	if !state.followNow {
		legend = "✓ allowed   ◷ waits   × blocked   Preview · no live counts"
	}
	showLegend := !narrow && clistyle.DisplayWidth(legend) <= int(area.Width) && int(area.Height-min(area.Height, top)) >= len(members)+2
	marked := a.ruleMembers()
	r := max(slices.IndexFunc(members, func(m *orchMember) bool { return m.identityID == from.identityID }), 0)
	c := max(slices.IndexFunc(members, func(m *orchMember) bool { return m.identityID == to.identityID }), 0)
	reserved := top
	if !narrow {
		reserved++
	}
	if showLegend {
		reserved++
	}
	rows := int(area.Height - min(area.Height, reserved))
	if narrow {
		header := matrixRow(area, top)
		if !header.IsEmpty() {
			head := "← " + singleLine(from.name) + " →  ·  " + sendingWord(from.effective.sending.value)
			head = "From  " + head
			a.deckText(buffer, header, head, clistyle.RoleAccent)
			state.addHit(header, orchControl{kind: controlDispatch, command: "find-route"})
		}
		top++
		room := max(rows-1, 0)
		start := max(0, c-room+1)
		end := min(len(members), start+room)
		if room > 0 && area.Width >= 52 {
			page := fmt.Sprintf("To %d–%d/%d", start+1, end, len(members))
			paintSectionRule(buffer, matrixRow(area, 0), a.matrixTitle(), tui.RawLine(page), focused, look)
		}
		for column := start; column < end; column++ {
			rect := matrixRow(area, top)
			a.paintRouteLine(buffer, rect, snapshot, from, members[column], focused && c == column, stale)
			state.addHit(rect, orchControl{kind: controlMatrixCell, row: r, col: column})
			top++
		}
	} else {
		widest := uint16(4)
		if len(members) > 0 {
			widest = 0
			for _, member := range members {
				widest = max(widest, uint16(clistyle.DisplayWidth(member.name)))
			}
		}
		// The gutter fits the header as well as the longest name.
		gutter := min(min(max(widest+4, 15), 24), area.Width/2)
		// Columns are headed by agent names, with room to expand once the group fits.
		stride := min(max(widest+2, 5), max(uint16(10), uint16(int(area.Width-gutter)/len(members))))
		count := int((area.Width - gutter) / stride)
		start := min(max(0, c-count/2), max(0, len(members)-count))
		left := func(y uint16) tui.Rect {
			row := matrixRow(area, y)
			row.Width = gutter
			return row
		}
		tui.PaintLeft(buffer, left(top), tui.StyledLine("from ↓   to →", look.role(clistyle.RoleMuted)))
		end := min(start+count, len(members))
		for offset, column := 0, start; column < end; offset, column = offset+1, column+1 {
			member := members[column]
			rect := tui.NewRect(area.X+gutter+uint16(offset)*stride, area.Y+top, stride, matrixRow(area, top).Height)
			picked := focused && c == column
			// The last cell is an unpainted gutter: center first so the
			// header keeps the glyph's anchor.
			centered := fit(member.name, int(stride), clistyle.AlignCenter)
			tui.PaintLeft(buffer, tui.NewRect(rect.X, rect.Y, stride-1, rect.Height),
				tui.StyledLine(fit(trimEndSpaces(centered), int(stride-1), clistyle.AlignLeft), look.selected(picked, look.role(clistyle.RoleText))))
			state.addHit(rect, orchControl{kind: controlMatrixCell, row: r, col: column, header: matrixHeaderRecipient})
		}
		top++
		first := min(max(0, r-rows/2), max(0, len(members)-rows))
		if rows > 0 && (rows < len(members) || count < len(members)) {
			page := fmt.Sprintf("From %d–%d  ·  To %d–%d  / %d", first+1, min(first+rows, len(members)), start+1, end, len(members))
			paintSectionRule(buffer, matrixRow(area, 0), a.matrixTitle(), tui.RawLine(page), focused, look)
		}
		for ri := first; ri < len(members) && ri < first+rows; ri++ {
			member := members[ri]
			rect := left(top)
			// ▌ marks the agents the selected rule applies to.
			mark := " "
			if slices.Contains(marked, member.identityID) {
				mark = "▌"
			}
			tui.PaintLeft(buffer, rect, tui.StyledLine(fit(mark+" "+member.name, int(gutter), clistyle.AlignLeft), look.selected(focused && ri == r, look.role(clistyle.RoleText))))
			state.addHit(rect, orchControl{kind: controlMatrixCell, row: ri, col: c, header: matrixHeaderSender})
			for offset, ci := 0, start; ci < end; offset, ci = offset+1, ci+1 {
				target := members[ci]
				cell := tui.NewRect(area.X+gutter+uint16(offset)*stride, area.Y+top, stride, 1)
				mark, role, volume := matrixTile(snapshot, member, target, digestOff, state.followNow)
				highlighted := state.section == sectionDeck && state.planSelection != nil && (matrixDecidingPlan(snapshot, member, target, digestOff) == *state.planSelection ||
					matrixReceivesFromPlan(snapshot, member, target, digestOff, *state.planSelection))
				selected := focused && ri == r && c == ci && state.matrix.header == matrixHeaderNone
				if stale {
					role = clistyle.RoleDim
				}
				var style tui.Style
				if selected {
					a.ink = append(a.ink, cell)
					style = look.focusStyle()
					if clistyle.DisplayWidth(mark)+2 <= int(stride) {
						mark = (cardGlyph{ascii: a.asciiGlyphs}).pick("›", "[") + mark + (cardGlyph{ascii: a.asciiGlyphs}).pick("‹", "]")
					}
				} else {
					style = look.role(role).Patch(look.wash(role, 6))
					if !stale && state.followNow {
						if volume > 0 {
							level := 10 + int(min(volume, 27))
							style = look.role(role).WithModifier(tui.ModifierBold).Patch(look.wash(role, level))
						}
					}
					if cell == a.pointerCue {
						style = look.selection()
					}
				}
				if highlighted {
					style = style.WithModifier(tui.ModifierUnderlined)
				}
				tui.PaintLeft(buffer, cell, tui.StyledLine(fit(mark, int(stride), clistyle.AlignCenter), style))
				state.addHit(cell, orchControl{kind: controlMatrixCell, row: ri, col: ci})
			}
			top++
		}
	}
	if showLegend {
		single(top, legend, clistyle.RoleMuted)
	}
}

func trimEndSpaces(text string) string {
	for len(text) > 0 && text[len(text)-1] == ' ' {
		text = text[:len(text)-1]
	}
	return text
}

func matrixReceivesFromPlan(snapshot *orchSnapshot, from, to *orchMember, digestOff bool, plan string) bool {
	route := snapshot.sending.route(from.identityID, to.identityID)
	source := to.effective.receiving.source.planID
	return !digestOff && route != nil && route.verdict == verdictAllowed && route.grantUntilMS == nil && source != nil && *source == plan
}

// matrixDecidingPlan is the plan that decides a route, or "".
func matrixDecidingPlan(snapshot *orchSnapshot, from, to *orchMember, digestOff bool) string {
	route := snapshot.sending.route(from.identityID, to.identityID)
	if route == nil || route.grantUntilMS != nil {
		return ""
	}
	if route.verdict == verdictAllowed && !digestOff {
		if plan := to.effective.receiving.source.planID; plan != nil {
			return *plan
		}
	}
	if route.policy.planID != nil {
		return *route.policy.planID
	}
	return ""
}

// A phone-width matrix becomes one sender's address book. The access
// verdict, delivery policy and two-way traffic remain separate columns.
func (a *boardApp) paintRouteLine(b *tui.Buffer, rect tui.Rect, s *orchSnapshot, from, to *orchMember, picked, stale bool) {
	if rect.IsEmpty() {
		return
	}
	self := from.identityID == to.identityID
	right := int(rect.Width)
	status, role := routeVerdict(s, from.identityID, to.identityID)
	mode, _, color := orchReceivingOf(to, a.digestOff())
	if self {
		status, role = "· self", clistyle.RoleDim
	}
	if self || role == clistyle.RoleBlocked || role == clistyle.RoleDim {
		mode = ""
	}
	n := min(max(12, right-43), 29)
	base := a.role(clistyle.RoleText)
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	if rect == a.pointerCue && !picked {
		defer a.look.tintRow(b, rect, a.look.wash(clistyle.RoleAccent, 12))
	}
	if picked {
		a.ink = append(a.ink, rect)
		defer a.look.tintRow(b, rect, a.look.selection())
		b.SetString(rect.X, rect.Y, glyph.pick("▌", ">"), a.role(clistyle.RoleAccent))
		base = base.WithModifier(tui.ModifierBold)
	}
	if self {
		base = a.role(clistyle.RoleDim)
	}
	slot := rect
	takeLeft(&slot, 2)
	draw := func(field string, size int, style tui.Style) {
		if stale {
			style = a.role(clistyle.RoleDim)
		}
		if !slot.IsEmpty() {
			tui.PaintLeft(b, takeLeft(&slot, uint16(size)), tui.StyledLine(deckCell(field, size-1), style))
		}
	}
	draw(singleLine(to.name), n, base)
	draw(status, 12, a.role(role))
	draw(mode, 16, a.role(color))
	if self || !a.orch.followNow || !s.sending.talksRead || stale {
		return
	}
	if pair := s.sending.pair(from.identityID, to.identityID); pair != nil {
		name := fmt.Sprintf("↔ %d/h", pair.count)
		ink := clistyle.RoleAccent
		if pair.held {
			name += " held"
			ink = clistyle.RoleWaiting
		}
		draw(name, 15, a.role(ink))
	}
}

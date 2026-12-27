package ops

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Freeze rank, text and link together. A refresh can make a choice obsolete,
// but it must never put another identity under the cursor.
type attentionItem struct {
	target                           OpsTarget
	name, room, task, next, question string
	reason, activity                 string
	role                             clistyle.Role
	glyph                            string
	rank                             int
	age                              uint64
	count                            int
	digest                           digestMember
	unread, plain                    bool
}
type attentionPanel struct {
	items   map[string]*attentionItem
	painted *attentionItem
	area    tui.Rect
	buttons [3]tui.Rect
}

func (p *attentionPanel) selected(m *boardMenu) *attentionItem {
	if m.selected < 0 || m.selected >= len(m.entries) {
		return nil
	}
	return p.items[m.entries[m.selected].id]
}

func (a *boardApp) openAttention() {
	s := a.snapshot()
	if s == nil || a.loading || a.searching || a.tab != TabAgents || a.input != nil || a.isFramed() {
		return
	}
	unread := a.unreadIdentities()
	rooms := map[string]string{}
	for _, sq := range s.Roster.Squads {
		rooms[sq.RoomID] = singleLine(sq.Name)
	}
	p := &attentionPanel{items: map[string]*attentionItem{}}
	g := cardGlyph{ascii: a.asciiGlyphs}
	stale := a.activityStale()
	for _, r := range a.focusRows(a.workspace.Query) {
		if r.Target.Kind != TargetMember || r.Observation == ObservationUnavailable {
			continue
		}
		row := s.Rows[r.Target]
		id := r.Target.Identity
		m, fresh := a.heldStatus(r.Target)
		if !fresh {
			m = digestMember{}
		}
		it := &attentionItem{target: r.Target, name: singleLine(r.Title), digest: m, unread: unread[id], room: "Common pool"}
		if r.Target.HasRoom {
			it.room = rooms[r.Target.Room]
		}
		if r.Activity != nil {
			obs := a.conflictLabel(id, r.Activity.label(stale, a.nowMS))
			it.activity = obs.state
			if obs.age != nil {
				it.activity += " " + *obs.age
			}
		}
		qs, _ := Arr(row.Get("waitingOnYou"))
		it.count = len(qs)
		question := oldestWaiting(row)
		state := cmp.Or(a.heldUp(id), agentSummary(r.State, r.Activity != nil && r.Activity.Waiting, activityLabel{}).state)
		switch {
		case state == "blocked":
			it.reason, it.rank, it.role, it.glyph = "Blocked", 0, clistyle.RoleBlocked, "!"
		case it.count > 0:
			it.reason, it.rank, it.role, it.glyph = "Ask", 1, clistyle.RoleWaiting, "?"
		case state == "waiting" || (r.State != nil && *r.State == "waiting"):
			it.reason, it.rank, it.role, it.glyph = "Waiting", 2, clistyle.RoleWaiting, g.pick("◆", "*")
		case !stale && r.Activity != nil && r.Activity.IdleOver && r.Activity.Activity.Phase == PhaseIdle:
			it.reason, it.rank, it.role, it.glyph = "Idle alert", 3, clistyle.RoleReview, g.pick("◷", "!")
			if since := r.Activity.Activity.SinceMS; since != nil && *since <= a.nowMS {
				it.age = a.nowMS - *since
			}
		case it.unread:
			it.reason, it.rank, it.role, it.glyph = "Unread", 4, clistyle.RoleAccent, g.pick("●", "*")
		case m.heldCount != nil && *m.heldCount > 0:
			it.reason, it.rank, it.role, it.glyph = "Held", 5, clistyle.RoleLink, g.pick("≋", "=")
			if m.oldestHeldAgeMS != nil {
				it.age = *m.oldestHeldAgeMS
			}
		default:
			continue
		}
		if prior := p.items[id]; prior != nil && (prior.rank < it.rank || prior.rank == it.rank && (prior.count > it.count || prior.count == it.count && (a.workspace.Selected == nil || *a.workspace.Selected != r.Target))) {
			continue
		}
		if it.count > 0 {
			it.question, _ = Str(Path(question, "preview"))
			it.question = singleLine(it.question)
			if t, ok := U64(Path(question, "preparedAtMs")); ok && t <= a.nowMS {
				it.age = a.nowMS - t
			}
		}
		it.task, _ = Str(row.Get("task"))
		it.next, _ = Str(row.Get("next"))
		it.task, it.next = singleLine(it.task), singleLine(it.next)
		_, it.plain = Str(row.Get("plainProgram"))
		p.items[id] = it
	}
	if len(p.items) == 0 {
		a.say("Nothing flagged in the current view.")
		return
	}
	list := make([]*attentionItem, 0, len(p.items))
	for _, it := range p.items {
		list = append(list, it)
	}
	slices.SortFunc(list, func(x, y *attentionItem) int {
		return cmp.Or(cmp.Compare(x.rank, y.rank), cmp.Compare(y.age, x.age), cmp.Compare(x.name, y.name), cmp.Compare(x.target.Identity, y.target.Identity))
	})
	menu := &boardMenu{attention: p, title: fmt.Sprintf("Needs attention  /  %d", len(list)), choiceHint: "Type to filter   ↑↓ move   Enter jump   ^T talk   Esc"}
	search := map[string]string{}
	for _, it := range list {
		id := it.target.Identity
		tag := ""
		if it.age > 0 {
			tag = limitDuration(it.age, false)
		} else if it.digest.heldCount != nil && *it.digest.heldCount > 0 {
			tag = fmt.Sprintf("%d held", *it.digest.heldCount)
		}
		label := deckCell(it.reason, 11) + deckCell(it.name, 16) + deckCell(it.room, 11) + tag
		search[id] = strings.Join([]string{it.reason, it.name, it.room, it.task, it.question, it.next, tag}, " ")
		menu.entries = append(menu.entries, boardMenuEntry{kind: choiceAction, id: id, chip: &menuChip{it.glyph, it.role}, label: label, discover: func(app *boardApp) { app.openAttentionItem(it, false) }})
	}
	menu.allowFilter(nil)
	menu.find.search = search
	a.menu = menu
}

func (a *boardApp) attentionHeld(it *attentionItem) {
	if it.digest.heldCount == nil || *it.digest.heldCount == 0 {
		return
	}
	m, ok := a.heldStatus(it.target)
	a.menu = nil
	if !ok || *m.heldCount == 0 || !a.focusAgent(it.target, it.name, false) {
		a.say("This queue changed. Reopen Focus to refresh.")
		return
	}
	a.openHeld(heldCell{target: it.target, name: it.name})
}

func (a *boardApp) openAttentionItem(it *attentionItem, talk bool) {
	if talk && it.plain {
		a.say("This is a program. Press Enter to jump to its row.")
		return
	}
	a.menu = nil
	if !a.focusAgent(it.target, it.name, talk) {
		a.say("This membership changed. Reopen Focus to refresh.")
	}
}

// Keep the finder stationary while filtering. Short terminals still get a
// preview below the results. Wider terminals use a full-height reading pane.
func (a *boardApp) attentionLayout(b *tui.Buffer, body tui.Rect, m *boardMenu) tui.Rect {
	p := m.attention
	p.buttons = [3]tui.Rect{}
	p.painted = nil
	side := body.Width >= 98
	w, h := uint16(58), uint16(21)
	if side {
		w, h = 118, uint16(min(17, max(12, len(m.find.source)+5)))
	}
	region := (tui.Modal{Placement: tui.PlacementCenter}).Areas(body, [2]uint16{w, h}, true, false).Outer
	p.area = region
	var left tui.Rect
	if side {
		left = takeLeft(&region, 58)
	} else if region.Height >= 16 {
		left = takeTop(&region, region.Height-8)
	} else {
		return region
	}
	it := p.selected(m)
	p.painted = it
	modal := tui.Modal{Title: "Focus", Placement: tui.PlacementBody}
	box := modal.Areas(region, [2]uint16{region.Width, region.Height}, true, false)
	modal.Paint(box, b, a.look.Theme, a.look.Depth)
	a.frameDialogCard(b, box, false)
	r := box.Content
	if it == nil {
		a.deckText(b, takeTop(&r, 1), "No match in this view.", clistyle.RoleMuted)
		return left
	}
	text := a.role(clistyle.RoleText)
	bold := text.WithModifier(tui.ModifierBold)
	label := func(s string, role clistyle.Role) {
		a.deckText(b, takeTop(&r, 1), s, role)
	}
	heading := []tui.Span{roleChip(it.glyph, it.role, a.look), tui.StyledSpan(" "+it.name, bold), tui.StyledSpan("  /  "+it.room, a.role(clistyle.RoleMuted))}
	tui.PaintLeft(b, takeTop(&r, 1), tui.LineFromSpans(ellipsizedSpans(heading, int(r.Width))...))
	status := it.reason
	if it.count > 0 {
		status += fmt.Sprintf("  ·  %d waiting on you", it.count)
	}
	if it.age > 0 {
		status += "  ·  " + limitDuration(it.age, true)
	}
	if it.unread && it.reason != "Unread" {
		status += "  ·  Unread"
	}
	if side && it.activity != "" && it.activity != "unknown" {
		status += "  ·  " + it.activity
	}
	label(status, it.role)
	detail := func(title, body string, maxLines int) {
		if body == "" || r.IsEmpty() {
			return
		}
		if !side {
			label(title+"   "+body, clistyle.RoleText)
			return
		}
		label(strings.ToUpper(title), clistyle.RoleMuted)
		lines := noteWrap(body, int(r.Width))
		for i, line := range lines {
			if i >= maxLines || r.IsEmpty() {
				break
			}
			if i+1 == maxLines && i+1 < len(lines) {
				line += "…"
			}
			label(line, clistyle.RoleText)
		}
	}
	if side && r.Height >= 6 {
		takeTop(&r, 1)
	}
	detail("Question", it.question, 2)
	d := it.digest
	if d.heldCount != nil && *d.heldCount > 0 {
		held := fmt.Sprintf("%d held", *d.heldCount)
		if d.nextSendAtMS != nil {
			held += " · next " + a.heldTime(*d.nextSendAtMS)
		}
		if it.reason != "Held" && d.oldestHeldAgeMS != nil {
			held += " · oldest " + limitDuration(*d.oldestHeldAgeMS, true)
		}
		detail("Digest", held, 1)
	}
	detail("Task", it.task, 2)
	detail("Next", it.next, 1)
	if side && d.lastDelivery != nil {
		label(fmt.Sprintf("Last delivery   %d msg · %s", d.lastDelivery.messages, a.heldTime(d.lastDelivery.settledAtMS)), clistyle.RoleMuted)
	}
	actions := box.Footer
	for i, name := range []string{"Enter  Jump", "^T  Talk", "^O  Held"} {
		if i == 2 && (d.heldCount == nil || *d.heldCount == 0) {
			continue
		}
		if i == 1 && it.plain {
			continue
		}
		slot := takeLeft(&actions, uint16(len(name)+2))
		takeLeft(&actions, 1)
		p.buttons[i] = slot
		tui.PaintLeft(b, slot, tui.LineFromSpans(keycapSpan(name, slot == m.hovered, a.look)))
	}
	return left
}

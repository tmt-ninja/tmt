package ops

import (
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type heldCell struct {
	area   tui.Rect
	stripe tui.Rect
	target OpsTarget
	name   string
}

type heldPanel struct {
	heldCell
	page             heldPage
	receiving        *heldReceiving
	busy             bool
	height           uint16 // do not shrink buttons out from under the pointer after delivery
	reloading        bool
	selected, offset int
	areas            tui.ModalAreas
	arrivals         []tui.Rect
	controls         []heldControl
	pressed          *heldPress
}
type heldPress struct {
	control heldControl
	request string
}

type heldControl struct {
	area tui.Rect
	key  tui.KeyCode
}

func (a *boardApp) heldStatus(target OpsTarget) (digestMember, bool) {
	status, stale, ok := a.labels.digest()
	if !ok || stale {
		return digestMember{}, false
	}
	m, ok := status.members[target.Identity]
	return m, ok && m.heldCount != nil
}

func (a *boardApp) heldOffline(target OpsTarget) bool {
	if snap := a.snapshot(); snap != nil {
		m := snap.Roster.Members[target.Identity]
		return m != nil && m.Presence != nil && !*m.Presence
	}
	return false
}

func (a *boardApp) heldMark(offline bool, d digestDelivery) (string, clistyle.Role) {
	clock := cardGlyph{ascii: a.asciiGlyphs}.pick("◷", "@")
	switch {
	case offline:
		return clock, clistyle.RoleMuted
	case d.state == "late":
		return "!", clistyle.RoleBlocked
	case d.state == "unknown":
		return clock, clistyle.RoleMuted
	default:
		return clock, clistyle.RoleWaiting
	}
}

func (a *boardApp) paintHeldCell(buffer *tui.Buffer, stripe tui.Rect, slots []fieldSlot, row *OpsTreeRow) {
	slot, ok := slotOf(slots, FieldHeld)
	if !ok || a.labels.digestSource == 0 || row.Target.Kind != TargetMember {
		return
	}
	area := tui.NewRect(slot.X, stripe.Y, slot.Width, 1).Intersect(stripe)
	if area.Width != 5 || area.IsEmpty() {
		return
	}
	m, fresh := a.heldStatus(row.Target)
	label, role := "—", clistyle.RoleMuted
	clock := cardGlyph{ascii: a.asciiGlyphs}.pick("◷", "@")
	if a.labels.digestSource == 1 {
		label = "…"
	} else {
		if fresh {
			if *m.heldCount == 0 {
				return
			}
			label = "99+"
			if *m.heldCount < 100 {
				label = fmt.Sprint(*m.heldCount)
			}
			clock, role = a.heldMark(a.heldOffline(row.Target), m.delivery)
		}
		a.digest.painting = append(a.digest.painting, heldCell{area, stripe, row.Target, singleLine(row.Title)})
	}
	base := buffer.At(area.X, area.Y)
	style := a.role(role).WithBg(base.Bg).WithModifier(base.Modifier & tui.ModifierReversed)
	if a.digest.hover != nil && *a.digest.hover == row.Target && !a.modalOpen() {
		style = roleChip(clock, role, a.look).Style.WithModifier(tui.ModifierBold)
	} else if fresh {
		style = style.Patch(a.look.wash(role, 20)).WithModifier(tui.ModifierBold)
	}
	tui.PaintLeft(buffer, area, tui.StyledLine(fmt.Sprintf("%s %3s", clock, label), style))
}

func (a *boardApp) heldHint() []keyHint {
	if a.workspace.Selected != nil && a.focused() == PaneRows && !a.modalOpen() && a.input == nil && !a.searching {
		for _, cell := range a.digest.painting {
			if cell.target == *a.workspace.Selected && a.bindings()["h"] == nil {
				return []keyHint{{"h", "held"}}
			}
		}
	}
	return nil
}

func (a *boardApp) openHeld(cell heldCell) {
	if a.loading || a.snapshot() == nil || !a.snapshot().Roster.contains(cell.target) {
		return
	}
	p := &heldPanel{heldCell: cell}
	a.digest.held = p
	a.modal = true
	a.loadHeld(p, "", "")
}

// The worker owns no mutable panel state. Even a successful response cannot
// repopulate a dismissed panel or one reopened on another member.
func (a *boardApp) loadHeld(p *heldPanel, actor, request string) {
	p.busy, p.pressed = true, nil
	id, name := p.target.Identity, p.name
	progress := "Reading held messages…"
	if actor != "" {
		a.digest.writing = true
		progress = "Sending held messages…"
	}
	a.submit(progress, func(core *Core) func(*boardApp) {
		var notice *boardNotice
		if actor != "" {
			msg, ok := deliverHeld(core, actor, id, name, request)
			notice = &boardNotice{text: msg, failed: !ok}
		}
		page := readHeld(core, id)
		var receiving *heldReceiving
		if actor == "" && page.problem == "" {
			receiving = readHeldReceiving(core, id, name)
		}
		return func(a *boardApp) {
			if notice != nil {
				a.notice = notice
				a.digest.writing = false
				a.digest.due = true
			}
			if a.digest.held != p {
				return
			}
			p.busy, p.reloading = false, false
			// A newly delivered request can disappear, or a fresh page
			// can reorder. Prefer the same message over the same index.
			if p.selected < len(p.page.items) {
				wanted := p.page.items[p.selected].request
				for i, row := range page.items {
					if row.request == wanted {
						p.selected = i
						break
					}
				}
			}
			p.arrivals = nil
			p.page = page
			if actor == "" {
				p.receiving = receiving
			}
			p.selected = min(p.selected, max(0, len(page.items)-1))
		}
	})
}

func (a *boardApp) canDeliverHeld(p *heldPanel) bool {
	_, fresh := a.heldStatus(p.target)
	return fresh && !p.busy && !a.digest.writing && p.page.problem == "" &&
		a.snapshot() != nil && a.snapshot().Roster.contains(p.target) && a.view.meID != nil && *a.view.meID != ""
}

// Viewing a queue never redirects a delivery. Only an explicit handoff
// to Activity switches tabs, preserving the previous Agents selection.
func (a *boardApp) heldRecipient(p *heldPanel) *OpsTarget {
	snap := a.snapshot()
	if p.busy || snap == nil || !snap.Roster.contains(p.target) || !a.digestPanels().Shown(DigestList) {
		return nil
	}
	for _, row := range a.activityRows(snap) {
		if row.Target.Kind == TargetMember && row.Target.Identity == p.target.Identity {
			return &row.Target
		}
	}
	return nil
}

func (a *boardApp) heldKey(key tui.KeyEvent) {
	if key.Modifiers&(tui.KeyModAlt|tui.KeyModControl) != 0 {
		return
	}
	p := a.digest.held
	p.pressed = nil
	switch key.Code {
	case tui.KeyCode{Kind: tui.KeyEsc}:
		a.digest.held = nil
		a.modal = false
	case tui.KeyCode{Kind: tui.KeyEnter}:
		if a.snapshot() != nil && a.snapshot().Roster.contains(p.target) {
			a.digest.held = nil
			a.modal = false
			a.selectTab(TabAgents)
			a.workspace.Selected = &p.target
			a.rightTab = RightTalk
			a.composeMessage()
		}
	case tui.KeyCode{Kind: tui.KeyUp}, tui.CharKey('k'):
		p.selected = max(0, p.selected-1)
	case tui.KeyCode{Kind: tui.KeyDown}, tui.CharKey('j'):
		p.selected = min(p.selected+1, max(0, len(p.page.items)-1))
	case tui.KeyCode{Kind: tui.KeyHome}:
		p.selected = 0
	case tui.KeyCode{Kind: tui.KeyEnd}:
		p.selected = max(0, len(p.page.items)-1)
	case tui.KeyCode{Kind: tui.KeyPageDown}:
		p.selected = min(max(0, len(p.page.items)-1), p.selected+max(1, int(p.areas.Content.Height)-1))
	case tui.KeyCode{Kind: tui.KeyPageUp}:
		p.selected = max(0, p.selected-max(1, int(p.areas.Content.Height)-1))
	case tui.CharKey('d'):
		if target := a.heldRecipient(p); target != nil {
			a.digest.held = nil
			a.modal = false
			a.selectTab(TabActivity)
			a.workspace.Selected = target
			a.focusActivity(sectionAgents)
			if !a.orch.followNow {
				a.dispatchCommand("OrchestrationNow")
			}
		} else if !p.busy {
			a.say("Recipient no longer visible in Activity. Check the current scope.")
		}
	case tui.CharKey('r'):
		if !p.busy && !a.digest.writing && a.snapshot() != nil && a.snapshot().Roster.contains(p.target) {
			p.reloading = true
			a.loadHeld(p, "", "")
		}
	case tui.CharKey('s'), tui.CharKey('S'):
		if !a.canDeliverHeld(p) {
			return
		}
		request := ""
		if key.Code.Char == 's' {
			if p.selected >= len(p.page.items) {
				return
			}
			request = p.page.items[p.selected].request
		} else if len(p.page.items) == 0 && !p.page.more {
			return
		}
		a.loadHeld(p, *a.view.meID, request)
	}
}

func (a *boardApp) heldMouse(ev tui.MouseEvent) {
	p := a.digest.held
	at := tui.Position{X: ev.Column, Y: ev.Row}
	if ev.Kind == tui.MouseDrag || ev.Kind == tui.MouseDown {
		p.pressed = nil
	}
	if ev.Kind == tui.MouseMoved && p.pressed != nil && !p.pressed.control.area.Contains(at) {
		p.pressed = nil
	}
	if left(ev, tui.MouseUp) {
		press := p.pressed
		p.pressed = nil
		if press == nil || !press.control.area.Contains(at) || !a.canDeliverHeld(p) {
			return
		}
		for _, c := range p.controls {
			if c != press.control {
				continue
			}
			if c.key == tui.CharKey('s') && (p.selected >= len(p.page.items) || p.page.items[p.selected].request != press.request) {
				return
			}
			a.heldKey(plainKey(c.key))
			return
		}
		return
	}
	if !p.areas.Outer.Contains(at) {
		if left(ev, tui.MouseDown) {
			a.heldKey(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
		}
		return
	}
	switch ev.Kind {
	case tui.MouseScrollUp:
		a.heldKey(plainKey(tui.CharKey('k')))
	case tui.MouseScrollDown:
		a.heldKey(plainKey(tui.CharKey('j')))
	case tui.MouseDown:
		if !left(ev, tui.MouseDown) {
			return
		}
		// Multiple requests may land in one bin. Cycle on a repeat click.
		if len(p.arrivals) == len(p.page.items) {
			for step := 1; step <= len(p.arrivals); step++ {
				i := (p.selected + step) % len(p.arrivals)
				if p.arrivals[i].Contains(at) {
					p.selected = i
					return
				}
			}
		}
		if p.areas.Content.Contains(at) {
			if i := p.offset + int(at.Y-p.areas.Content.Y); i < len(p.page.items) {
				p.selected = i
			}
		}
		for _, c := range p.controls {
			if c.area.Contains(at) {
				// A moving pointer, a new selection or a refresh cannot
				// turn a press on one message into delivery of another.
				if c.key == tui.CharKey('s') || c.key == tui.CharKey('S') {
					if !a.canDeliverHeld(p) {
						return
					}
					p.pressed = &heldPress{control: c}
					if p.selected < len(p.page.items) {
						p.pressed.request = p.page.items[p.selected].request
					}
					return
				}
				a.heldKey(plainKey(c.key))
				return
			}
		}
	}
}

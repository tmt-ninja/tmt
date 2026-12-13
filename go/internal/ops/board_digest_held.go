package ops

import (
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type heldCell struct {
	area   tui.Rect
	target OpsTarget
	name   string
}

type heldPanel struct {
	heldCell
	page             heldPage
	busy             bool
	selected, offset int
	areas            tui.ModalAreas
	controls         []heldControl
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
	label, role := "?", clistyle.RoleMuted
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
			role = clistyle.RoleWaiting
			if m.oldestHeldAgeMS != nil && m.statsObservedAtMS != nil {
				elapsed := a.nowMS - min(a.nowMS, *m.statsObservedAtMS)
				const overdue = 30 * 60_000
				if elapsed > overdue || *m.oldestHeldAgeMS > overdue-elapsed {
					role = clistyle.RoleBlocked
				}
			}
		}
		a.digest.painting = append(a.digest.painting, heldCell{area, row.Target, singleLine(row.Title)})
	}
	clock := "◷"
	if a.glyphs() == clistyle.GlyphsASCII {
		clock = "@"
	}
	base := buffer.At(area.X, area.Y)
	style := a.role(role).WithBg(base.Bg).WithModifier(base.Modifier & tui.ModifierReversed)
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
	p.busy = true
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
		return func(a *boardApp) {
			if notice != nil {
				a.notice = notice
				a.digest.writing = false
				a.digest.due = true
			}
			if a.digest.held != p {
				return
			}
			p.busy = false
			p.page = page
			p.selected = min(p.selected, max(0, len(page.items)-1))
		}
	})
}

func (a *boardApp) canDeliverHeld(p *heldPanel) bool {
	_, fresh := a.heldStatus(p.target)
	return fresh && !p.busy && !a.digest.writing && p.page.problem == "" &&
		a.snapshot() != nil && a.snapshot().Roster.contains(p.target) && a.view.meID != nil && *a.view.meID != ""
}

func (a *boardApp) heldKey(key tui.KeyEvent) {
	if key.Modifiers&(tui.KeyModAlt|tui.KeyModControl) != 0 {
		return
	}
	p := a.digest.held
	switch key.Code {
	case tui.KeyCode{Kind: tui.KeyEsc}:
		a.digest.held = nil
		a.modal = false
	case tui.KeyCode{Kind: tui.KeyEnter}:
		if a.snapshot() != nil && a.snapshot().Roster.contains(p.target) {
			a.digest.held = nil
			a.modal = false
			a.workspace.Selected = &p.target
			a.rightTab = RightTalk
			a.composeMessage()
		}
	case tui.KeyCode{Kind: tui.KeyUp}, tui.CharKey('k'):
		p.selected = max(0, p.selected-1)
	case tui.KeyCode{Kind: tui.KeyDown}, tui.CharKey('j'):
		p.selected = min(p.selected+1, max(0, len(p.page.items)-1))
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
		if p.areas.Content.Contains(at) {
			if i := p.offset + int(at.Y-p.areas.Content.Y); i < len(p.page.items) {
				p.selected = i
			}
		}
		for _, c := range p.controls {
			if c.area.Contains(at) {
				a.heldKey(plainKey(c.key))
				return
			}
		}
	}
}

func (a *boardApp) paintHeld(buffer *tui.Buffer, body tui.Rect) {
	p := a.digest.held
	n := len(p.page.items)
	modal := tui.Modal{Title: "Held · " + p.name, Placement: tui.PlacementCenter}
	if body.Width < 100 {
		modal.Placement = tui.PlacementBody
	}
	if !p.busy && p.page.problem == "" {
		count := fmt.Sprint(n)
		if p.page.more {
			count += "+"
		}
		modal.Title = count + " held · " + p.name
	}
	areas := modal.Areas(body, [2]uint16{76, uint16(min(12, max(2, n)) + 5)}, true, true)
	p.areas = areas
	p.controls = nil
	modal.Paint(areas, buffer, a.look.Theme, a.look.Depth)
	if areas.Content.IsEmpty() {
		return
	}
	p.offset = min(p.selected, max(p.offset, p.selected-int(areas.Content.Height)+1))
	for i := p.offset; i < min(n, p.offset+int(areas.Content.Height)); i++ {
		item := p.page.items[i]
		line := tui.NewRect(areas.Content.X, areas.Content.Y+uint16(i-p.offset), areas.Content.Width, 1)
		prefix, style := "  ", a.role(clistyle.RoleText)
		if i == p.selected {
			prefix = "› "
			style = a.look.selection()
			buffer.SetStyle(line, style)
		}
		text := prefix + time.UnixMilli(int64(item.at)).Format("15:04") + "  " + item.sender + "  " + item.preview
		tui.PaintLeft(buffer, line, tui.StyledLine(text, style))
	}
	status, role := "", clistyle.RoleMuted
	switch {
	case p.busy:
		status = "Working…"
	case p.page.problem != "":
		status, role = p.page.problem, clistyle.RoleBlocked
	case n == 0 && !p.page.more:
		status = "No held messages."
	case !a.canDeliverHeld(p):
		status = "Sending unavailable."
	default:
		if n > 0 {
			status = fmt.Sprintf("%d of %d", p.selected+1, n)
		}
	}
	tui.PaintLeft(buffer, areas.Status, tui.StyledLine(status, a.role(role)))
	x := areas.Footer.X
	add := func(label string, key tui.KeyCode) {
		width := uint16(len(label))
		if int(x)+int(width) > int(areas.Footer.Right()) {
			return
		}
		area := tui.NewRect(x, areas.Footer.Y, width, 1)
		tui.PaintLeft(buffer, area, tui.StyledLine(label, a.role(clistyle.RoleText)))
		p.controls = append(p.controls, heldControl{area, key})
		x += width + 2
	}
	add("Esc close", tui.KeyCode{Kind: tui.KeyEsc})
	add("Enter Talk", tui.KeyCode{Kind: tui.KeyEnter})
	if a.canDeliverHeld(p) {
		if n > 0 {
			add("s send", tui.CharKey('s'))
		}
		if n > 0 || p.page.more {
			add("S send all", tui.CharKey('S'))
		}
	}
}

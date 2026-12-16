package ops

import (
	"fmt"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func (a *boardApp) hoverHeld(at tui.Position) {
	a.digest.hover = nil
	if a.modalOpen() || a.input != nil || a.searching {
		return
	}
	for _, cell := range a.digest.cells {
		if cell.area.Contains(at) {
			a.digest.hover = &cell.target
			return
		}
	}
}

func (a *boardApp) heldTime(ms uint64) string {
	return time.UnixMilli(int64(ms)).In(a.zone()).Format("15:04")
}

func (a *boardApp) heldHoverHint() string {
	if a.digest.hover == nil {
		return ""
	}
	for _, cell := range a.digest.painting {
		if cell.target != *a.digest.hover {
			continue
		}
		m, fresh := a.heldStatus(cell.target)
		if !fresh {
			return "Click to view " + cell.name + "'s held messages · Digest status unavailable"
		}
		text := fmt.Sprintf("Click to view %d held for %s", *m.heldCount, cell.name)
		if m.oldestHeldAgeMS != nil && m.statsObservedAtMS != nil {
			age := *m.oldestHeldAgeMS
			age += min(^uint64(0)-age, satSub64(a.nowMS, *m.statsObservedAtMS))
			a.clock.since(a.nowMS, a.nowMS-min(age, a.nowMS), ageUnit(age))
			text += " · oldest " + requestAge(age, 0) + " ago"
		}
		if m.nextSendAtMS != nil {
			text += " · batch due " + a.heldTime(*m.nextSendAtMS)
		}
		return text
	}
	return ""
}

func heldInterval(ms uint64) string {
	switch {
	case ms >= 86400000:
		return fmt.Sprintf("%d d", ms/86400000)
	case ms >= 3600000:
		return fmt.Sprintf("%d h", ms/3600000)
	case ms >= 60000:
		return fmt.Sprintf("%d min", ms/60000)
	case ms >= 1000:
		return fmt.Sprintf("%d s", ms/1000)
	default:
		return "under 1 s"
	}
}

func (a *boardApp) heldPolicy(p *heldPanel) (string, string) {
	status, stale, ok := a.labels.digest()
	if !ok {
		return " Digest status unavailable", ""
	}
	m, found := status.members[p.target.Identity]
	if !found {
		return " Digest status unavailable", ""
	}
	mode, source := "auto", "default"
	if m.memberSetting {
		source = "member setting"
	}
	if m.mode == digestOff {
		mode = "off"
	} else if m.mode == digestInterval && m.intervalMS != nil {
		mode = "batch " + heldInterval(*m.intervalMS)
	}
	policy := " ◷ " + mode + " ← " + source
	if r := p.receiving; r != nil {
		policy = " ◷ " + r.mode + " ← " + r.source
		if r.mode == "hold all" || r.mode == "urgent only" {
			if r.nextChange != nil {
				policy += " · changes " + a.heldTime(*r.nextChange)
			}
		} else if m.nextEligibleAtMS != nil {
			policy += " · eligible " + a.heldTime(*m.nextEligibleAtMS)
		} else if m.nextSendAtMS != nil {
			policy += " · eligible " + a.heldTime(*m.nextSendAtMS)
		}
	} else if m.nextSendAtMS != nil {
		policy += " · due " + a.heldTime(*m.nextSendAtMS)
	}
	switch {
	case p.busy && len(p.page.items) > 0:
		return policy, " Offering delivery…"
	case stale || m.heldCount == nil:
		if m.heldCount != nil && m.statsObservedAtMS != nil {
			return policy, fmt.Sprintf(" Digest unreadable · %d held at %s", *m.heldCount, a.heldTime(*m.statsObservedAtMS))
		}
		return policy, " Digest status unavailable"
	case status.global != nil && !status.global.enabled:
		return policy, " Digest off · existing holds remain"
	}
	return policy, ""
}

// Follow the painted occurrence after a resize. Fall back to the body when
// the row has left the viewport so a live modal never owns invisible focus.
func (a *boardApp) heldBounds(p *heldPanel, body tui.Rect) (tui.Rect, *tui.Rect) {
	if a.screen.Width >= 100 {
		for _, cell := range a.digest.cells {
			if cell.target != p.target {
				continue
			}
			bounds := tui.NewRect(cell.stripe.X, body.Y, cell.stripe.Width, body.Height).Intersect(body)
			if area := menuArea(bounds, cell.area, uint16(min(12, max(2, len(p.page.items)))+5)); area != nil {
				area.X = max(bounds.X, min(satSub16(cell.area.X, 15), bounds.Right()-area.Width))
				return *area, &cell.area
			}
		}
	}
	return body, nil
}

func (a *boardApp) paintHeld(buffer *tui.Buffer, body tui.Rect) {
	p := a.digest.held
	area, anchor := a.heldBounds(p, body)
	p.areas = tui.ModalAreas{Outer: area}
	p.controls = nil
	if area.Height < 5 || area.Width < 4 {
		return
	}
	text, dim, muted := a.role(clistyle.RoleText), a.role(clistyle.RoleDim), a.role(clistyle.RoleMuted)
	line := func(y uint16) tui.Rect { return tui.NewRect(area.X, y, area.Width, 1) }
	blank := tui.StyledLine(strings.Repeat(" ", int(area.Width)), text)
	for y := area.Y; y < area.Bottom(); y++ {
		tui.PaintLeft(buffer, line(y), blank)
	}
	outline := tui.Outline{Border: dim, TitleStyle: text}
	outline.Paint(area, buffer)
	inner := outline.Inner(area)
	row := func(y uint16) tui.Rect { return tui.NewRect(inner.X, y, inner.Width, 1) }
	header := row(area.Y)
	if anchor != nil {
		x := min(inner.Right()-1, max(inner.X, anchor.X+anchor.Width/2))
		y, mark := area.Bottom()-1, "┬"
		if area.Y == anchor.Bottom() {
			y, mark = area.Y, "┴"
			header = tui.NewRect(x+1, y, inner.Right()-x-1, 1)
		}
		tui.PaintLeft(buffer, tui.NewRect(x, y, 1, 1), tui.StyledLine(mark, dim))
	}
	n := len(p.page.items)
	title := " Held · " + p.name + " "
	if p.page.problem == "" && (!p.busy || n > 0) {
		count := fmt.Sprint(n)
		if p.page.more {
			count += "+"
		}
		title = " " + count + " held · " + p.name + " "
	}
	tui.PaintLeft(buffer, header, tui.StyledLine(title, text))
	policy, state := a.heldPolicy(p)
	tui.PaintLeft(buffer, row(inner.Y), tui.StyledLine(policy, muted))
	first := inner.Y + 1
	if state != "" && first < inner.Bottom()-1 {
		tui.PaintLeft(buffer, row(first), tui.StyledLine(state, muted))
		first++
	}
	footer := row(inner.Bottom() - 1)
	p.areas.Content = tui.NewRect(inner.X, first, inner.Width, footer.Y-first)
	p.areas.Footer = footer
	visible := min(n, int(p.areas.Content.Height))
	p.offset = min(n-visible, max(min(p.offset, p.selected), p.selected+1-visible))
	for i := 0; i < visible; i++ {
		item := p.page.items[p.offset+i]
		style := text
		if p.offset+i == p.selected {
			style = a.look.selection()
		}
		label := " " + a.heldTime(item.at) + "  " + item.sender + "  " + item.preview
		tui.PaintLeft(buffer, row(first+uint16(i)), tui.StyledLine(fit(label, int(inner.Width)), style))
	}
	if n == 0 && first < footer.Y {
		label := " No unclaimed held messages remain."
		switch {
		case p.busy:
			label = " Reading held messages…"
		case p.page.problem != "":
			label = " Cannot read held messages: " + singleLine(p.page.problem)
		case p.page.more:
			label = " More checklist entries exist beyond this preview."
		}
		tui.PaintLeft(buffer, row(first), tui.StyledLine(label, muted))
	}
	var chips []tui.ChipSpec
	add := func(label string, key tui.KeyCode) {
		chips = append(chips, tui.ChipSpec{Label: label, Style: muted})
		p.controls = append(p.controls, heldControl{key: key})
	}
	add("⏎ Talk", tui.KeyCode{Kind: tui.KeyEnter})
	if a.canDeliverHeld(p) {
		if n > 0 {
			add("s Send", tui.CharKey('s'))
		}
		if n > 0 || p.page.more {
			add("S Send all", tui.CharKey('S'))
		}
	}
	add("Esc", tui.KeyCode{Kind: tui.KeyEsc})
	used := footer.X
	for i, hit := range tui.PaintChips(buffer, footer, chips, clistyle.AlignLeft) {
		if hit != nil {
			p.controls[i].area = *hit
			used = hit.Right()
		}
	}
	if hidden := n - p.offset - visible; p.offset > 0 || hidden > 0 || p.page.more {
		hint := fmt.Sprintf(" %d↑ %d↓", p.offset, hidden)
		if p.page.more {
			hint += "+"
		}
		tui.PaintRight(buffer, tui.NewRect(used, footer.Y, footer.Right()-used, 1), tui.StyledLine(hint+" ", dim))
	}
}

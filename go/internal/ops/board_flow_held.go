package ops

import (
	"cmp"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Messages Digest holds are the traffic that has not moved yet. Lines gives
// each visible receiver a queue. The globe and compact layouts use a strip
// that also works when there is no traffic to draw.

type flowHeld struct {
	target OpsTarget
	name   string
	count  uint64
	mark   string
	role   clistyle.Role
}

func (a *boardApp) heldNow() []flowHeld {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	var held []flowHeld
	for _, id := range snapshot.Roster.memberIDs() {
		target := OpsTarget{Kind: TargetMember, Identity: id}
		member, ok := a.heldStatus(target)
		if !ok || *member.heldCount == 0 {
			continue
		}
		for _, row := range a.focusRows("") {
			if row.Target.Kind == TargetMember && row.Target.Identity == id {
				target = row.Target
				break
			}
		}
		mark, role := a.heldMark(a.heldOffline(target), member.delivery)
		held = append(held, flowHeld{target, a.flowName(id), *member.heldCount, mark, role})
	}
	slices.SortStableFunc(held, func(x, y flowHeld) int { return cmp.Compare(y.count, x.count) })
	return held
}

// paintFlowBay is the row of held messages; false when nothing is held.
func (a *boardApp) paintFlowBay(b *tui.Buffer, r tui.Rect, held []flowHeld) {
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	wash := a.look.wash(clistyle.RoleWaiting, 12)
	if wash.HasBg {
		b.SetStyle(r, wash)
	}
	var total uint64
	for _, each := range held {
		total += each.count
	}
	head := roleChip(glyph.pick("◷", "@")+" "+liveCompact(total)+" HELD", clistyle.RoleWaiting, a.look)
	b.SetString(r.X+1, r.Y, head.Content, head.Style.WithModifier(tui.ModifierBold))
	x := r.X + 1 + uint16(clistyle.DisplayWidth(head.Content)) + 2
	for i, each := range held {
		blocks := int(min(each.count, 8))
		pile := strings.Repeat(glyph.pick("▰", "#"), blocks)
		if each.count > 8 {
			pile += "+"
		}
		name := fitCaption(each.name, 24)
		width := uint16(clistyle.DisplayWidth(name+pile+liveCompact(each.count)) + 2)
		rest := " +" + itoa(len(held)-i) + " more"
		need := width
		if i < len(held)-1 {
			need += uint16(len(rest)) + 3
		}
		if x+need > r.Right() {
			if x+uint16(len(rest)) <= r.Right() {
				b.SetString(x, r.Y, rest, a.role(clistyle.RoleMuted).Patch(wash))
			}
			return
		}
		hit := tui.NewRect(x, r.Y, width, 1)
		ink := a.role(clistyle.RoleText).Patch(wash)
		if a.digest.hover != nil && *a.digest.hover == each.target {
			ink = ink.WithModifier(tui.ModifierBold | tui.ModifierUnderlined)
		}
		b.SetString(x, r.Y, name, ink)
		at := x + uint16(clistyle.DisplayWidth(name)) + 1
		b.SetString(at, r.Y, pile, a.role(each.role).Patch(wash))
		b.SetString(at+uint16(clistyle.DisplayWidth(pile))+1, r.Y, liveCompact(each.count), a.role(each.role).Patch(wash).WithModifier(tui.ModifierBold))
		a.digest.painting = append(a.digest.painting, heldCell{hit, hit, each.target, each.name})
		x += width + 3
	}
	if hint := "h open"; a.bindings()["h"] == nil && x+uint16(len(hint))+1 < r.Right() {
		b.SetString(r.Right()-uint16(len(hint))-1, r.Y, hint, a.role(clistyle.RoleAccent).Patch(wash))
	}
}

// paintFlowHeldMark puts an agent's held count at the end of its name.
func (a *boardApp) paintFlowHeldMark(b *tui.Buffer, r tui.Rect, id string) {
	if r.Width < 9 {
		return
	}
	for _, each := range a.flow.held {
		if each.target.Identity != id {
			continue
		}
		text := " " + each.mark + liveCompact(min(each.count, 999))
		width := uint16(clistyle.DisplayWidth(text))
		name := min(uint16(clistyle.DisplayWidth(each.name))+2, r.Width-width)
		b.SetString(r.X+name, r.Y, text, a.role(each.role).WithModifier(tui.ModifierBold))
		return
	}
}

// openFlowHeld opens the held list: the only one at once, else a choice.
func (a *boardApp) openFlowHeld() {
	held := a.heldNow()
	switch len(held) {
	case 0:
		a.say("Digest holds no messages now.")
	case 1:
		a.openHeld(heldCell{target: held[0].target, name: held[0].name})
	default:
		menu := &boardMenu{title: "Held by Digest", choiceHint: "↑↓ choose · Enter open · Esc back"}
		for _, each := range held {
			menu.entries = append(menu.entries, boardMenuEntry{label: each.mark + " " + liveCompact(each.count) + "  " + each.name,
				discover: func(a *boardApp) { a.openHeld(heldCell{target: each.target, name: each.name}) }})
		}
		a.menu = menu
	}
}

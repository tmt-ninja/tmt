package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type flowView uint8

const (
	flowLines flowView = iota
	flowGlobe
)

const flowViewMenu = "Flow view"

var flowViewNames = [...]string{"Lines", "3D Globe"}

func (a *boardApp) openFlowView() {
	menu := &boardMenu{title: flowViewMenu, selected: int(a.flow.view)}
	if !a.flow.viewHit.IsEmpty() {
		menu.anchor = ptr(a.flow.viewHit)
	}
	for i, name := range flowViewNames {
		v := flowView(i)
		if v == a.flow.view {
			name += "  ✓"
		}
		menu.entries = append(menu.entries, boardMenuEntry{label: name, flowView: &v})
	}
	a.menu = menu
}

func (f *liveFlow) turn(step int) {
	f.rotation = (f.rotation + step + 24) % 24
	f.heat.hovered = flowRoute{}
}

// Both views share the same traffic sample and any pinned route.
// Only the projection and the pointer geometry belong to the old view.
func (f *liveFlow) chooseView(view flowView) {
	if f.view == view {
		return
	}
	f.view, f.page, f.heat.hovered = view, 0, flowRoute{}
	f.echo = nil
	f.onScreen = nil
	f.captionHit = tui.Rect{}
}

// Activity's built-ins can still be in the key table underneath Flow.
func flowShortcut(keys Bindings, name string) bool {
	switch name {
	case "space":
		return keys[name] == nil || uiIs(keys[name], "PlanToggle")
	case "[":
		return keys[name] == nil || uiIs(keys[name], "DeckPrevious")
	case "]":
		return keys[name] == nil || uiIs(keys[name], "DeckNext")
	}
	return false
}

func (a *boardApp) flowSwitchKey(k tui.KeyEvent) bool {
	if k.Modifiers != 0 || k.Code.Kind != tui.KeyChar {
		return false
	}
	switch k.Code.Char {
	case ' ', '[', ']':
		name, ok := eventName(k)
		return ok && flowShortcut(a.bindings(), name)
	}
	return false
}

func (a *boardApp) paintFlowHeader(b *tui.Buffer, r tui.Rect) {
	f := &a.flow
	f.viewHit = tui.Rect{}
	f.choices, f.rotate = [2]tui.Rect{}, [2]tui.Rect{}
	if r.IsEmpty() {
		return
	}
	keys := a.bindings()
	// Reserve rotation on both views. Switching never moves the map controls.
	button := func(target *tui.Rect, text string, selected bool) {
		width := uint16(clistyle.DisplayWidth(text))
		if r.Width < width {
			return
		}
		r.Width -= width
		*target = tui.NewRect(r.Right(), r.Y, width, 1)
		style := a.role(clistyle.RoleText).Patch(a.look.wash(clistyle.RoleAccent, 6))
		if selected {
			style = a.look.focusStyle()
		}
		if a.pointerCue == *target {
			style = a.look.selection().WithModifier(tui.ModifierBold | tui.ModifierUnderlined)
		}
		b.SetString(target.X, r.Y, text, style)
		r.Width = satSub16(r.Width, 1)
	}
	width := r.Width
	if width >= 24 {
		picker := " ▾ "
		if keys["v"] == nil && width >= 30 {
			picker = " v ▾ "
		}
		button(&f.viewHit, picker, false)
		for i := int(flowGlobe); i >= 0; i-- {
			name := flowViewNames[i]
			if width < 50 && flowView(i) == flowGlobe {
				name = "Globe"
			}
			selected := f.view == flowView(i)
			mark := "○ "
			if selected {
				mark = "● "
			}
			button(&f.choices[i], " "+mark+name+" ", selected)
		}
		if r.Width >= 15 && flowShortcut(keys, "space") {
			hint := " Space "
			if r.Width >= 34 {
				hint = " Space switch "
			}
			r.Width -= uint16(len(hint))
			b.SetString(r.Right(), r.Y, hint, a.role(clistyle.RoleAccent))
		}
		if r.Width >= 19 && f.view == flowGlobe {
			button(&f.rotate[1], " ↷ ↓ ", false)
			button(&f.rotate[0], " ↶ ↑ ", false)
		}
	}
	label := " ▚ TMT   OPS / FLOW"
	if r.Width < 7 {
		return
	}
	if r.Width < 20 {
		label = " ▚ Flow"
	}
	if r.Width >= 54 {
		label += "     Workspace  ·  directed traffic"
	}
	tui.PaintLeft(b, r, tui.StyledLine(label, a.role(clistyle.RoleText)))
}

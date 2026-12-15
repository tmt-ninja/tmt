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

func (a *boardApp) paintFlowHeader(b *tui.Buffer, r tui.Rect) {
	f := &a.flow
	f.viewHit = tui.Rect{}
	f.rotate = [2]tui.Rect{}
	if r.IsEmpty() {
		return
	}
	if r.Width >= 24 {
		r.Width -= 20
		f.viewHit = tui.NewRect(r.Right(), r.Y, 20, 1)
		style := tui.ScreenChip(a.look.Theme, tui.ChipKindSecondary, tui.ChipStateIdle, a.look.Depth)
		b.SetString(f.viewHit.X, r.Y, clistyle.Fit("View  "+flowViewNames[f.view]+" ▾", 20, clistyle.AlignCenter, clistyle.TruncateEnd), style)
		if f.view == flowGlobe && r.Width >= 30 {
			r.Width -= 10
			for i, label := range []string{" ↶ ↑ ", " ↷ ↓ "} {
				x := r.Right() + uint16(i)*5
				f.rotate[i] = tui.NewRect(x, r.Y, 5, 1)
				b.SetString(x, r.Y, label, a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold))
			}
		}
	}
	label := " ▚ TMT   OPS / FLOW"
	if r.Width >= 54 {
		label += "     Workspace  ·  directed traffic"
	}
	tui.PaintLeft(b, r, tui.StyledLine(label, a.role(clistyle.RoleText)))
}

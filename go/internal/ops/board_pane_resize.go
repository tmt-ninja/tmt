package ops

import (
	"maps"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type paneBoundary struct {
	name                        string
	hit                         tui.Rect
	before, total, lower, upper uint16
}

func (b paneBoundary) columns() bool { return b.name == "agents-columns" || b.name == "digest-columns" }

func (b paneBoundary) ratio(n int) uint16 {
	n = min(max(n, int(b.lower)), int(b.upper))
	return uint16((uint32(n)*10000 + uint32(b.total)/2) / uint32(b.total))
}

type paneDrag struct {
	boundary paneBoundary
	start    int
	preview  uint16
	moved    bool
}

type paneResize struct {
	ratios      map[string]uint16
	order       []string
	frame       []paneBoundary
	drag        *paneDrag
	hover, last string
	clicked     time.Time
}

func (p *paneResize) ratio(name string) (uint16, bool) {
	if d := p.drag; d != nil && d.moved && d.boundary.name == name {
		return d.preview, true
	}
	r, ok := p.ratios[name]
	return r, ok
}

func (p *paneResize) size(name string, total, def, lower, after uint16) uint16 {
	r, ok := p.ratio(name)
	if !ok || int(total) < int(lower)+int(after) {
		return def
	}
	return min(max(uint16((uint32(total)*uint32(r)+5000)/10000), lower), total-after)
}

// Published views and pending lane writes share immutable ratio snapshots.
func (p *paneResize) save(name string, value uint16, reset bool) {
	m := maps.Clone(p.ratios)
	if m == nil {
		m = map[string]uint16{}
	}
	order := slices.Clone(p.order)
	if reset {
		delete(m, name)
		if i := slices.Index(order, name); i >= 0 {
			order = slices.Delete(order, i, i+1)
		}
	} else {
		if _, ok := m[name]; !ok {
			order = append(order, name)
		}
		m[name] = value
	}
	*p = paneResize{ratios: m, order: order, frame: p.frame[:0]}
}

func (p *paneResize) clear() {
	p.drag, p.hover, p.last = nil, "", ""
	p.frame = p.frame[:0]
}

func (p *paneResize) record(b paneBoundary) {
	if b.lower < b.upper && b.before >= b.lower && b.before <= b.upper && !b.hit.IsEmpty() {
		p.frame = append(p.frame, b)
	}
}

// Keep rule captions and their controls clickable. A single divider can
// have several runs of strokes interrupted by text.
func (p *paneResize) finish(buffer *tui.Buffer, look Look) {
	count := len(p.frame)
	for i := 0; i < count; i++ {
		b := p.frame[i]
		if b.columns() {
			continue
		}
		p.frame[i].hit = tui.Rect{}
		for x := b.hit.X; x < b.hit.Right(); x++ {
			cell := buffer.At(x, b.hit.Y)
			if cell == nil {
				continue
			}
			switch cell.Symbol {
			case "─", "━", "┬", "▸", ">", "┼", "├", "┤":
			default:
				continue
			}
			if last := &p.frame[len(p.frame)-1]; len(p.frame) > count && last.name == b.name && last.hit.Right() == x {
				last.hit.Width++
				continue
			}
			run := b
			run.hit = tui.NewRect(x, b.hit.Y, 1, 1)
			p.frame = append(p.frame, run)
		}
	}
	p.frame = slices.DeleteFunc(p.frame, func(b paneBoundary) bool { return b.hit.IsEmpty() })
	if p.drag != nil && p.find(p.drag.boundary.name) == nil {
		p.drag, p.last = nil, ""
	}
	if p.find(p.hover) == nil {
		p.hover = ""
	}
	for _, b := range p.frame {
		if b.name == p.hover || p.drag != nil && p.drag.boundary.name == b.name {
			buffer.SetStyle(b.hit, look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold))
		}
	}
}

func (p *paneResize) find(name string) *paneBoundary {
	for i := range p.frame {
		if p.frame[i].name == name {
			return &p.frame[i]
		}
	}
	return nil
}

func (a *boardApp) resizeAction(action *Action) {
	if !a.stripEnabled() || a.flow.open {
		return
	}
	name, _ := action.Args[0].Literal()
	name, _ = resizeBoundary(name)
	dir, _ := action.Args[1].Literal()
	b := a.resize.find(name)
	if b == nil {
		a.say("That pane boundary is not visible or resizable.")
		return
	}
	step := max(1, int(b.total)/20)
	if dir == "up" || dir == "left" {
		step = -step
	}
	a.resize.save(name, b.ratio(int(b.before)+step), dir == "reset")
}

func (b paneBoundary) coordinate(ev tui.MouseEvent) int {
	if b.columns() {
		return int(ev.Column)
	}
	return int(ev.Row)
}

func (a *boardApp) resizeMouse(ev tui.MouseEvent, now time.Time) bool {
	p := &a.resize
	if !a.stripEnabled() || a.flow.open || a.isFramed() {
		p.clear()
		return false
	}
	if d := p.drag; d != nil && (left(ev, tui.MouseDrag) || left(ev, tui.MouseUp)) {
		b := d.boundary
		delta := b.coordinate(ev) - d.start
		if delta != 0 {
			d.moved, p.last = true, ""
		}
		d.preview = b.ratio(int(b.before) + delta)
		if ev.Kind == tui.MouseUp {
			p.drag = nil
			if d.moved {
				p.save(b.name, d.preview, false)
			}
		}
		return true
	}
	if ev.Kind != tui.MouseMoved && !left(ev, tui.MouseDown) {
		return false
	}
	p.hover = ""
	for _, b := range p.frame {
		if !b.hit.Contains(tui.Position{X: ev.Column, Y: ev.Row}) {
			continue
		}
		p.hover = b.name
		if ev.Kind == tui.MouseMoved {
			return false
		}
		if p.last == b.name && now.Sub(p.clicked) <= 400*time.Millisecond {
			p.save(b.name, 0, true)
			return true
		}
		p.last, p.clicked = b.name, now
		p.drag = &paneDrag{boundary: b, start: b.coordinate(ev)}
		return true
	}
	if ev.Kind == tui.MouseDown {
		p.last, p.drag = "", nil
	}
	return false
}

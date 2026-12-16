package ops

import (
	"fmt"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestPulseTraceFlowPath(t *testing.T) {
	for _, width := range []uint16{60, 100, 160, 210} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a := liveScene(t, "live-flow", boardLooks()[0].look)
			board := &BoardSession{app: a}
			draw := func() *tui.Buffer {
				frame := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				a.renderFrame(frame)
				return board.capturePulse(frame)
			}
			mouse := func(at int, kind tui.MouseEventKind) {
				board.Input(tui.MouseInputEvent(tui.MouseEvent{Column: uint16(at % int(width)), Row: uint16(at / int(width)), Kind: kind, Button: tui.MouseLeft}))
			}
			before := draw()
			routes := a.pulse.routes
			// Topmost route at the pointer, including a shared cell.
			top := routes[len(routes)-1]
			at := top.path[len(top.path)/2]
			mouse(at, tui.MouseMoved)
			frame := draw()
			label := fmt.Sprintf("%s ━━▸ %s", a.flowName(top.key.from), a.flowName(top.key.to))
			if !bufferContains(frame, label) || bufferContains(before, label) {
				t.Fatalf("no trace caption %q", label)
			}
			for _, route := range a.pulse.routes {
				if (route.sample != 0) != (route.key == top.key) {
					t.Fatal("unrelated routes still animated while tracing")
				}
			}
			mouse(at, tui.MouseDown)
			mouse(0, tui.MouseMoved)
			if !bufferContains(draw(), "◆ "+label) {
				t.Fatal("pin did not survive pointer exit")
			}
			mouse(at, tui.MouseDown)
			mouse(0, tui.MouseMoved)
			if bufferContains(draw(), label) {
				t.Fatal("could not release trace")
			}
			a.snapshot().Preferences.MotionOff = true
			draw()
			mouse(at, tui.MouseMoved)
			if !bufferContains(draw(), label) || board.AnimationDelay() != 0 {
				t.Fatal("reduced motion should allow static tracing")
			}
			mouse(0, tui.MouseMoved)
			// A previously visible path must not survive a shrink to table mode.
			small := tui.EmptyBuffer(tui.NewRect(0, 0, width, 8))
			a.renderFrame(small)
			mouse(at, tui.MouseDown)
			if a.flow.heat.selected() != (flowRoute{}) {
				t.Fatal("stale graph hit after resize")
			}
		})
	}
}

func TestPulseVolumeCrests(t *testing.T) {
	for _, theme := range boardLooks() {
		a := liveScene(t, "live-flow", theme.look)
		a.references.agents["core"] = inventoryAgent{hue: "amber"}
		a.references.agents["infra"] = inventoryAgent{hue: "cyan"}
		traffic, err := newExchangeTraffic(0, meteredNow, []trafficFlow{{ptr("core"), ptr("infra"), 32}, {ptr("ops"), ptr("gui"), 1}})
		if err != nil {
			t.Fatal(err)
		}
		a.flow.traffic = traffic
		board := &BoardSession{app: a}
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
		a.renderFrame(frame)
		first := board.capturePulse(frame)
		second := board.Animate(meteredNow + 240)
		if len(a.pulse.routes) != 2 {
			t.Fatal("two real routes expected")
		}
		for _, r := range a.pulse.routes {
			expected := 1
			if r.key.from == "core" {
				expected = 3
			}
			var start, end []int
			colors := map[tui.Color]bool{}
			thick := false
			for _, at := range r.path {
				old, c := frame.Content[at], first.Content[at]
				if c.Symbol == "›" {
					start = append(start, at)
				} else if c.Symbol != old.Symbol {
					thick = true
				}
				if second.Content[at].Symbol == "›" {
					end = append(end, at)
				}
				if c.Bg != old.Bg || c.Symbol == "●" {
					t.Fatal("volume changed the background or invented a delivery")
				}
				if theme.look.Depth == clistyle.NoColor && c.Fg != old.Fg {
					t.Fatal("NO_COLOR introduced color")
				}
				colors[c.Fg] = true
			}
			if len(start) != expected || len(end) != expected || slices.Equal(start, end) || !thick {
				t.Fatalf("%s %v: wrong crest motion %v -> %v thick=%v", theme.name, r.key, start, end, thick)
			}
			if theme.look.Depth == clistyle.TrueColor && len(colors) < 8 {
				t.Fatal("missing gradient")
			}
		}
	}
}

func TestPulseFlowViewPicker(t *testing.T) {
	for _, w := range []uint16{60, 100, 160, 210} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			a := liveScene(t, "live-flow", boardLooks()[0].look)
			b := &BoardSession{app: a}
			draw := func(height uint16) *tui.Buffer {
				frame := tui.EmptyBuffer(tui.NewRect(0, 0, w, height))
				a.renderFrame(frame)
				return b.capturePulse(frame)
			}
			click := func(hit tui.Rect) {
				t.Helper()
				if hit.IsEmpty() {
					t.Fatal("missing click target")
				}
				b.Input(tui.MouseInputEvent(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.X, Row: hit.Y}))
			}
			sample := a.flow.traffic
			if !bufferContains(draw(36), "View  Lines ▾") {
				t.Fatal("no picker")
			}
			for _, mode := range []flowView{flowGlobe, flowLines} {
				click(a.flow.viewHit)
				menu := draw(36)
				if !bufferContains(menu, flowViewMenu) || len(a.menu.entries) != 2 || b.AnimationDelay() != 0 {
					t.Fatal("menu missing or still animating")
				}
				for _, name := range flowViewNames {
					if !bufferContains(menu, name) {
						t.Fatalf("missing %s choice", name)
					}
				}
				click(a.menu.surface.state.frame.List.Geometry[mode].Visible)
				before := draw(36)
				if a.menu != nil || !bufferContains(before, "View  "+flowViewNames[mode]+" ▾") || len(a.pulse.routes) == 0 || b.AnimationDelay() == 0 {
					t.Fatalf("did not switch to %s", flowViewNames[mode])
				}
				switch mode {
				case flowGlobe:
					if a.pulse.routes[0].back == nil || !bufferContains(before, "↑") {
						t.Fatal("missing nodes")
					}
					click(a.flow.rotate[1])
					rotated := draw(36)
					if a.flow.rotation != 1 || len(tui.Diff(before, rotated)) < 5 {
						t.Fatal("globe did not rotate")
					}
					b.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyUp}, 0))
					if len(tui.Diff(before, draw(36))) != 0 {
						t.Fatal("reverse turn didn't restore the projection")
					}
				case flowLines:
					heading := "RECEIVER"
					if w == 60 {
						heading = "RECEIV IN 60s"
					}
					if !bufferContains(before, heading) || !a.flow.rotate[0].IsEmpty() || a.pulse.routes[0].back != nil {
						t.Fatal("stale view geometry")
					}
				}
				next := b.Animate(a.nowMS + 280)
				if len(tui.Diff(before, next)) == 0 || len(a.jobs) != 0 || a.flow.traffic != sample || !a.flow.history {
					t.Fatalf("%s stopped moving or replaced sample", flowViewNames[mode])
				}
				draw(8)
				if len(a.pulse.routes) != 0 {
					t.Fatal("offscreen routes survived resize")
				}
				draw(36)
			}
			b.Input(tui.KeyInputEvent(tui.CharKey('v'), 0))
			if !bufferContains(draw(36), flowViewMenu) {
				t.Fatal("no keyboard picker")
			}
			for _, kind := range []tui.KeyCodeKind{tui.KeyDown, tui.KeyEnter} {
				b.Input(tui.KeyInputEvent(tui.KeyCode{Kind: kind}, 0))
				draw(36)
			}
			if a.menu != nil || a.flow.view != flowGlobe {
				t.Fatal("keyboard did not choose Globe")
			}
		})
	}
}

func TestPulseGlobeDensity(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	b := &BoardSession{app: a}
	a.flow.view = flowGlobe
	// A ring with 64 distinct names and one additional sender. The
	// overflow route must retain its receiver on the second page.
	var flows []trafficFlow
	id := func(i int) *string { return ptr(fmt.Sprintf("agent%02d", i)) }
	for i := range 64 {
		flows = append(flows, trafficFlow{id(i), id((i + 1) % 64), 2})
	}
	flows = append(flows, trafficFlow{id(64), id(0), 1})
	data, err := newExchangeTraffic(0, meteredNow, flows)
	if err != nil {
		t.Fatal(err)
	}
	a.flow.apply(data, meteredNow)
	draw := func(height uint16) *tui.Buffer {
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 193, height))
		a.renderFrame(frame)
		return frame
	}
	seen := map[bool]bool{}
	for turn := range 24 {
		frame := draw(53)
		if len(a.pulse.routes) != 64 || !bufferContains(frame, "64 agents   ·   64 routes   ‹ 1/2 ›") {
			t.Fatalf("turn %d: got %d routes", turn, len(a.pulse.routes))
		}
		nodes := map[int]bool{}
		for _, r := range a.pulse.routes {
			at := r.ports[0]
			nodes[at] = true
			c := frame.Content[at]
			if (c.Symbol == "◇") != c.Modifier.Contains(tui.ModifierDim) || (c.Symbol != "◆" && c.Symbol != "◇") {
				t.Fatalf("port overwritten or incorrectly shaded: %+v", c)
			}
			if r.key.from == "agent32" {
				seen[c.Modifier.Contains(tui.ModifierDim)] = true
			}
		}
		if len(nodes) != 64 {
			t.Fatal("overlapping nodes")
		}
		b.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyDown}, 0))
	}
	if len(seen) != 2 {
		t.Fatal("rotation did not move the node between hemispheres")
	}
	b.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyRight}, 0))
	if !bufferContains(draw(53), "2 agents   ·   1 routes   ‹ 2/2 ›") || len(a.pulse.routes) != 1 || a.pulse.routes[0].key != (flowRoute{"agent64", "agent00"}) {
		t.Fatal("lost overflow route")
	}
	b.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyLeft}, 0))
	draw(26)
	if a.flow.pages <= 2 || len(a.pulse.routes) == 0 || len(a.pulse.routes) >= 64 {
		t.Fatal("legends did not adapt to a short terminal")
	}
}

func TestPulseGlobeDelivery(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	b := &BoardSession{app: a}
	a.flow.view = flowGlobe
	b.Input(tui.KeyInputEvent(tui.CharKey('H'), 0))
	const now = meteredNow + 500
	a.nowMS = now
	draw := func() *tui.Buffer {
		base := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
		a.renderFrame(base)
		return b.capturePulse(base)
	}
	if !bufferContains(draw(), "6 routes") || len(a.flow.flights) != 0 || len(a.pulse.routes) != 6 {
		t.Fatal("live mode must keep measured routes without inventing a delivery")
	}
	next, err := newExchangeTraffic(0, now, []trafficFlow{{ptr("core"), ptr("infra"), 33}})
	if err != nil || !a.flow.apply(next, now) {
		t.Fatal("gain missing")
	}
	first := draw()
	if len(a.pulse.routes) != 1 {
		t.Fatal("missing live path")
	}
	r := a.pulse.routes[0]
	if first.Content[r.ports[0]].Symbol != "◉" {
		t.Fatal("send missing")
	}
	middle, last := b.Animate(now+270), b.Animate(now+580)
	if middle.Content[r.path[270*len(r.path)/567]].Symbol != "●" || last.Content[r.ports[1]].Symbol != "◉" {
		t.Fatal("flight or arrival missing")
	}
	for _, age := range []uint64{0, 270, 580} {
		frame := b.Animate(now + age)
		i := min(len(r.path)-1, int(age)*len(r.path)/567)
		if frame.Content[r.path[i]].Modifier.Contains(tui.ModifierDim) != r.back[i] {
			t.Fatal("packet brightness did not follow depth")
		}
	}
	quiet := b.Animate(now + 5001)
	if b.AnimationDelay() != 0 || len(tui.Diff(quiet, a.pulse.base)) != 0 || len(a.jobs) != 0 {
		t.Fatal("stale data kept moving or scheduled reads")
	}
	a.nowMS = now
	a.snapshot().Preferences.MotionOff = true
	draw()
	if b.AnimationDelay() != 0 || len(a.pulse.routes) != 1 {
		t.Fatal("motion off lost static data or kept moving")
	}
}

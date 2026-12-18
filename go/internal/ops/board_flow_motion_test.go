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
			if bufferContains(frame, label) || bufferContains(before, label) || a.flow.heat.hovered != top.key || a.flow.heat.selected() != (flowRoute{}) {
				t.Fatalf("hover took ownership of %q", label)
			}
			for _, route := range a.pulse.routes {
				if route.sample == 0 {
					t.Fatal("hover froze traffic")
				}
			}
			mouse(at, tui.MouseDown)
			frame = draw()
			if !bufferContains(frame, label) {
				t.Fatalf("no pinned trace caption %q", label)
			}
			for _, route := range a.pulse.routes {
				if (route.sample != 0) != (route.key == top.key) {
					t.Fatal("unrelated routes still animated while tracing")
				}
			}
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
			mouse(at, tui.MouseDown)
			if !bufferContains(draw(), label) || board.AnimationDelay() != 0 {
				t.Fatal("reduced motion should allow static tracing")
			}
			mouse(at, tui.MouseDown)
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
			if !bufferContains(draw(36), "● Lines") {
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
				if a.menu != nil || !bufferContains(before, "● "+flowViewNames[mode]) || len(a.pulse.routes) == 0 || b.AnimationDelay() == 0 {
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
	if !bufferContains(draw(53), "2 agents   ·   1 route   ‹ 2/2 ›") || len(a.pulse.routes) != 1 || a.pulse.routes[0].key != (flowRoute{"agent64", "agent00"}) {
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

func TestFlowViewDirectSwitch(t *testing.T) {
	for _, width := range []uint16{60, 80, 160, 210} {
		for _, tab := range []OpsTab{TabAgents, TabActivity} {
			a := liveScene(t, "live-flow", boardLooks()[0].look)
			a.tab = tab
			sample := a.flow.traffic
			draw := func() *tui.Buffer {
				b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				a.renderFrame(b)
				return b
			}
			first := draw()
			if !bufferContains(first, "Space") || !bufferContains(first, "● Lines") || !bufferContains(first, "○ 3D Globe") {
				t.Fatalf("incomplete control %d tab %d", width, tab)
			}
			hits := a.flow.choices
			for i, k := range " [] " {
				a.key(plainKey(tui.CharKey(k)))
				frame := draw()
				if a.flow.view != flowView((i+1)%2) || a.menu != nil || a.flow.choices != hits || !bufferContains(frame, "● "+flowViewNames[a.flow.view]) || a.flow.traffic != sample || len(a.jobs) > 0 {
					t.Fatalf("switch %q on %d, tab %d", k, width, tab)
				}
			}
			for _, v := range []flowView{flowGlobe, flowLines} {
				hit := hits[v]
				a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: hit.X, Row: hit.Y})
				if h := draw().At(hit.X, hit.Y); !h.Modifier.Contains(tui.ModifierUnderlined) {
					t.Fatal("missing hover")
				}
				clickAt(a, hit)
				draw()
				if a.flow.view != v || a.menu != nil {
					t.Fatal("not a direct switch")
				}
			}
			a.key(plainKey(tui.CharKey('v')))
			draw()
			a.key(plainKey(tui.CharKey(']')))
			if a.flow.view != flowLines {
				t.Fatal("shortcut through overlay")
			}
		}
	}
	if flowShortcut(Bindings{"space": &Action{Verb: "test-custom"}}, "space") {
		t.Fatal("advertised an unavailable key")
	}
}

func TestFlowMeterFromMeasuredBuckets(t *testing.T) {
	for _, look := range boardLooks() {
		a := liveScene(t, "live-flow", look.look)
		a.flow.view = flowGlobe
		a.flow.history = false
		a.flow.span = 60000
		a.flow.buckets = make([]uint64, 61)
		draw := func() *tui.Buffer {
			b := tui.EmptyBuffer(tui.NewRect(0, 0, 188, 53))
			a.renderFrame(b)
			return b
		}
		empty := draw()
		if len(a.pulse.meter.points) != 0 {
			t.Fatal("empty buckets lit an meter")
		}
		a.flow.buckets[60] = 101
		recent := draw()
		if len(a.pulse.meter.points) == 0 || len(tui.Diff(empty, recent)) < 8 || a.pulse.meter.flash != 0 {
			t.Fatal("missing measured history or false live burst")
		}
		age := func() float64 {
			var n int
			for _, pt := range a.pulse.meter.points {
				n += int(pt.age)
				if empty.Content[pt.at].Symbol != " " {
					t.Fatal("data erased a foreground label")
				}
			}
			return float64(n) / float64(len(a.pulse.meter.points))
		}
		if x := age(); x >= 50 {
			t.Fatalf("newest bin at %v", x)
		}
		a.flow.buckets[60], a.flow.buckets[0] = 0, 101
		if len(tui.Diff(recent, draw())) == 0 || len(a.pulse.meter.points) == 0 || age() <= 205 {
			t.Fatal("older messages must move left")
		}
		a.flow.flights = map[flowRoute]uint64{{"core", "infra"}: meteredNow}
		session := &BoardSession{app: a}
		first := session.capturePulse(draw())
		if a.pulse.meter.flash != meteredNow {
			t.Fatal("missing gain pulse")
		}
		prev := slices.Clone(first.Content)
		next := session.Animate(meteredNow + 540)
		if !slices.Equal(first.Content, prev) || len(tui.Diff(first, next)) == 0 {
			t.Fatal("previous buffer reused or no pulse")
		}
		n := uint64(550)
		if alloc := testing.AllocsPerRun(30, func() { n += 60; session.Animate(meteredNow + n) }); alloc > 0 {
			t.Fatalf("replay allocs: %f", alloc)
		}
		if len(tui.Diff(session.Animate(meteredNow+5000), a.pulse.base)) != 0 {
			t.Fatal("stale pulse")
		}
		a.nowMS = meteredNow
		a.flow.history = true
		draw()
		if a.pulse.meter.flash != 0 {
			t.Fatal("history repeated a live gain")
		}
		a.snapshot().Preferences.MotionOff = true
		still := draw()
		if len(a.pulse.meter.points) > 0 || session.AnimationDelay() != 0 || len(tui.Diff(still, empty)) == 0 {
			t.Fatal("static history missing or moving")
		}
		a.snapshot().Preferences.MotionOff = false
		a.flow.failed = true
		draw()
		if len(a.pulse.meter.points) > 0 {
			t.Fatal("failed sample animated")
		}
		a.flow.failed = false
		a.flow.span = 3600000
		draw()
		if len(a.pulse.meter.points) > 0 {
			t.Fatal("mislabelled history")
		}
	}
}

func TestFlowViewQuietGlobe(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	a.flow.view = flowGlobe
	traffic, err := newExchangeTraffic(0, meteredNow, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.flow.apply(traffic, meteredNow)
	frame := tui.EmptyBuffer(tui.NewRect(0, 0, 100, 34))
	a.renderFrame(frame)
	if !bufferContains(frame, "No identified routes") || a.flow.page != 0 || len(a.pulse.routes) > 0 || len(a.pulse.meter.points) > 0 || a.flow.routes.globe == nil {
		t.Fatal("empty globe displayed a route, emitted light or lost its geometry")
	}
}

package ops

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestFlowEchoRequiresExactPreviewEvidence(t *testing.T) {
	page := Obj("items", []any{
		Obj("sender", Obj("identityId", "alpha"), "recipientId", "beta", "preparedAtMs", Num(2010), "preview", "check this", "responsePreview", "確認了", "final", Obj("status", "retained", "submittedAtMs", Num(5010), "expiresAtMs", Num(8000))),
		Obj("sender", Obj("identityId", "other"), "recipientId", "beta", "preparedAtMs", Num(2011), "preview", "wrong sender"),
	})
	k := flowRoute{"alpha", "beta"}
	rev := flowRoute{"beta", "alpha"}
	talk := flowSignal{at: 2000, step: 1000, n: 1}
	reply := flowSignal{at: 5000, step: 1000, n: 1, reply: true}
	if talk.match(page, k, 1000, 6000).text != "check this" || reply.match(page, rev, 1000, 6000).text != "確認了" {
		t.Fatal("missing prompt or reversed reply")
	}
	for _, e := range []flowEcho{
		talk.match(page, rev, 1000, 6000), reply.match(page, k, 1000, 6000),
		reply.match(page, rev, 1000, 8000), talk.match(page, k, 2011, 6000),
		talk.match(page, k, 1000, 2000), (flowSignal{at: 1000, step: 1000}).match(page, k, 0, 6000),
	} {
		if e.text != "" {
			t.Fatal("crossed route, window, bucket or expiry")
		}
	}
	for _, bad := range []string{"private --receipt [redacted]", "secret", "https://example.invalid", "!echo hello"} {
		if echoFragment(bad) != "" {
			t.Fatal("unexpected command or sensitive preview")
		}
	}
}

func TestFlowEchoReadAndPrivacy(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	from, to := "iris", "ben"
	key := flowRoute{from, to}
	for _, id := range []string{from, to} {
		a.snapshot().Roster.Members[id] = &OpsMember{ID: id, Name: id}
	}
	data, buckets := readFlow(Obj("sinceMs", Num(0), "observedAtMs", Num(60000), "bucketMs", Num(1000), "rows", []any{
		Obj("bucketStartMs", Num(59000), "senderIdentityId", from, "recipientIdentityId", to, "kind", "talk", "count", Num(3)),
	}))
	if data == nil {
		t.Fatal("missing flow")
	}
	f := &a.flow
	f.span, f.buckets = 60000, buckets
	a.nowMS = 60000
	f.apply(data, a.nowMS)
	now := time.Now()
	if _, ok := a.flowEchoJob(now); ok {
		t.Fatal("Lines must never read previews")
	}
	f.chooseView(flowGlobe)
	a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 188, 53)))
	job, ok := a.flowEchoJob(now)
	if !ok {
		t.Fatal("missing preview read")
	}
	if _, ok := a.flowEchoJob(now.Add(time.Hour)); ok {
		t.Fatal("second concurrent read")
	}
	program := filepath.Join(t.TempDir(), "tmt")
	writeRawExecutable(t, program, `case "$(cat)" in
  *requests.list*recipientId*ben*) printf '%s\n' '{"items":[{"sender":{"identityId":"iris"},"recipientId":"ben","preview":"你好 world","preparedAtMs":59400}]}' ;;
  *) exit 3 ;;
 esac`)
	result := job.work(&Core{executable: program})
	result(a)
	if f.echo.samples[key].text != "你好 world" {
		t.Fatalf("preview missing %#v", f.echo.samples)
	}
	if _, ok := a.flowEchoJob(now.Add(time.Second)); ok {
		t.Fatal("refetched stable bucket")
	}
	draw := func(w uint16) *tui.Buffer {
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, w, 36))
		a.renderFrame(frame)
		return frame
	}
	for _, width := range []uint16{60, 80, 100, 160, 188, 210} {
		frame := draw(width)
		if !bufferContains(frame, "你好") {
			t.Fatalf("preview clipped at %d", width)
		}
	}
	board := &BoardSession{app: a}
	board.capturePulse(draw(188))
	if len(a.pulse.echoes) == 0 {
		t.Fatal("no movement under measured load")
	}
	if n := testing.AllocsPerRun(20, func() { board.Animate(a.nowMS + 25) }); n != 0 {
		t.Fatalf("caption replay allocated %v", n)
	}
	a.key(plainKey(tui.CharKey('c')))
	if _, ok := a.flowEchoJob(now); ok || f.echo != nil || bufferContains(draw(188), "你好") {
		t.Fatal("hidden preview still available")
	}
	clickAt(a, f.captionHit)
	draw(188)
	if _, ok := a.flowEchoJob(now); !ok {
		t.Fatal("new context not started")
	}
	result(a)
	if len(f.echo.samples) != 0 {
		t.Fatal("late reply after hiding")
	}
}

func TestFlowViewOpensPaintedChat(t *testing.T) {
	for _, mode := range []flowView{flowLines, flowGlobe} {
		for _, width := range []uint16{60, 80, 160, 188} {
			a := populatedBoard(t, boardLooks()[0].look, 2, 4)
			a.nowMS = meteredNow
			a.snapshot().Preferences.LiveBoardOff = false
			ids := a.snapshot().Roster.Squads[0].Members
			from, to := ids[0], ids[1]
			d, err := newExchangeTraffic(0, meteredNow, []trafficFlow{{&from, &to, 32}, {&to, &from, 15}})
			if err != nil {
				t.Fatal(err)
			}
			a.flow.open, a.flow.view = true, mode
			a.flow.apply(d, meteredNow)
			draw := func() *tui.Buffer {
				b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				a.renderFrame(b)
				return b
			}
			draw()
			if len(a.flow.members) < 4 {
				t.Fatalf("missing hits %d %d", mode, width)
			}
			var target flowMemberHit
			for _, m := range a.flow.members {
				if m.id == to && (target.id == "" || m.area.Width == 2) {
					target = m
				}
			}
			if target.id == "" {
				t.Fatal("missing target")
			}
			a.mouse(tui.MouseEvent{Column: target.area.X, Row: target.area.Y, Kind: tui.MouseMoved})
			if c := draw().At(target.area.X, target.area.Y); !c.Modifier.Contains(tui.ModifierUnderlined) {
				t.Fatal("no hover")
			}
			if a.flow.heat.selected() != (flowRoute{}) || len(a.pulse.routes) != 2 {
				t.Fatal("hover selected a route")
			}
			route := a.pulse.routes[1]
			at := route.path[len(route.path)/2]
			mouse := tui.MouseEvent{Column: uint16(at % int(width)), Row: uint16(at / int(width)), Kind: tui.MouseMoved}
			a.mouse(mouse)
			draw()
			for _, r := range a.pulse.routes {
				if r.sample == 0 {
					t.Fatal("hover stopped another route")
				}
			}
			if a.flow.heat.hovered == (flowRoute{}) || a.flow.heat.pinned != (flowRoute{}) {
				t.Fatal("no separate highlight")
			}
			mouse.Kind, mouse.Button = tui.MouseDown, tui.MouseLeft
			a.mouse(mouse)
			if a.menu == nil || len(a.menu.entries) != 3 {
				t.Fatal("missing endpoint choices")
			}
			draw()
			a.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEsc}})
			draw()
			a.workspace.Selected = &OpsTarget{Kind: TargetMember, Identity: from}
			clickAt(a, target.area)
			if a.flow.open || a.tab != TabAgents || !a.messageField() || a.input.target.Identity != to || len(a.jobs) > 0 {
				t.Fatalf("wrong chat %d %d, input=%v", mode, width, a.input != nil)
			}
		}
	}
}

func TestFlowCaptionClipsWholeGlyphs(t *testing.T) {
	line := tui.EmptyBuffer(tui.NewRect(0, 0, 5, 1))
	line.SetString(0, 0, "好a好", tui.NewStyle())
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 5, 1))
	b.SetString(0, 0, "<   >", tui.NewStyle())
	c := flowCaption{at: 1, width: 3, cells: line.Content, speed: 100}
	c.paint(b, 100)
	if !bufferContains(b, "< a >") {
		t.Fatalf("split glyph at mask %v", b.Content)
	}
	c.paint(b, 200)
	if !bufferContains(b, "<a好>") {
		t.Fatalf("lost glyph %v", b.Content)
	}
}

func TestFlowEchoDepthAndHue(t *testing.T) {
	for _, tc := range boardLooks() {
		t.Run(tc.name, func(t *testing.T) {
			l := studioLook(tc.look)
			line := func(depth int, reply bool) []tui.BufferCell {
				return l.echoLine("a → b   ", "你好 world", reply, depth, 0, 6, false)
			}
			back, front := line(0, false), line(3, false)
			if back[0].Fg == front[0].Fg && back[0].Modifier == front[0].Modifier {
				t.Fatal("depth invisible with a single conversation")
			}
			if tc.name == "NO_COLOR" {
				for _, c := range front {
					if c.Fg != tui.ResetColor {
						t.Fatal("unexpected color in monochrome")
					}
				}
				return
			}
			if front[0].Fg == line(3, true)[0].Fg || front[0].Fg == front[8].Fg {
				t.Fatal("lost direction or name hue")
			}
			if l.Depth != clistyle.TrueColor {
				return
			}
			paper, ok := l.canvas()
			if !ok {
				t.Fatal("missing preview palette")
			}
			distance := func(c tui.Color) int {
				diff := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }
				return diff(c.R, paper.R) + diff(c.G, paper.G) + diff(c.B, paper.B)
			}
			last := 0
			for d := 0; d < 4; d++ {
				row := line(d, false)
				if row[8].Fg != row[9].Fg || row[10].Fg != row[11].Fg {
					t.Fatal("split wide character")
				}
				level := distance(row[8].Fg)
				if level <= last || level <= distance(row[17].Fg) {
					t.Fatalf("flat layer or tail at depth %d, contrast %d", d, level)
				}
				last = level
			}
			if last < 4*distance(back[8].Fg) {
				t.Fatal("foreground and far field too close")
			}
		})
	}
}

func TestFlowEchoLightTravelsWithGraphemes(t *testing.T) {
	l := studioLook(boardLooks()[0].look)
	cells := l.echoLine("lin → sol   ", "測試字串中有光影明暗", false, 3, 0, 6, false)
	colors := map[tui.Color]bool{}
	for i := 12; i < 32; i += 2 {
		colors[cells[i].Fg] = true
		if cells[i].Fg != cells[i+1].Fg {
			t.Fatal("wide glyph shaded twice")
		}
	}
	if len(colors) < 7 || cells[0].Fg == cells[1].Fg || cells[1].Fg == cells[2].Fg {
		t.Fatal("missing individual glyph highlights")
	}
	frame := tui.EmptyBuffer(tui.NewRect(0, 0, 32, 1))
	c := flowCaption{cells: cells, width: 32, speed: 100}
	c.paint(frame, 0)
	letter := frame.Content[14]
	c.paint(frame, 100)
	if frame.Content[13] != letter || letter.Symbol != "試" {
		t.Fatal("letter lost its ink during replay")
	}
}

func TestFlowEchoSweepRevealsThenClears(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		l := studioLook(boardLooks()[0].look)
		cells := l.echoLine("lin → sol   ", "a b 測試流動 abcdefghijklmnop", false, 3, 0, 3, false)
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 34, 1))
		frame.SetString(0, 0, "<"+strings.Repeat(" ", 32)+">", tui.NewStyle())
		c := flowCaption{at: 1, width: 32, cells: cells, speed: 3000, depth: 3, paper: l.echoPaper(), reverse: reverse}
		seen := false
		for now := uint64(0); now < 3000; now += 25 {
			c.sweep(frame, now, tui.Rect{})
			if frame.Content[0].Symbol != "<" || frame.Content[33].Symbol != ">" {
				t.Fatal("light crossed a mask")
			}
			for i := 1; i <= 32; i++ {
				cell := frame.Content[i]
				if cell.Symbol == "測" {
					seen = true
				}
				if (cell.Symbol == "") != (clistyle.DisplayWidth(frame.Content[i-1].Symbol) == 2) {
					t.Fatalf("broken wide character at %d, time %d", i, now)
				}
			}
		}
		if !seen || !bufferContains(frame, "<"+strings.Repeat(" ", 32)+">") {
			t.Fatal("preview must emerge and fade completely")
		}
		c.flight = 3000
		c.sweep(frame, 3300, tui.Rect{})
		if !bufferContains(frame, "✦") {
			t.Fatal("missing delivery flash")
		}
		if n := testing.AllocsPerRun(20, func() { c.sweep(frame, 3300, tui.Rect{}) }); n != 0 {
			t.Fatalf("sweep allocations %v", n)
		}
	}
}

func TestFlowEchoPointerFollowsSeparatePhrases(t *testing.T) {
	frame := tui.EmptyBuffer(tui.NewRect(8, 4, 100, 16))
	spot := tui.NewRect(58, 12, 1, 1)
	row := func(y int, reverse bool) echoLight {
		r := flowCaption{at: (8 + y) * 100, width: 100, depth: 3, reverse: reverse}
		return r.lightAt(frame, spot)
	}
	center := row(0, false)
	if center.intensity(50, false) != 100 || center.intensity(30, false) == 0 || center.intensity(70, false) != 0 || row(0, true).intensity(70, false) == 0 {
		t.Fatal("the phrase should taper along its direction of travel")
	}
	for _, side := range []int{-1, 1} {
		near, far := row(side, false), row(2*side, false)
		if near.intensity(50-side*6, false) <= near.intensity(50, false) || far.intensity(50+side*12, false) == 0 || far.intensity(50, false) != 0 || near.peak <= far.peak {
			t.Fatal("neighboring glints must separate from the pointer and from each other")
		}
		if row(3*side, false).peak != 0 || row(6*side, false).peak != 0 {
			t.Fatal("lost dark space between phrases")
		}
	}
}

func TestFlowEchoPointerLight(t *testing.T) {
	for _, tc := range boardLooks() {
		t.Run(tc.name, func(t *testing.T) {
			l := studioLook(tc.look)
			// A uniform run isolates the lamp from each glyph's own luminance.
			cells := tui.EmptyBuffer(tui.NewRect(0, 0, 64, 1))
			cells.SetString(0, 0, strings.Repeat("x", 30)+"好"+strings.Repeat("x", 32), l.echoInk(clistyle.RoleLink, 48))
			frame := tui.EmptyBuffer(tui.NewRect(0, 0, 128, 12))
			r := flowCaption{at: 128 * 6, width: 64, cells: cells.Content, speed: 5000, depth: 3, paper: l.echoPaper()}
			spot := tui.NewRect(32, 6, 1, 1)
			r.sweep(frame, 0, spot)
			at := func(x uint16) tui.BufferCell { return *frame.At(x, 6) }
			if at(30).Symbol != "好" || at(31).Symbol != "" || at(30).Fg != at(31).Fg || at(30).Modifier != at(31).Modifier {
				t.Fatal("split glyph in the pool")
			}
			if at(32).Symbol != "x" || at(41).Symbol != "x" || at(51).Symbol != " " || !at(32).Modifier.Contains(tui.ModifierBold) || at(41).Modifier.Contains(tui.ModifierBold) {
				t.Fatal("lost core, halo or outer boundary")
			}
			if l.Depth == clistyle.TrueColor {
				distance := func(c tui.Color) int {
					d := func(x, y uint8) int { return int(max(x, y) - min(x, y)) }
					return d(r.paper.R, c.R) + d(r.paper.G, c.G) + d(r.paper.B, c.B)
				}
				if !(distance(at(32).Fg) > distance(at(41).Fg) && distance(at(41).Fg) > distance(at(47).Fg)) {
					t.Fatal("flat falloff")
				}
				near := distance(at(32).Fg)
				r.depth = 0
				r.sweep(frame, 0, spot)
				if near <= distance(at(32).Fg) {
					t.Fatal("lost depth between planes")
				}
			} else if tc.name == "NO_COLOR" && at(32).Fg != tui.ResetColor {
				t.Fatal("monochrome got a color")
			}
			r.sweep(frame, 0, tui.Rect{})
			if at(32).Symbol != " " {
				t.Fatal("pointer left stale light")
			}
			if n := testing.AllocsPerRun(40, func() { r.sweep(frame, 100, spot) }); n != 0 {
				t.Fatalf("light allocations %v", n)
			}
		})
	}
}

func TestFlowLampFollowsPointerDuringReplay(t *testing.T) {
	for _, size := range [][2]uint16{{80, 24}, {188, 53}} {
		a := populatedBoard(t, studioLook(boardLooks()[0].look), 2, 4)
		a.chart = nil
		a.snapshot().Preferences.LiveWindow = ActivityMinute
		a.nowMS = meteredNow
		a.snapshot().Preferences.LiveBoardOff = false
		ids := a.snapshot().Roster.Squads[0].Members
		from, to := ids[0], ids[1]
		data, err := newExchangeTraffic(meteredNow-60000, meteredNow, []trafficFlow{{&from, &to, 15}})
		if err != nil {
			t.Fatal(err)
		}
		key := flowRoute{from, to}
		sig := flowSignal{at: meteredNow - 1000, step: 1000, n: 15}
		data.signals = map[flowRoute]flowSignal{key: sig}
		a.flow.open, a.flow.view, a.flow.span = true, flowGlobe, 60000
		a.flow.apply(data, meteredNow)
		a.flow.echo = &flowEchoFeed{samples: map[flowRoute]flowEcho{key: {signal: sig, text: "Look closer at the flow of messages", at: meteredNow - 500}}}
		session := &BoardSession{app: a}
		draw := func() *tui.Buffer {
			frame := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
			a.renderFrame(frame)
			return session.capturePulse(frame)
		}
		draw()
		if len(a.pulse.echoes) == 0 {
			t.Fatalf("missing caption lanes at %v: motion=%v span=%d window=%d area=%v", size, a.motionEnabled(), a.flow.span, a.liveWindow(), a.flow.sky)
		}
		r := a.pulse.echoes[0]
		for _, line := range a.pulse.echoes {
			if line.width > r.width {
				r = line
			}
		}
		move := func(x, y int) {
			session.Input(tui.MouseInputEvent(tui.MouseEvent{Kind: tui.MouseMoved, Column: uint16(x), Row: uint16(y)}))
		}
		place := func() { move(r.at%int(size[0])+r.width/2, r.at/int(size[0])) }
		now := meteredNow + 60
		first := slices.Clone(session.Animate(now).Content)
		place()
		lit := slices.Clone(session.Animate(now).Content)
		if slices.Equal(first, lit) || a.flow.heat.pinned != (flowRoute{}) || session.AnimationDelay() == 0 {
			t.Fatalf("missing light or motion at %d", size[0])
		}
		if slices.Equal(lit, session.Animate(now+360).Content) {
			t.Fatal("pointer paused motion")
		}
		move(0, 0)
		if !slices.Equal(first, session.Animate(now).Content) {
			t.Fatal("light did not clear")
		}
		a.snapshot().Preferences.MotionOff = true
		draw()
		before := session.HoverTarget()
		place()
		if session.HoverTarget() == before || session.AnimationDelay() != 0 {
			t.Fatal("static light must repaint without starting animation")
		}
		a.key(plainKey(tui.CharKey('c')))
		if bufferContains(draw(), "Look closer") {
			t.Fatal("lamp exposed hidden preview")
		}
	}
}

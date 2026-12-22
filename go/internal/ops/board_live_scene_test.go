package ops

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func liveScene(t *testing.T, state string, look Look) *boardApp {
	t.Helper()
	a := metered(t, look, meteredNow)
	a.snapshot().Preferences.LiveBoardOff = false
	// Exercise a saved short range regardless of the cold-start default.
	a.snapshot().Preferences.LiveWindow = ActivityMinute
	a.syncChartRange()
	a.localZone = time.UTC
	a.orch = newOrchState(meteredNow)
	switch state {
	case "live-activity":
		a.tab = TabActivity
	case "live-flow":
		a.flow.open, a.flow.history = true, true
		data, err := newExchangeTraffic(0, meteredNow, []trafficFlow{
			{ptr("core"), ptr("infra"), 32}, {ptr("gui"), ptr("core"), 22}, {ptr("core"), ptr("gui"), 12}, {ptr("infra"), ptr("gui"), 7}, {ptr("ops"), ptr("infra"), 17}, {ptr("gui"), ptr("ops"), 11},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.flow.apply(data, meteredNow)
	}
	return a
}
func TestActivityLiveFrames(t *testing.T) {
	for _, theme := range boardLooks() {
		for _, state := range []string{"live-providers", "live-activity", "live-flow"} {
			for _, width := range []uint16{160, 100, 60} {
				a := liveScene(t, state, theme.look)
				b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				a.renderFrame(b)
				assertBoardState(t, state, theme.name, width, 36, a)
				assertFrame(t, state, theme.name, b)
			}
		}
	}
}

func TestPulseSeparatorPass(t *testing.T) {
	for _, tab := range "123" {
		a := liveScene(t, "live-providers", boardLooks()[0].look)
		a.key(plainKey(tui.CharKey(tab)))
		if tab == '2' {
			a.dispatchCommand("Usage")
		}
		board := &BoardSession{app: a}
		draw := func(width uint16) *tui.Buffer {
			frame := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
			a.renderFrame(frame)
			return board.capturePulse(frame)
		}
		resume := chartResume(t)
		a.view.home.live.input.resumes = map[string]any{sceneMember: resume}
		a.sampleMeters(meteredNow)
		draw(160)
		if a.pulse.rail.duration != 0 {
			t.Fatal("first sample triggered a pass")
		}
		consumption := Path(resume, "consumption").(*Object)
		consumption.Set("sequence", Num(102))
		consumption.Set("inputTokens", Num(116))
		consumption.Set("observedAtMs", Num(102))
		const start = meteredNow + 5000
		a.sampleMeters(start)
		first := draw(160)
		if first.At(0, 7).Symbol != "▸" || board.AnimationDelay() == 0 {
			t.Fatalf("tab %c: missing launch", tab)
		}
		const duration = 1200 - 70*4
		frame := board.Animate(start + duration/2)
		if frame.At(56, 7).Symbol != "▸" || frame.At(49, 7).Symbol != "━" || *frame.At(0, 7) != *a.pulse.base.At(0, 7) {
			t.Fatalf("tab %c: divider streak did not travel", tab)
		}
		for x := uint16(0); x < 160; x++ {
			base := a.pulse.base.At(x, 7)
			if (x >= 112 || base.Symbol == "┬") && *base != *frame.At(x, 7) {
				t.Fatal("covered an OBS label or junction")
			}
		}
		a.sampleMeters(start + duration/2)
		resized := draw(60)
		if resized.At(30, 2).Symbol != "▸" {
			t.Fatal("duplicate sample restarted the pass or resize lost it")
		}
		end := board.Animate(start + duration)
		for x := uint16(0); x < 60; x++ {
			if *end.At(x, 2) != *a.pulse.base.At(x, 2) {
				t.Fatal("trail did not clear")
			}
		}
	}
}

func TestPulseFlowMotion(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	b := &BoardSession{app: a}
	const now = meteredNow + 1000
	a.nowMS = now
	draw := func() *tui.Buffer {
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
		a.renderFrame(frame)
		return b.capturePulse(frame)
	}
	before := draw()
	if b.AnimationDelay() != 60*time.Millisecond || len(tui.Diff(before, b.Animate(now+200))) == 0 {
		t.Fatal("no moving history currents")
	}
	next, err := newExchangeTraffic(0, now, []trafficFlow{{ptr("core"), ptr("infra"), 33}})
	if err != nil || !a.flow.apply(next, now+300) {
		t.Fatal("missing new message")
	}
	a.nowMS = now + 300
	start := draw()
	path := a.pulse.routes[0].path
	if start.Content[path[0]].Symbol != "●" {
		t.Fatal("packet did not launch")
	}
	mid, end := b.Animate(now+600), b.Animate(now+880)
	if b.AnimationDelay() != 33*time.Millisecond || mid.Content[path[300*len(path)/567]].Symbol != "●" || end.Content[path[len(path)-1]].Symbol != "●" {
		t.Fatal("packet did not travel to receiver")
	}
	after := b.Animate(now + 910)
	for _, i := range path {
		if after.Content[i].Symbol == "●" {
			t.Fatal("packet lingered")
		}
	}
	quiet := b.Animate(now + 5300)
	if b.AnimationDelay() != 0 || len(tui.Diff(quiet, a.pulse.base)) != 0 || len(a.jobs) != 0 {
		t.Fatal("stale motion or acquisition on replay")
	}
	a.snapshot().Preferences.MotionOff = true
	a.nowMS = now + 400
	draw()
	if b.AnimationDelay() != 0 {
		t.Fatal("motion disabled")
	}
}

func TestLivePanelStaysPutAcrossTabs(t *testing.T) {
	for _, size := range [][2]uint16{{88, 26}, {100, 30}, {160, 36}, {210, 53}} {
		a := liveScene(t, "live-providers", boardLooks()[0].look)
		draw := func() *tui.Buffer {
			frame := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
			a.renderFrame(frame)
			return frame
		}
		draw()
		if _, ok := a.flowJob(time.Now()); !ok {
			t.Fatal("visible Agents panel did not request traffic")
		}
		a.flow.reading = false
		for i := range 2 {
			data, err := newExchangeTraffic(0, meteredNow+uint64(i), []trafficFlow{{ptr("core"), ptr("infra"), uint64(i + 1)}})
			if err != nil {
				t.Fatal(err)
			}
			a.flow.apply(data, meteredNow+uint64(i))
		}
		a.nowMS = meteredNow + 1
		first := draw()
		for _, tab := range "1231" {
			a.key(plainKey(tui.CharKey(tab)))
			if tab == '2' {
				dispatch, _ := encodeFrame(draw())
				if strings.Contains(dispatch[2], "TOK") || strings.Contains(dispatch[6], "BURN") {
					t.Fatal("usage panel obscures routing controls")
				}
				a.dispatchCommand("Usage")
			}
			frame := draw()
			lines, _ := encodeFrame(frame)
			if (tab == '3') != a.flow.open || tab == '2' && a.tab != TabActivity {
				t.Fatal("tab key did not switch")
			}
			if !strings.Contains(lines[2], "TOK") || !strings.Contains(lines[6], "BURN") || !strings.Contains(lines[7], "OBS +1") || !strings.HasSuffix(lines[7], "█") {
				t.Fatalf("%v tab %c: %s", size, tab, strings.Join(lines[:9], "\n"))
			}
			for y := uint16(2); y <= 7; y++ {
				for x := range size[0] {
					if y == 7 && x < size[0]-48 || y < 7 && x >= a.pulse.numbers[2].area.X && x < a.leaderboard.area.X {
						continue
					}
					if *first.At(x, y) != *frame.At(x, y) {
						t.Fatalf("%v tab %c (%d,%d) changed: %v vs %v", size, tab, x, y, first.At(x, y), frame.At(x, y))
					}
				}
			}
		}
	}
}

func TestLiveDigitsEaseAndRetarget(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	b := &BoardSession{app: a}
	draw := func(now uint64, total uint64) *tui.Buffer {
		a.nowMS = now
		a.flow.total = total
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
		a.renderFrame(frame)
		return b.capturePulse(frame)
	}
	digits := func(frame *tui.Buffer) string {
		r := a.pulse.numbers[2].area
		return snapshotSurface(frame, "metric", r).text
	}
	const start = meteredNow + 100
	initial := digits(draw(start, 100))
	if got := digits(draw(start+10, 10000)); got != initial || b.AnimationDelay() != 33*time.Millisecond {
		t.Fatal("digits jumped")
	}
	mid := digits(b.Animate(start + 130))
	if mid == initial || mid == digits(a.pulse.base) {
		t.Fatal("missing intermediate whole number")
	}
	if digits(draw(start+130, 10)) != mid {
		t.Fatal("retarget jumped back")
	}
	last := digits(b.Animate(start + 750))
	if last == mid || last != digits(a.pulse.base) {
		t.Fatal("did not settle at the new count")
	}
	a.key(plainKey(tui.CharKey('2')))
	draw(start+800, 10)
	if a.pulse.numbers[2].running(a.nowMS) {
		t.Fatal("counted across unrelated metrics")
	}
}

func TestPulseProviderInk(t *testing.T) {
	drivers := []struct {
		id, hue string
		role    clistyle.Role
	}{{"agy", "cyan", clistyle.RoleAccent}, {"claude", "amber", clistyle.RoleWaiting}, {"codex", "green", clistyle.RoleText}}
	for _, theme := range boardLooks() {
		a := activityScene(t, "activity-1m", theme.look, [2]uint16{160, 36})
		a.snapshot().Preferences.LiveBoardOff = false
		a.orch = newOrchState(a.nowMS)
		var identities []any
		var u liveUsage
		for _, d := range drivers {
			identities = append(identities, Obj("id", d.id, "name", d.id, "runningDriver", d.id, "hue", d.hue))
			u.providers = append(u.providers, &liveProvider{id: d.id, members: 1, tokens: 10, latest: a.nowMS, trend: liveTrend{11: ptr(uint64(10))}})
		}
		a.references.agents = inventoryFromListed(Obj("identities", identities)).agents
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 240, 5))
		a.paintInstruments(frame, frame.Area, u)
		legend := uint16(0)
		x := a.leaderboard.area.X
		for i, d := range drivers {
			want := a.role(d.role).Fg
			if theme.look.Depth == clistyle.NoColor {
				want = tui.ResetColor
			}
			y := uint16(i + 1)
			for _, c := range []*tui.BufferCell{frame.At(legend, 4), frame.At(x, y), frame.At(x+13, y)} {
				if c.Symbol == " " || c.Fg != want {
					t.Fatalf("%s %s legend, label or meter: %+v want %v", theme.name, d.id, c, want)
				}
			}
			found := false
			for col := x + 14; col < frame.Area.Right(); col++ {
				if c := frame.At(col, y); c.Symbol == "▆" {
					found = true
					if c.Fg != want {
						t.Fatalf("%s %s trend color: %v want %v", theme.name, d.id, c.Fg, want)
					}
				}
			}
			if !found {
				t.Fatal("missing trend")
			}
			legend += uint16(len(d.id) + 4)
			a.references.agents[sceneMember] = a.references.agents[d.id]
			a.activityData.rows = map[string][]historySlice{sceneMember: {{inputTokens: 5}, {inputTokens: 4}, {inputTokens: 7}, {inputTokens: 1}, {inputTokens: 3}, {inputTokens: 6}}}
			for _, tab := range "12" {
				a.key(plainKey(tui.CharKey(tab)))
				if tab == '2' {
					a.dispatchCommand("Usage")
				}
				a.workspace.Selected = ptr(OpsTarget{Kind: TargetDigestAll})
				a.nowMS += 100
				a.observeBurn(map[string]*bool{sceneMember: ptr(true)}, a.nowMS)
				base := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
				a.renderFrame(base)
				found = false
				for _, h := range a.hits {
					if h.kind != hitRow || h.target.Identity != sceneMember {
						continue
					}
					for _, bar := range a.pulse.bars {
						if bar.area.Y != h.area.Y {
							continue
						}
						found = true
						if got := base.At(bar.area.X, bar.area.Y).Fg; got != want {
							t.Fatalf("%s %s tab %c member bar: %v want %v", theme.name, d.id, tab, got, want)
						}
					}
				}
				if !found {
					t.Fatalf("%s %s tab %c missing member spark", theme.name, d.id, tab)
				}
			}
		}
	}
}

func TestPulseMemberHighlights(t *testing.T) {
	for _, theme := range boardLooks() {
		for _, tab := range "12" {
			a := activityScene(t, "activity-1m", theme.look, [2]uint16{160, 36})
			a.snapshot().Preferences.LiveBoardOff = false
			a.orch = newOrchState(a.nowMS)
			a.key(plainKey(tui.CharKey(tab)))
			if tab == '2' {
				a.dispatchCommand("Usage")
			}
			a.references.agents[sceneMember] = inventoryAgent{runtime: ptr("agy"), hue: "cyan"}
			m := a.snapshot().Roster.Members[sceneMember]
			m.Activity = ObservedActivity{Phase: PhaseIdle}
			a.activityData.rows = map[string][]historySlice{sceneMember: {
				{inputTokens: 12}, {inputTokens: 6}, {inputTokens: 7}, {inputTokens: 1}, {inputTokens: 4}, {inputTokens: 2},
			}}
			b := &BoardSession{app: a}
			draw := func(now uint64) *tui.Buffer {
				a.nowMS = now
				frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
				a.renderFrame(frame)
				return b.capturePulse(frame)
			}
			draw(a.nowMS)
			if b.AnimationDelay() != 0 {
				t.Fatal("idle member launched a sweep")
			}
			start := a.nowMS + 100
			m.Activity.LastMS = ptr(start)
			draw(start)
			var stripe tui.Rect
			for _, h := range a.hits {
				if h.kind == hitRow && h.target.Kind == TargetMember && h.target.Identity == sceneMember {
					stripe = h.area
				}
			}
			var track tui.Rect
			for _, bar := range a.pulse.bars {
				if bar.area.Y == stripe.Y {
					track = bar.area
				}
			}
			if track.Width < 6 || track.Intersect(stripe) != track || b.AnimationDelay() == 0 {
				t.Fatalf("%s tab %c: no activity track in row %v, bars %v", theme.name, tab, stripe, a.pulse.bars)
			}
			lit := map[uint16]bool{}
			for dt := uint64(0); dt < 1500; dt += 60 {
				frame := b.Animate(start + dt)
				for x := track.X; x < track.Right(); x++ {
					c, base := frame.At(x, track.Y), a.pulse.base.At(x, track.Y)
					if c.Symbol != base.Symbol || c.Bg != base.Bg || (c.Modifier^base.Modifier)&tui.ModifierReversed != 0 {
						t.Fatalf("%s tab %c: sweep changed height or background at %d", theme.name, tab, x)
					}
					if !filledBar(base.Symbol) && *c != *base {
						t.Fatal("lit a gap")
					}
					if c.Modifier.Contains(tui.ModifierBold) && *c != *base {
						lit[x] = true
						if tab == '2' {
							switch theme.look.Depth {
							case clistyle.TrueColor:
								if c.Fg.B <= base.Fg.B || c.Fg.B <= c.Fg.G || c.Fg.G <= c.Fg.R {
									t.Fatalf("blue ink lost its hue or failed to brighten: %v -> %v", base.Fg, c.Fg)
								}
							case clistyle.ANSI16:
								if base.Fg != tui.BlueColor || c.Fg != tui.LightBlueColor {
									t.Fatalf("expected bright blue: %v -> %v", base.Fg, c.Fg)
								}
							case clistyle.NoColor:
								if c.Fg != base.Fg {
									t.Fatal("added color with NO_COLOR")
								}
							}
						}
						if frame.At(x, track.Y-1).Modifier.Contains(tui.ModifierBold) {
							t.Fatal("adjacent rows moved in lockstep")
						}
					}
				}
			}
			if len(lit) < 5 {
				t.Fatalf("%s tab %c: highlight reached only %d columns", theme.name, tab, len(lit))
			}
			end := b.Animate(start + sweepMS)
			if b.AnimationDelay() != 0 || len(tui.Diff(end, a.pulse.base)) != 0 {
				t.Fatal("member highlight left a trail after expiry")
			}
			m.Activity.LastMS = ptr(a.nowMS)
			a.snapshot().Preferences.MotionOff = true
			draw(a.nowMS)
			if b.AnimationDelay() != 0 {
				t.Fatal("member highlight ignored motion setting")
			}
		}
	}
}

func TestPulseMemberAfterglow(t *testing.T) {
	for _, theme := range boardLooks() {
		a := liveScene(t, "live-activity", theme.look)
		a.dispatchCommand("Usage")
		a.workspace.Selected = ptr(OpsTarget{Kind: TargetDigestAll})
		a.references.agents[sceneMember] = inventoryAgent{runtime: ptr("codex"), hue: "green"}
		a.snapshot().Roster.Members[sceneMember].Activity = ObservedActivity{Phase: PhaseIdle}
		// The full-width Savings list shows 16 intervals. Preserve
		// the six observed intervals at the live end of the track.
		a.activityData.rows = map[string][]historySlice{sceneMember: {
			{}, {}, {}, {}, {}, {}, {}, {}, {}, {},
			{inputTokens: 2}, {inputTokens: 1}, {}, {inputTokens: 1}, {inputTokens: 1}, {inputTokens: 2},
		}}
		a.observeBurn(map[string]*bool{sceneMember: ptr(true)}, meteredNow)
		b := &BoardSession{app: a}
		draw := func(age uint64) *tui.Buffer {
			a.nowMS = meteredNow + age
			frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
			a.renderFrame(frame)
			if b.AnimationDelay() != 0 {
				t.Fatal("afterglow must not schedule animation frames")
			}
			return frame
		}
		warm, dim, rising, cold := draw(sweepMS+2000), draw(sweepMS+6000), draw(sweepMS+10000), draw(burnCueMS)
		a.snapshot().Preferences.MotionOff = true
		off := draw(sweepMS)
		found := false
		for _, h := range a.hits {
			if h.kind != hitRow || h.target.Identity != sceneMember {
				continue
			}
			lines, _ := encodeFrame(cold)
			before, _, ok := strings.Cut(lines[h.area.Y], "█▄·▄▄█")
			if !ok {
				t.Fatal("missing member spark")
			}
			x, y := uint16(clistyle.DisplayWidth(before)), h.area.Y
			for i := x; i < x+6; i++ {
				base := *cold.At(i, y)
				if *off.At(i, y) != base {
					t.Fatal("motion off kept the afterglow")
				}
				for _, frame := range []*tui.Buffer{warm, dim, rising} {
					c := *frame.At(i, y)
					if c.Symbol != base.Symbol || c.Bg != base.Bg || i == x+2 && c != base {
						t.Fatal("afterglow changed height, background or a missing sample")
					}
				}
			}
			if theme.look.Depth == clistyle.TrueColor {
				peak, trough := warm.At(x+5, y).Fg.G, dim.At(x+5, y).Fg.G
				second, settled := rising.At(x+5, y).Fg.G, cold.At(x+5, y).Fg.G
				if !(peak > second && second > trough && trough > settled) || cold.At(x, y).Fg == cold.At(x+5, y).Fg {
					t.Fatalf("%s: expected two diminishing pulses and an idle gradient: %d %d %d %d", theme.name, peak, trough, second, settled)
				}
			}
			found = true
		}
		if !found {
			t.Fatal("no member on screen")
		}
	}
}

func TestPulseWorkingMemberBeforeTokenReport(t *testing.T) {
	for _, width := range []uint16{60, 120, 160, 210} {
		a := liveScene(t, "live-activity", boardLooks()[0].look)
		a.dispatchCommand("Usage")
		m := a.snapshot().Roster.Members[sceneMember]
		m.Waiting = true
		m.Activity = ObservedActivity{Phase: PhaseWorking, SinceMS: ptr(meteredNow - 60000)}
		a.sampleMeters(meteredNow)
		a.activityData.rows = map[string][]historySlice{sceneMember: {{inputTokens: 12, complete: true}}}
		b := &BoardSession{app: a}
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
		a.renderFrame(frame)
		lines, _ := encodeFrame(frame)
		space := " "
		if width >= 64 {
			space = "   "
		}
		if !strings.Contains(strings.Join(lines, "\n"), "● working"+space+"12 ") {
			t.Fatalf("%d: STATE and TOK misaligned", width)
		}
		b.capturePulse(frame)
		if a.burning(sceneMember) || b.AnimationDelay() == 0 {
			t.Fatal("fresh working state needs a highlight independently of burn")
		}
		b.Animate(meteredNow + sweepMS)
		if b.AnimationDelay() != 0 {
			t.Fatal("stale working state kept the timer alive")
		}
	}
}

func TestPulseUsageSweepAndAge(t *testing.T) {
	for _, theme := range boardLooks() {
		t.Run(theme.name, func(t *testing.T) {
			a := liveScene(t, "live-providers", theme.look)
			a.snapshot().Roster.Members[sceneMember].Activity = ObservedActivity{Phase: PhaseIdle}
			b := &BoardSession{app: a}
			a.snapshot().Preferences.LiveWindow = ActivityHour
			a.syncChartRange()
			resume := chartResume(t)
			rate := a.view.homeRate["product"]
			rate.input.resumes = map[string]any{sceneMember: resume}
			a.view.homeRate["product"] = rate
			a.view.home.live = rate
			a.meters = nil
			a.sampleMeters(meteredNow)
			draw := func() *tui.Buffer {
				frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
				a.renderFrame(frame)
				return b.capturePulse(frame)
			}
			draw()
			if len(a.pulse.bars) != 0 {
				t.Fatal("first reading launched a sweep")
			}
			consumption := Path(resume, "consumption").(*Object)
			consumption.Set("sequence", Num(102))
			consumption.Set("inputTokens", Num(1100))
			consumption.Set("observedAtMs", Num(102))
			const start = meteredNow + 5000
			a.sampleMeters(start)
			first := draw()
			if len(a.pulse.bars) == 0 || b.AnimationDelay() != 60*time.Millisecond {
				t.Fatal("no burn cue on a positive observation")
			}
			bar := a.pulse.bars[0].area
			before := *a.pulse.base.At(bar.X, bar.Y)
			launch := *first.At(bar.X, bar.Y)
			moved := false
			for dt := uint64(60); dt <= 1440; dt += 60 {
				next := b.Animate(start + dt)
				if launch != *next.At(bar.X, bar.Y) {
					moved = true
					break
				}
			}
			if before.Symbol != "▰" || !moved {
				t.Fatal("filled bar did not sweep")
			}
			quiet := b.Animate(start + sweepMS)
			if *quiet.At(bar.X, bar.Y) != *a.pulse.base.At(bar.X, bar.Y) || b.AnimationDelay() != 0 {
				t.Fatal("sweep failed to settle")
			}
			a.nowMS = start + 3_000_000
			old := *draw().At(bar.X, bar.Y)
			if old.Symbol != "▰" || theme.look.Depth != clistyle.NoColor && old == before {
				t.Fatalf("aging changed the value or failed to fade: %v -> %v", before, old)
			}
			a.nowMS = start + liveHourMS
			if c := draw().At(bar.X, bar.Y); c.Symbol == "▰" {
				t.Fatal("expired value stayed filled")
			}
		})
	}
}

func TestPulseLiveRouteWindow(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	a.key(plainKey(tui.CharKey('H')))
	next, err := newExchangeTraffic(0, meteredNow+1000, []trafficFlow{{ptr("core"), ptr("infra"), 33}})
	if err != nil || !a.flow.apply(next, meteredNow+1000) {
		t.Fatal("no observed gain")
	}
	a.nowMS = meteredNow + 90000
	draw := func() string {
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
		a.renderFrame(frame)
		lines, _ := encodeFrame(frame)
		return strings.Join(lines, "\n")
	}
	if s := draw(); !strings.Contains(s, "1/1 routes") || strings.Contains(s, "OBS +1") {
		t.Fatal(s)
	}
	a.key(plainKey(tui.CharKey('W')))
	if s := draw(); !strings.Contains(s, "Reading exchange traffic") || strings.Contains(s, "1/1 routes") || strings.Contains(s, "OBS +1") {
		t.Fatal(s)
	}
}

func TestActivityLiveListingHues(t *testing.T) {
	for _, theme := range boardLooks() {
		a := sceneBoard(t, theme.look)
		a.references.agents = map[string]inventoryAgent{
			"earlier": {runtime: ptr("unfamiliar")},
			"first":   {runtime: ptr("unfamiliar"), hue: "amber"},
			"second":  {runtime: ptr("another"), hue: "green"},
			"missing": {runtime: ptr("third")},
		}
		for _, tc := range []struct{ id, driver, hue string }{
			{"first", "unfamiliar", "amber"}, {"second", "another", "green"}, {"missing", "third", ""},
		} {
			style := providerStyle(a.look, tc.hue)
			if got := a.groupStyle(tc.driver); got != style {
				t.Errorf("%s group %s got %+v want %+v", theme.name, tc.driver, got, style)
			}
			if got, want := a.harnessStyle(tc.id), a.role(clistyle.RoleText).Patch(style); got != want {
				t.Errorf("%s member %s got %+v want %+v", theme.name, tc.id, got, want)
			}
		}
		if a.groupStyle("") != tui.NewStyle() || a.groupStyle("absent") != providerStyle(a.look, "") {
			t.Errorf("%s unknown group confused with a missing hue", theme.name)
		}
	}
}

func TestPulseMessageHistoryAndDelayedRead(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	board := &BoardSession{app: a}
	board.Draw(160, 36)
	job, ok := a.flowJob(time.Now())
	if !ok {
		t.Fatal("no traffic read")
	}
	core := fakeTMT(t, `[ "$*" = "api" ] || exit 9
case "$(cat)" in *'"operation":"board.flow"'*'"window":"60s"'*) ;; *) exit 8 ;; esac
echo '{"kinds":["talk","reply"],"sinceMs":3840000,"observedAtMs":3900000,"bucketMs":1000,"rows":[
{"bucketStartMs":3840000,"senderIdentityId":"a","recipientIdentityId":"b","kind":"talk","count":30},
{"bucketStartMs":3870000,"senderIdentityId":"a","recipientIdentityId":"b","kind":"reply","count":60},
{"bucketStartMs":3900000,"senderIdentityId":"a","recipientIdentityId":"b","kind":"talk","count":15}]}'`)
	board.Apply(job.Run(core))
	for _, tab := range "123" {
		board.Input(tui.KeyInputEvent(tui.CharKey(tab), tui.KeyModNone))
		if tab == '2' {
			a.dispatchCommand("Usage")
		}
		lines, _ := encodeFrame(board.Draw(160, 36))
		row := strings.Join(strings.Fields(lines[7]), " ")
		if !strings.Contains(row, "MSG 60s 105 ▄··········█···········▂") || len(a.flow.flights) > 0 || len(a.flow.gains) > 0 {
			t.Fatalf("tab %c: expected measured history without live delivery: %s", tab, row)
		}
	}
	next, err := newExchangeTraffic(0, 3906500, []trafficFlow{{ptr("a"), ptr("b"), 107}})
	at := a.flow.sampled + 6500
	if err != nil || !a.flow.apply(next, at) || len(a.flow.flights) > 0 || len(a.flow.recent) > 0 {
		t.Fatal("delayed read lost the increase or launched a stale flight")
	}
	a.nowMS = at
	frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
	a.renderFrame(frame)
	lines, _ := encodeFrame(frame)
	if !strings.Contains(lines[7], "OBS +2") || !strings.Contains(lines[7], "MSG 60s 107") {
		t.Fatal(lines[7])
	}
}

func TestActivityFlowObservation(t *testing.T) {
	sample := func(n int) *exchangeTraffic {
		result, _ := readFlow(Obj("sinceMs", Num(0), "observedAtMs", Num(5000), "rows", []any{
			Obj("bucketStartMs", Num(0), "senderIdentityId", "a", "recipientIdentityId", "b", "kind", "talk", "count", Num(n)),
			Obj("bucketStartMs", Num(0), "senderIdentityId", "a", "recipientIdentityId", "b", "kind", "reply", "count", Num(1)),
			Obj("bucketStartMs", Num(0), "senderIdentityId", "a", "recipientIdentityId", "b", "kind", "result", "count", Num(100)),
		}))
		return result
	}
	var f liveFlow
	key := flowRoute{"a", "b"}
	if f.apply(sample(4), 5000) || f.traffic == nil || len(f.traffic.flows) != 1 || f.traffic.flows[0].count != 5 {
		t.Fatal("first read must establish one route without manufacturing new messages")
	}
	if !f.apply(sample(5), 6000) || !f.apply(sample(7), 7000) || len(f.gains[key]) != 1 || f.gains[key][0].n != 3 {
		t.Fatal("positive changes should share the five-second bin")
	}
	if f.recent["a"] != 7000 || f.recent["b"] != 7000 {
		t.Fatal("message did not light both participants")
	}
	if f.apply(nil, 8000) || !f.failed || f.apply(sample(11), 9000) || f.failed {
		t.Fatal("recovery must not attribute traffic across a failed read")
	}
	if f.apply(sample(2), 130000) || len(f.recent) != 0 {
		t.Fatal("a rolling decrease launched a flight")
	}
	if _, n := flowSpark(f.gains[key], 130000, ActivityMinute.tokenWindow()); n != 0 {
		t.Fatal("old traffic visible in 60s")
	}
	if _, n := flowSpark(f.gains[key], 130000, ActivityHour.tokenWindow()); n != 3 {
		t.Fatal("lost traffic when expanding to 1h")
	}
	if f.apply(sample(2), 7000+liveHourMS) || len(f.gains) != 0 {
		t.Fatal("expired gains survived a rolling count decrease")
	}
}

func TestActivityFlowResizeAndPage(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	draw := func(w, h uint16) string {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, w, h))
		a.renderFrame(b)
		lines, _ := encodeFrame(b)
		return strings.Join(lines, "\n")
	}
	for _, w := range []uint16{160, 100, 80, 60, 32, 8} {
		draw(w, 36)
	}
	first := draw(60, 10)
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyRight}))
	if draw(60, 10) == first || a.flow.page != 1 {
		t.Fatal("page did not visibly advance")
	}
	for range len(a.flow.traffic.flows) {
		a.key(plainKey(tui.KeyCode{Kind: tui.KeyRight}))
	}
	if a.flow.page != a.flow.pages-1 {
		t.Fatal("past last page")
	}
	draw(160, 53)
	if a.flow.page != 0 {
		t.Fatal("resizing to a single page left stale routes")
	}
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyLeft}))
	if a.flow.page != 0 {
		t.Fatal("past first page")
	}
}

func TestActivityFlowLatePreview(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
	mutation := Obj("kind", "focus.clear")
	show := func() {
		a.orchPreviewed("End focus?", mutation, Obj("mutation", mutation), nil)
		a.renderFrame(b)
		lines, _ := encodeFrame(b)
		if !strings.Contains(strings.Join(lines, "\n"), "End focus?") || len(a.confirm.hits.Buttons) != 2 {
			t.Fatal("Flow did not paint the arriving preview")
		}
	}
	show()
	var route tui.Rect
	for r := range a.flow.heat.hits {
		if !a.confirm.hits.Outer.Contains(tui.Position{X: r.X, Y: r.Y}) {
			route = r
			break
		}
	}
	if route.IsEmpty() {
		t.Fatal("expected a painted route outside the dialog")
	}
	click := func(r tui.Rect) {
		a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: r.X, Row: r.Y})
	}
	a.mouse(tui.MouseEvent{Kind: tui.MouseMoved, Column: route.X, Row: route.Y})
	click(route)
	if a.confirm != nil || a.flow.heat.hovered != (flowRoute{}) || a.flow.heat.pinned != (flowRoute{}) || len(a.jobs) != 0 {
		t.Fatal("outside click must only cancel the preview")
	}
	show()
	click(*a.confirm.hits.Buttons[0])
	if a.confirm != nil || len(a.jobs) != 1 || !a.flow.open {
		t.Fatal("clicking the painted action must apply once without leaving Flow")
	}
	click(route)
	if a.flow.heat.pinned == (flowRoute{}) {
		t.Fatal("the route must accept clicks again after the dialog closes")
	}
}

func TestPulseDrawTransition(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	b := &BoardSession{app: a}
	area := tui.NewRect(0, 0, 160, 40)
	paint := func(at uint64) *tui.Buffer {
		a.nowMS = at
		frame := a.pulse.beginPaint(area)
		a.renderFrame(frame)
		return b.capturePulse(frame)
	}
	const now = meteredNow + 1000
	first := paint(now)
	held := slices.Clone(first.Content)
	second := paint(now + 100)
	if second == a.pulse.base || !slices.Equal(first.Content, held) {
		t.Fatal("base overwritten or previous frame damaged")
	}
	held = slices.Clone(second.Content)
	third := b.Animate(now + 200)
	if third == nil || !slices.Equal(second.Content, held) || len(tui.Diff(second, third)) == 0 {
		t.Fatal("motion did not survive a full paint")
	}
	held = slices.Clone(third.Content)
	quiet := paint(now + 6000)
	if b.AnimationDelay() != 0 || !slices.Equal(third.Content, held) || quiet == third {
		t.Fatal("leaving motion damaged the last output")
	}
	held = slices.Clone(quiet.Content)
	paint(now + 6100)
	if !slices.Equal(quiet.Content, held) {
		t.Fatal("first still frame was not retained for diff")
	}
}

func TestPulseReplayAllocations(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	b := &BoardSession{app: a}
	const now = meteredNow + 1000
	a.nowMS = now
	base := tui.EmptyBuffer(tui.NewRect(0, 0, 200, 60))
	a.renderFrame(base)
	first := b.capturePulse(base)
	second := b.Animate(now + 200)
	if first == base || second == base || len(tui.Diff(first, second)) == 0 {
		t.Fatal("the two frames must show distinct moving currents")
	}
	previous := append([]tui.BufferCell(nil), second.Content...)
	third := b.Animate(now + 400)
	if &third.Content[0] != &first.Content[0] || !slices.Equal(previous, second.Content) {
		t.Fatal("replay must reuse the older frame without changing the previous frame")
	}
	at := uint64(now + 400)
	allocs := testing.AllocsPerRun(30, func() {
		at += 60
		b.Animate(at)
	})
	t.Logf("200x60 Flow allocations per replay: %.0f", allocs)
	if allocs > 0 {
		t.Fatalf("steady replay allocated %.0f times", allocs)
	}
	if len(tui.Diff(base, b.Animate(now+5300))) != 0 || b.AnimationDelay() != 0 {
		t.Fatal("expired currents must return to the unchanged content frame")
	}
}

func TestActivityRankingsWithoutPanel(t *testing.T) {
	for _, theme := range boardLooks() {
		for _, size := range [][2]uint16{{120, 36}, {80, 24}} {
			for _, click := range []bool{false, true} {
				a := liveScene(t, "live-activity", theme.look)
				draw := func() []string {
					b := tui.EmptyBuffer(tui.NewRect(0, 0, size[0], size[1]))
					a.renderFrame(b)
					return frameText(b)
				}
				before := draw()
				if a.instruments(a.screen) || !a.leaderboard.area.IsEmpty() {
					t.Fatal("Activity overview should have no instruments")
				}
				if click {
					clickBoardLabel(t, a, before, "Rankings")
				} else {
					a.key(plainKey(tui.CharKey('4')))
				}
				after := draw()
				body := strings.Join(after[3:], "\n")
				if !strings.Contains(body, "Providers") || !strings.Contains(body, "Agents") || !strings.Contains(body, "  1 worker") || !strings.Contains(body, "  1 Codex") || slices.Equal(before, after) {
					t.Errorf("%s %v click=%t section=%v unchanged=%t: missing leaderboard\n%s", theme.name, size, click, a.orch.section, slices.Equal(before, after), strings.Join(after[:6], "\n"))
					continue
				}
				if strings.Contains(after[1], "Rankings") || strings.Contains(after[1], "Reminders") {
					t.Fatal("activity views leaked into top tabs")
				}
				pressKey(a, tui.KeyEsc, 0)
				if !slices.Equal(before, draw()) {
					t.Fatal("Esc failed to return to Activity")
				}
			}
		}
	}
}

func clickBoardLabel(t *testing.T, a *boardApp, lines []string, label string) {
	t.Helper()
	for y, line := range lines {
		if x := strings.Index(line, label); x >= 0 {
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: uint16(clistyle.DisplayWidth(line[:x])), Row: uint16(y)})
			return
		}
	}
	t.Fatalf("missing %s in %v", label, lines[:3])
}

func TestRankingsDirectJumpScrollAndResize(t *testing.T) {
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	draw := func(w, h uint16) string {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, w, h))
		a.renderFrame(b)
		return strings.Join(frameText(b), "\n")
	}
	clickBoardLabel(t, a, strings.Split(draw(100, 26), "\n"), "Rankings")
	if got := draw(36, 8); a.flow.open || a.tab != TabActivity || a.rankings == nil || !strings.Contains(got, "  1 Codex") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEnd, 0)
	if got := draw(36, 8); a.rankings.Offset() == 0 || !strings.Contains(got, "  1 worker") {
		t.Fatal(got)
	}
	end := a.rankings.Offset()
	a.mouse(tui.MouseEvent{Kind: tui.MouseScrollUp, Row: 5, Column: 1})
	if a.rankings.Offset() >= end {
		t.Fatal("wheel did not scroll back")
	}
	pressKey(a, tui.KeyHome, 0)
	if got := draw(36, 8); !strings.Contains(got, "  1 Codex") {
		t.Fatal(got)
	}
	if got := draw(100, 26); !strings.Contains(got, "  1 worker") || !strings.Contains(got, "60s ▾ · 1/1 reporting") {
		t.Fatal(got)
	}
	a.key(plainKey(tui.CharKey('?')))
	if got := draw(100, 26); !strings.Contains(got, "tmt ops squad rankings") {
		t.Fatal(got)
	}
	pressKey(a, tui.KeyEsc, 0)
	a.key(plainKey(tui.CharKey('5')))
	if a.rankings != nil || a.reminders == nil {
		t.Fatal("5 did not open Reminders")
	}
	a.key(plainKey(tui.CharKey('4')))
	if a.reminders != nil || a.rankings == nil {
		t.Fatal("4 did not leave Reminders")
	}
	a.key(plainKey(tui.CharKey('1')))
	if a.tab != TabAgents || a.activityViewOpen() {
		t.Fatal("1 did not open Agents")
	}
}

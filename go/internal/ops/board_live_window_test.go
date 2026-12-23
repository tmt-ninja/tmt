package ops

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestAgentsMultiSquadKeepsBothLinksWithParents(t *testing.T) {
	for _, width := range []uint16{100, 160} {
		a := sceneCaseAt(t, "agents-multi-squad", boardLooks()[0].look, [2]uint16{width, 36})
		b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
		a.renderFrame(b)
		lines, _ := encodeFrame(b)
		parents := []string{"infra", "product"}
		seen := 0
		for i, line := range lines {
			if !strings.Contains(line, "worker ×2") {
				continue
			}
			if i == 0 || seen >= len(parents) || !strings.Contains(lines[i-1], "▾ "+parents[seen]) || !strings.Contains(line, "└─ worker ×2") {
				t.Fatalf("%d: link without its parent or inconsistent indent at row %d: %q", width, i, line)
			}
			seen++
		}
		if seen != len(parents) {
			t.Fatalf("%d: got %d links, want both", width, seen)
		}
	}
}

func TestAgentsToolbarSearchAndMenus(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	draw := func(w uint16) *tui.Buffer {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, w, 42))
		a.renderFrame(b)
		return b
	}
	mouse := func(k tui.MouseEventKind, r tui.Rect) {
		if r.IsEmpty() {
			t.Fatal("missing control")
		}
		a.mouse(tui.MouseEvent{Kind: k, Button: tui.MouseLeft, Column: r.Right() - 1, Row: r.Y})
	}
	for _, w := range []uint16{210, 160, 120, 100, 210} {
		b := draw(w)
		layout, _ := a.agentsBody(a.workspaceBody(a.screen))
		top := layout.usage
		first, second := a.chart.controlHits["range"], a.chart.controlHits["each"]
		search := a.searchHit
		if search.Y != top.Y || second.Y != top.Y || first.Y != top.Y || first.Right() >= second.X || second.Right()+2 > search.X {
			t.Fatalf("controls overlap at %d: %v %v %v", w, first, second, search)
		}
		// The rail now owns the gap between Usage and the column headers.
		rail := a.agentPulse[2].area
		if rail.IsEmpty() || rail.Y != top.Bottom() || rail.Bottom() != a.columns.area.Y {
			t.Fatalf("status rail misplaced at %d: %v", w, rail)
		}
		top.Height = 2 + rail.Height
		lines := snapshotSurface(b, "toolbar", top).text
		t.Logf("%d columns\n%s", w, lines)
		rows := strings.Split(lines, "\n")
		if len(rows) != int(top.Height) || !strings.Contains(rows[0], "Search") || strings.Contains(rows[0], "Squads") ||
			!strings.Contains(rows[1], "●") || !strings.Contains(rows[len(rows)-1], "SQUAD") {
			t.Fatal(lines)
		}
		for _, r := range []tui.Rect{first, second, search} {
			mouse(tui.MouseMoved, r)
			if !draw(w).At(r.X, r.Y).Modifier.Contains(tui.ModifierUnderlined) {
				t.Fatalf("missing hover %v", r)
			}
		}
	}
	for _, id := range []string{"range", "each"} {
		draw(210)
		mouse(tui.MouseDown, a.chart.controlHits[id])
		if a.menu == nil || (id == "each") != (a.menu.title == "Time per bar") {
			t.Fatalf("wrong menu for %s", id)
		}
		pressKey(a, tui.KeyEsc, 0)
	}
	draw(210)
	mouse(tui.MouseDown, a.searchHit)
	if !a.searching {
		t.Fatal("search not focused")
	}
	typeText(a, "worker")
	pressKey(a, tui.KeyEnter, 0)
	filtered := draw(160)
	field := snapshotSurface(filtered, "filter", a.searchHit).text
	if !strings.Contains(field, "worker") || !strings.Contains(field, " of ") || !strings.Contains(field, "×") {
		t.Fatalf("incomplete filter: %q", field)
	}
	if a.workspace.Query != "worker" || a.searchClear.IsEmpty() {
		t.Fatal("committed filter missing")
	}
	mouse(tui.MouseDown, a.searchClear)
	if a.workspace.Query != "" || a.searching {
		t.Fatal("filter not cleared")
	}
}

func TestAgentsSingleUsageRow(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	for _, width := range []uint16{210, 120, 100, 210} {
		screen := screenOf(a, width, 42)
		layout, _ := a.agentsBody(a.workspaceBody(a.screen))
		list := layout.placement.list
		if layout.usage.Height != 1 || list == nil || list.Y != layout.usage.Bottom() || !strings.Contains(screen, "Usage ·") || !strings.Contains(screen, " tok") || (width != 120 && !strings.Contains(screen, "ACTIVITY")) {
			t.Fatal(screen)
		}
		for _, id := range []string{"range", "each"} {
			if hit := a.chart.controlHits[id]; hit.IsEmpty() || hit.Y != layout.usage.Y {
				t.Fatalf("missing %s on %d columns: %s", id, width, screen)
			}
		}
	}
	a.snapshot().Preferences.LiveBoardOff = true
	screenOf(a, 210, 42)
	layout, _ := a.agentsBody(a.workspaceBody(a.screen))
	if layout.usage.Height <= 1 {
		t.Fatal("full chart lost without the live dashboard")
	}
}

func TestActivityLiveWindow(t *testing.T) {
	path, c := viewFixture(t, "# preserve me\n[board]\nlive_board=true\n")
	a := sceneBoard(t, boardLooks()[0].look)
	for i, label := range []string{"1h", "60s", "5m", "10m", "30m", "1h", "60s"} {
		prefs, err := c.WorkspacePreferences()
		if err != nil {
			t.Fatal(err)
		}
		a.snapshot().setPreferences(prefs)
		a.syncChartRange()
		if a.liveWindowLabel() != label || a.liveWindow() != []TokenWindow{3600000, 60000, 300000, 600000, 1800000, 3600000, 60000}[i] {
			t.Fatalf("window %d = %s, %d", i, a.liveWindowLabel(), a.liveWindow())
		}
		if _, err := c.saveLiveSetting(prefs, "board.live_window", prefs.LiveWindow.Next()); err != nil {
			t.Fatal(err)
		}
		c, err = ReadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.saveLiveSetting(prefs, "board.live_window", prefs.LiveWindow.Next()); err == nil {
			t.Fatal("accepted stale save")
		}
	}
	if _, err := c.PreviewSetting(ptr("product"), "board.live_window", "1h"); err == nil {
		t.Fatal("squad window accepted")
	}
	if _, err := c.PreviewSetting(nil, "board.live_window", "45m"); err == nil {
		t.Fatal("invalid range accepted")
	}
	prefs, _ := c.WorkspacePreferences()
	if _, err := c.saveLiveSetting(prefs, "board.live_board", prefs.LiveWindow); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "# preserve me") {
		t.Fatal("lost config comment")
	}
	c, problem := ReadConfig(path)
	if problem != nil {
		t.Fatal(problem)
	}
	saved, problem := c.WorkspacePreferences()
	if problem != nil || !saved.LiveBoardOff || saved.LiveWindow != ActivityFiveMinutes || saved.MotionOff {
		t.Fatal("live settings did not persist independently")
	}
}

func TestActivityLiveWindowKey(t *testing.T) {
	for _, tab := range []OpsTab{TabActivity, TabAgents} {
		a := sceneBoard(t, boardLooks()[0].look)
		a.snapshot().Preferences.LiveBoardOff = false
		a.syncChartRange()
		a.selectTab(tab)
		a.key(plainKey(tui.CharKey('W')))
		if len(a.jobs) != 1 {
			t.Fatalf("tab %v queued %d saves", tab, len(a.jobs))
		}
		a.searching = true
		a.key(plainKey(tui.CharKey('W')))
		if len(a.jobs) != 1 {
			t.Fatal("consumed typed text")
		}
	}
}

func TestPulseDropdownAndRapidKeys(t *testing.T) {
	path, _ := viewFixture(t, "[board]\nlive_board=true\nlive_window='60s'\n")
	core := fakeTMT(t, `[ "$*" = "config show --json" ] || exit 1
printf '%s\n' '{"paths":{"global":"`+strings.TrimSuffix(path, "ops.toml")+`config.toml"}}'`)
	a := liveScene(t, "live-flow", boardLooks()[0].look)
	b := &BoardSession{app: a}
	draw := func() string {
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
		a.renderFrame(frame)
		lines, _ := encodeFrame(frame)
		return strings.Join(strings.Fields(strings.Join(lines, "\n")), " ")
	}
	click := func(r tui.Rect) {
		b.Input(tui.MouseInputEvent(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: r.Right() - 1, Row: r.Y}))
	}
	choose := func(index int, want string) {
		t.Helper()
		draw()
		click(a.leaderboard.window[1])
		if s := draw(); !strings.Contains(s, liveWindowMenu) || !strings.Contains(s, "30m") {
			t.Fatal(s)
		}
		list := a.menu.surface.state.frame.List
		click(list.Geometry[index].Visible)
		if s := draw(); a.menu != nil || !strings.Contains(s, "TOK / "+want+" ▾") || !strings.Contains(s, "BURN / "+want+" ▾") {
			t.Fatal(s)
		}
	}
	flush := func() {
		t.Helper()
		if len(a.jobs) != 1 {
			t.Fatalf("expected one pending save, got %d", len(a.jobs))
		}
		job := a.jobs[0]
		a.jobs = nil
		job.work(core)(a)
	}
	choose(4, "1h")
	choose(0, "60s")
	flush()
	flush()
	for _, label := range []string{"5m", "10m", "30m", "1h", "60s"} {
		b.Input(tui.KeyInputEvent(tui.CharKey('W'), 0))
		if !strings.Contains(draw(), "TOK / "+label+" ▾") {
			t.Fatal(label)
		}
	}
	flush()
	flush()
	c, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := c.WorkspacePreferences()
	if err != nil || prefs.LiveWindow != ActivityMinute || len(a.jobs) != 0 || a.leaderboard.pending != nil {
		t.Fatalf("saved window %v err %v", prefs.LiveWindow, err)
	}
}

func TestActivityLiveWindowWalk(t *testing.T) {
	for _, width := range []uint16{160, 100, 80, 60} {
		t.Run(strconv.Itoa(int(width)), func(t *testing.T) {
			path, _ := viewFixture(t, "[board]\nlive_board=true\nlive_window='60s'\n")
			core := fakeTMT(t, `[ "$*" = "config show --json" ] || exit 1
printf '%s\n' '{"paths":{"global":"`+strings.TrimSuffix(path, "ops.toml")+`config.toml"}}'`)
			a := liveScene(t, "live-flow", boardLooks()[0].look)
			draw := func() string {
				b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
				a.renderFrame(b)
				lines, _ := encodeFrame(b)
				return strings.Join(lines, "\n")
			}
			for _, label := range []string{"5m", "10m", "30m", "1h", "60s"} {
				draw()
				a.key(plainKey(tui.CharKey('W')))
				if len(a.jobs) != 1 {
					t.Fatalf("W queued %d writes", len(a.jobs))
				}
				a.jobs[0].work(core)(a)
				a.jobs = nil
				if a.liveWindowLabel() != label {
					t.Fatalf("W did not save %s: %+v", label, a.notice)
				}
				check := func(want ...string) {
					frame := strings.Join(strings.Fields(draw()), " ")
					for _, s := range want {
						if !strings.Contains(frame, s) {
							t.Fatalf("missing %q in %s", s, frame)
						}
					}
				}
				check("TOK / "+label, "Reading exchange traffic")
				if a.flow.traffic != nil || a.flow.total != 0 {
					t.Fatal("old range survived")
				}
				if width >= 100 {
					check("AGENTS / "+label, "BURN / "+label)
					a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: a.leaderboard.area.X + 12, Row: a.leaderboard.area.Y})
					if !a.leaderboard.agents {
						t.Fatal("click did not select Agents")
					}
					check("BURN / " + label)
					a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: a.leaderboard.area.X + 1, Row: a.leaderboard.area.Y})
					if a.leaderboard.agents {
						t.Fatal("click did not return to Providers")
					}
				}
				a.key(plainKey(tui.CharKey('2')))
				if a.flow.open || a.tab != TabActivity {
					t.Fatal("2 did not select Activity")
				}
				if width >= 100 {
					a.key(plainKey(tui.CharKey('S')))
					a.key(plainKey(tui.CharKey(' ')))
					check("PEAK TOK / " + label)
				}
				a.key(plainKey(tui.CharKey('3')))
				if !a.flow.open {
					t.Fatal("3 did not reopen Flow")
				}
				a.key(plainKey(tui.CharKey('1')))
				if a.flow.open || a.tab != TabAgents {
					t.Fatal("1 did not select Agents")
				}
				if width >= 100 {
					check("BURN / " + label)
				}
				a.key(plainKey(tui.CharKey('3')))
			}
			a.key(plainKey(tui.CharKey('H')))
			if a.flow.history {
				t.Fatal("H did not switch to live traffic")
			}
			a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
			if a.flow.open || a.quit {
				t.Fatal("Esc did not return to the board")
			}
		})
	}
}

func TestActivityLiveSettingsScope(t *testing.T) {
	_, c := viewFixture(t, "[board]\nlive_board=false\nlive_window='30m'\n")
	for _, scope := range []*string{nil, ptr("product")} {
		settings, err := c.Settings(scope, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"board.live_board": false, "board.live_window": "30m"}
		for _, row := range settings.Entries {
			if value, ok := want[row.Key]; ok {
				if row.Value != value || row.Editable != (scope == nil) {
					t.Fatalf("wrong live setting for squad scope=%t: %+v", scope != nil, row)
				}
				delete(want, row.Key)
			}
		}
		if len(want) != 0 {
			t.Fatalf("missing live settings: %v", want)
		}
		picker, err := openSettingsOverlay(c, scope, nil, nil, false, "")
		if err != nil {
			t.Fatal(err)
		}
		windowShown := picker.entry("board.live_window") != nil
		if picker.entry("board.live_board") == nil || windowShown != (scope == nil) {
			t.Fatalf("unexpected live controls for squad scope=%t", scope != nil)
		}
	}
}

// Drive the same painted Usage hit as a user, then run the read lane with a
// window-specific reply. A late answer must never repopulate the old graph.
func TestGlobalRangeThroughBoardFlow(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	b := &BoardSession{app: a}
	draw := func() string {
		frame := tui.EmptyBuffer(tui.NewRect(0, 0, 210, 53))
		a.renderFrame(frame)
		lines, _ := encodeFrame(frame)
		return strings.Join(strings.Fields(strings.Join(lines, "\n")), " ")
	}
	click := func(r tui.Rect) {
		t.Helper()
		if r.IsEmpty() {
			t.Fatal("missing range trigger")
		}
		b.Input(tui.MouseInputEvent(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: r.X, Row: r.Y}))
	}
	draw()
	old, ok := a.flowJob(time.Now())
	if !ok {
		t.Fatal("no initial read")
	}
	for _, tc := range []struct {
		index      int
		label      string
		step, span uint64
	}{
		{1, "5m", 5000, 300000}, {2, "10m", 10000, 600000}, {3, "30m", 30000, 1800000}, {4, "1h", 60000, 3600000},
		{5, "3h", 1800000, 10800000}, {6, "6h", 1800000, 21600000}, {7, "1d", 1800000, 86400000}, {8, "7d", 1800000, 604800000}, {9, "30d", 1800000, 2592000000}, {0, "60s", 1000, 60000},
	} {
		draw()
		click(a.chart.controlHits["range"])
		draw()
		if a.menu == nil {
			t.Fatal("Usage menu did not open")
		}
		click(a.menu.surface.state.frame.List.Geometry[tc.index].Visible)
		if s := draw(); !strings.Contains(s, "Usage · last "+tc.label) || !strings.Contains(s, "TOK / "+tc.label) || !strings.Contains(s, "ACTIVITY "+tc.label) || a.flow.traffic != nil {
			t.Fatalf("range %s: %.1800s", tc.label, s)
		}
		if tc.index == 1 {
			stale, _ := recordingTMT(t, `{"kinds":["talk","reply"],"bucketMs":1000,"observedAtMs":60000,"sinceMs":0,"rows":[]}`)
			b.Apply(old.Run(stale))
			if a.flow.traffic != nil || a.flow.failed {
				t.Fatal("late 60s sample was accepted")
			}
		}
		b.Input(tui.KeyInputEvent(tui.CharKey('3'), 0))
		draw()
		job, ok := a.flowJob(time.Now())
		if !ok {
			t.Fatal("no fresh read", tc.label)
		}
		row := func(kind string, n int) any {
			return Obj("bucketStartMs", Num(tc.span), "senderIdentityId", "first", "recipientIdentityId", "second", "kind", kind, "count", Num(n))
		}
		rows := []any{row("talk", tc.index+2), row("reply", 1)}
		kinds := []any{"talk", "reply"}
		label := tc.label
		if tc.span > liveHourMS {
			rows = append(rows, row("result", 777), row("ack", 333))
			kinds = append(kinds, "result", "ack")
			label = "~" + label
		}
		core, path := recordingTMT(t, Encode(Obj("kinds", kinds, "bucketMs", Num(tc.step), "sinceMs", Num(0), "observedAtMs", Num(tc.span), "rows", rows)))
		b.Apply(job.Run(core))
		raw, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(raw), `"operation":"board.flow"`) || !strings.Contains(string(raw), `"window":"`+tc.label+`"`) {
			t.Fatal(string(raw), err)
		}
		n := strconv.Itoa(tc.index + 3)
		for _, view := range []flowView{flowLines, flowGlobe} {
			a.flow.view = view
			s := draw()
			for _, want := range []string{"MESSAGES / " + label, "LIVE " + label, n + " messages", "HOT ROUTES " + label, "MSG " + label + " " + n, "#first", "#second"} {
				if !strings.Contains(s, want) {
					t.Fatalf("missing %q in %.1800s", want, s)
				}
			}
			if len(a.pulse.routes) != 1 || a.flow.total != uint64(tc.index+3) || len(a.flow.flights) > 0 {
				t.Fatalf("wrong graph %s %d %d", tc.label, len(a.pulse.routes), a.flow.total)
			}
		}
		b.Input(tui.KeyInputEvent(tui.CharKey('2'), 0))
		a.dispatchCommand("Usage")
		if s := draw(); !strings.Contains(s, "Range "+tc.label+" ▾") || tc.span < 86400000 && !strings.Contains(s, "Savings unavailable for "+tc.label) {
			t.Fatalf("Activity %s %.900s", tc.label, s)
		}
		b.Input(tui.KeyInputEvent(tui.CharKey('1'), 0))
	}
}

func TestFreshBoardUsesHourUntilSavedRange(t *testing.T) {
	for _, tc := range []struct{ config, label string }{{"", "1h"}, {"[board]\nlive_window='60s'\n", "60s"}, {"[board]\nlive_window='7d'\n", "7d"}} {
		_, c := viewFixture(t, tc.config)
		prefs, err := c.WorkspacePreferences()
		if err != nil {
			t.Fatal(err)
		}
		a := sceneBoard(t, boardLooks()[0].look)
		a.snapshot().setPreferences(prefs)
		a.syncChartRange()
		b := &BoardSession{app: a}
		for _, tab := range "123" {
			b.Input(tui.KeyInputEvent(tui.CharKey(tab), 0))
			if tab == '2' {
				if !bufferContains(b.Draw(160, 36), "INTERRUPTIONS") {
					t.Fatal("Activity must open on delivery impact")
				}
				a.dispatchCommand("Usage")
			}
			lines, _ := encodeFrame(b.Draw(160, 36))
			s := strings.Join(strings.Fields(strings.Join(lines, "\n")), " ")
			if !strings.Contains(s, "TOK / "+tc.label+" ▾") {
				t.Fatalf("tab %c header: %.200s", tab, s)
			}
			if tab == '1' && (!strings.Contains(s, "ACTIVITY "+tc.label+" TOK "+tc.label) || !strings.Contains(s, "Usage · last "+tc.label)) {
				t.Fatalf("Agents: %.1200s", s)
			}
			if tab == '2' && !strings.Contains(s, "Range "+tc.label+" ▾") {
				t.Fatalf("Activity: %.800s", s)
			}
			if tab == '3' && !strings.Contains(s, "MESSAGES / "+a.flowLabel()) {
				t.Fatalf("Flow: %.200s", s)
			}
		}
	}
}

func TestAgentsFlowUsesOneReadSession(t *testing.T) {
	a := liveScene(t, "live-providers", boardLooks()[0].look)
	b := &BoardSession{app: a}
	b.Draw(200, 60)
	if a.tab != TabAgents || a.flow.open {
		t.Fatal("expected the Agents strip without the Flow graph")
	}
	log := t.TempDir() + "/reads"
	t.Setenv("SESSION_LOG", log)
	reader := fakeTMT(t, `echo "$*" >> "$SESSION_LOG"
[ "$*" = "api --session" ] || exit 1
n=0
while read -r request; do
 case "$request" in
 *'"operation":"board.flow"'*'"window":"60s"'*)
 n=$((n+1))
 printf '{"kinds":["talk","reply"],"bucketMs":1000,"observedAtMs":60000,"sinceMs":0,"rows":[{"bucketStartMs":59000,"senderIdentityId":"one","recipientIdentityId":"two","kind":"talk","count":%d}]}\n' "$n" ;;
 *) exit 2 ;;
 esac
done`).BoardReader()
	t.Cleanup(func() {
		if err := reader.CloseReader(); err != nil {
			t.Error(err)
		}
	})
	for want := uint64(1); want <= 2; want++ {
		job, ok := a.flowJob(a.flow.next)
		if !ok {
			t.Fatal("no read at deadline")
		}
		b.Apply(job.Run(reader))
		if a.flow.failed || a.flow.total != want {
			t.Fatalf("Agents strip reports %d messages, want %d", a.flow.total, want)
		}
	}
	if raw, err := os.ReadFile(log); err != nil || string(raw) != "api --session\n" {
		t.Fatalf("expected one shared session, got %q (%v)", raw, err)
	}
}

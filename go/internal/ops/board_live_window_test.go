package ops

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestActivityLiveWindow(t *testing.T) {
	path, c := viewFixture(t, "# preserve me\n[board]\nlive_board=true\n")
	a := sceneBoard(t, boardLooks()[0].look)
	for i, label := range []string{"60s", "5m", "10m", "30m", "1h", "60s"} {
		prefs, err := c.WorkspacePreferences()
		if err != nil {
			t.Fatal(err)
		}
		a.snapshot().setPreferences(prefs)
		if a.liveWindowLabel() != label || a.liveWindow() != []TokenWindow{60000, 300000, 600000, 1800000, 3600000, 60000}[i] {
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
	path, _ := viewFixture(t, "[board]\nlive_board=true\n")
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
			path, _ := viewFixture(t, "[board]\nlive_board=true\n")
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
				check("TOK / "+label, "HISTORY 1h")
				if width >= 100 {
					check("AGENTS / "+label, "BURN / "+label)
					a.key(plainKey(tui.CharKey('4')))
					if !a.leaderboard.agents {
						t.Fatal("4 did not select Agents")
					}
					check("BURN / " + label)
					a.key(plainKey(tui.CharKey('4')))
					if a.leaderboard.agents {
						t.Fatal("4 did not return to Providers")
					}
				}
				a.key(plainKey(tui.CharKey('2')))
				if a.flow.open || a.tab != TabActivity {
					t.Fatal("2 did not select Activity")
				}
				if width >= 100 {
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

package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"os"
	"strings"
	"testing"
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
		if _, err := c.saveLiveSetting(prefs, "board.live_window"); err != nil {
			t.Fatal(err)
		}
		c, err = ReadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.saveLiveSetting(prefs, "board.live_window"); err == nil {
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
	if _, err := c.saveLiveSetting(prefs, "board.live_board"); err != nil {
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
